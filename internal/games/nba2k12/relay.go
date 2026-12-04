package nba2k12

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	// The title sends to a peer's IPv4 at this fixed port (0x00196bf0,
	// 0x001f6878), so the relay must listen on it.
	relayPort = 23658
	// A pairing with no forwarded traffic for this long is removed.
	relayIdle        = 60 * time.Second
	relaySweep       = 15 * time.Second
	relayMaxDatagram = 2048
	// 0x001f7210 prefixes every datagram with a four-byte header. Bit 31
	// marks a header-only acknowledgement.
	datagramHeaderSize = 4
	datagramAck        = 0x80000000
	// 0x00190170 reads a u64 sender player ID after the kind byte for every
	// kind except gameplay input (4).
	datagramInputKind = 4
	datagramSenderEnd = datagramHeaderSize + 1 + 8
	// Probe frames from 0x001f63e8 are u32le(27), kind, sender ID, the
	// target's advertisement ID and a timestamp. The responder at 0x001f66d0
	// checks the advertisement ID against the one it was armed with and
	// echoes the last 16 bytes in kind 2.
	probeFrameSize   = 29
	probeHeader      = 27
	probeRequest     = 1
	probeResponse    = 2
	probeEchoOffset  = datagramSenderEnd
	probeStampOffset = probeEchoOffset + 8
	// 0x004f5360 converts timer ticks to seconds at 9.216 MHz.
	ticksPerMillisecond = 9216
	// The echoed timestamp is advanced by this share of the searcher's
	// measured UDP round trip to the relay, so the title measures a fraction
	// of the real latency and never a timestamp from its future.
	probeCredit = 0.75
	// Relay round-trip probes carry this tag in the top 16 bits of their
	// timestamp and microseconds below it.
	measureTag  = 0x5932 << 48
	measureMask = 1<<48 - 1
)

// relayConfig selects optional relay behavior.
type relayConfig struct {
	// MaskSync zeroes the RNG sync marker in forwarded input records, so
	// 0x0012fdc0 never compares them and the title never ends the match on a
	// desync. The relay still tracks the real markers.
	MaskSync bool
	// CaptureDir, when set, receives per-match frame and datagram captures.
	CaptureDir string
}

// gameRelay forwards native peer UDP between two introduced players. In
// forced mode every peer address the server hands out is the relay's IPv4,
// so both clients send their stock datagrams here and never to each other.
type gameRelay struct {
	public [4]byte
	conn   *net.UDPConn
	log    *slog.Logger
	config relayConfig

	mu     sync.Mutex
	pairs  map[uint64]*relayPair
	routes map[netip.AddrPort]uint64
}

type relayEnd struct {
	player uint64
	ip     netip.Addr     // authenticated TCP peer address
	addr   netip.AddrPort // learned UDP source, once proven
	sent   uint64
	// arms are the IDs the client's probe responder may be armed with: its
	// Quick Match advertisement and its lobby probe ID from 0x35.
	arms [2]uint64
	// rtt is the smallest measured UDP round trip to the relay, or zero.
	rtt time.Duration
}

type relayPair struct {
	ends  [2]relayEnd
	last  time.Time
	match *syncTracker
}

func (p *relayPair) end(player uint64) (*relayEnd, *relayEnd) {
	if p.ends[0].player == player {
		return &p.ends[0], &p.ends[1]
	}
	return &p.ends[1], &p.ends[0]
}

func (p *relayPair) side(player uint64) int {
	if p.ends[0].player == player {
		return 0
	}
	return 1
}

// relayDatagram is one datagram the relay sends.
type relayDatagram struct {
	dst     netip.AddrPort
	payload []byte
}

func newGameRelay(public netip.Addr, log *slog.Logger, config relayConfig) *gameRelay {
	return &gameRelay{
		public: public.As4(), log: log, config: config,
		pairs:  make(map[uint64]*relayPair),
		routes: make(map[netip.AddrPort]uint64),
	}
}

// open binds the relay socket. The returned function serves until ctx
// ends.
func (r *gameRelay) open(bind netip.AddrPort) (func(context.Context) error, error) {
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(bind))
	if err != nil {
		return nil, err
	}
	r.conn = conn
	r.log.Info("relay listening", "addr", conn.LocalAddr(), "public", netip.AddrFrom4(r.public),
		"mask_sync", r.config.MaskSync, "capture_dir", r.config.CaptureDir)
	return r.serve, nil
}

func (r *gameRelay) serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { r.conn.Close() })
	defer stop()
	go func() {
		ticker := time.NewTicker(relaySweep)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				r.closeAll()
				return
			case now := <-ticker.C:
				r.sweep(now)
			}
		}
	}()
	buffer := make([]byte, relayMaxDatagram)
	for {
		n, src, err := r.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			r.log.Warn("relay read", "err", err)
			continue
		}
		for _, out := range r.route(buffer[:n], src, time.Now()) {
			if _, err := r.conn.WriteToUDPAddrPort(out.payload, out.dst); err != nil {
				r.log.Warn("relay write", "err", err, "dst", out.dst)
			}
		}
	}
}

// pair replaces any pairing either player had. It runs at each introduction
// while the lobby lock is held.
func (r *gameRelay) pair(a, b *lobbySession) {
	if a == b || !a.peerIP.Is4() || !b.peerIP.Is4() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing := r.pairs[a.player.ID]; existing != nil && existing == r.pairs[b.player.ID] {
		existing.last = time.Now()
		for _, s := range []*lobbySession{a, b} {
			end, _ := existing.end(s.player.ID)
			end.arms = [2]uint64{s.matchID, s.probeID}
		}
		return
	}
	r.removeLocked(a.player.ID, "replaced")
	r.removeLocked(b.player.ID, "replaced")
	p := &relayPair{
		ends: [2]relayEnd{
			{player: a.player.ID, ip: a.peerIP, arms: [2]uint64{a.matchID, a.probeID}},
			{player: b.player.ID, ip: b.peerIP, arms: [2]uint64{b.matchID, b.probeID}},
		},
		last: time.Now(),
	}
	r.pairs[a.player.ID], r.pairs[b.player.ID] = p, p
	r.log.Info("relay pair", "players", []uint64{a.player.ID, b.player.ID})
}

func (r *gameRelay) removeLocked(player uint64, reason string) {
	p := r.pairs[player]
	if p == nil {
		return
	}
	for _, end := range p.ends {
		if r.pairs[end.player] == p {
			delete(r.pairs, end.player)
		}
		if end.addr.IsValid() && r.routes[end.addr] == end.player {
			delete(r.routes, end.addr)
		}
	}
	if p.match != nil {
		p.match.finish(r.log, reason)
		p.match = nil
	}
	r.log.Info("relay pair closed", "players", []uint64{p.ends[0].player, p.ends[1].player},
		"reason", reason, "datagrams", []uint64{p.ends[0].sent, p.ends[1].sent},
		"udp_rtt", []string{p.ends[0].rtt.String(), p.ends[1].rtt.String()})
}

func (r *gameRelay) sweep(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for player, p := range r.pairs {
		if now.Sub(p.last) > relayIdle {
			r.removeLocked(player, "idle")
		} else if p.match != nil && now.Sub(p.match.last) > matchGap {
			p.match.finish(r.log, "input stopped")
			p.match = nil
		}
	}
}

func (r *gameRelay) closeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for player := range r.pairs {
		r.removeLocked(player, "shutdown")
	}
}

// measureProbes asks a newly proven endpoint's own probe responder to echo a
// tagged timestamp, which gives the UDP round trip between it and the relay.
func measureProbes(end *relayEnd, now time.Time) []relayDatagram {
	var out []relayDatagram
	stamp := measureTag | uint64(now.UnixMicro())&measureMask
	for _, id := range end.arms {
		if id == 0 {
			continue
		}
		frame := binary.LittleEndian.AppendUint32(make([]byte, 0, probeFrameSize), probeHeader)
		frame = append(frame, probeRequest)
		frame = binary.LittleEndian.AppendUint64(frame, 0)
		frame = binary.LittleEndian.AppendUint64(frame, id)
		frame = binary.LittleEndian.AppendUint64(frame, stamp)
		out = append(out, relayDatagram{end.addr, frame})
	}
	return out
}

func isProbe(data []byte, kind byte) bool {
	return len(data) == probeFrameSize && binary.LittleEndian.Uint32(data) == probeHeader && data[datagramHeaderSize] == kind
}

// route learns a sender's UDP source from its player ID and returns what to
// send where. A source is accepted only from the IPv4 address of that
// player's authenticated control connection. Most datagrams are forwarded
// unchanged.
//
// The relay answers kind 1 probes itself once the partner's endpoint is
// known. The title drops candidates whose probe round trip exceeds 200 ms
// (0x001a4720), and a relayed probe would cross both players' paths to the
// relay. Answering here measures only the searcher's leg, and the echoed
// timestamp is advanced by part of the searcher's measured round trip so a
// player far from the relay still passes. Gameplay travels the full relayed
// path and the title's adaptive input delay covers it.
func (r *gameRelay) route(data []byte, src netip.AddrPort, now time.Time) []relayDatagram {
	src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []relayDatagram
	player, known := r.routes[src]
	if len(data) >= datagramSenderEnd &&
		binary.LittleEndian.Uint32(data)&datagramAck == 0 && data[datagramHeaderSize] != datagramInputKind {
		sender := binary.LittleEndian.Uint64(data[datagramHeaderSize+1:])
		if p := r.pairs[sender]; p != nil {
			if end, _ := p.end(sender); end.ip == src.Addr() && end.addr != src {
				if end.addr.IsValid() && r.routes[end.addr] == sender {
					delete(r.routes, end.addr)
				}
				end.addr = src
				r.routes[src] = sender
				player, known = sender, true
				r.log.Info("relay endpoint", "player", sender, "addr", src)
				out = append(out, measureProbes(end, now)...)
			}
		}
	}
	if !known {
		return out
	}
	p := r.pairs[player]
	if p == nil {
		delete(r.routes, src)
		return out
	}
	from, to := p.end(player)
	if from.addr != src {
		return out
	}
	p.last = now
	if isProbe(data, probeResponse) {
		if stamp := binary.LittleEndian.Uint64(data[probeStampOffset:]); stamp&^measureMask == measureTag {
			elapsed := (uint64(now.UnixMicro()) - stamp) & measureMask
			if rtt := time.Duration(elapsed) * time.Microsecond; rtt > 0 && rtt < 5*time.Second && (from.rtt == 0 || rtt < from.rtt) {
				if from.rtt == 0 {
					r.log.Info("relay round trip", "player", from.player, "udp_rtt", rtt.String())
				}
				from.rtt = rtt
			}
			return out
		}
	}
	if !to.addr.IsValid() {
		return out
	}
	if isProbe(data, probeRequest) {
		reply := binary.LittleEndian.AppendUint32(make([]byte, 0, probeFrameSize), probeHeader)
		reply = append(reply, probeResponse)
		reply = binary.LittleEndian.AppendUint64(reply, to.player)
		reply = append(reply, data[probeEchoOffset:]...)
		// A zero timestamp marks a punch without a latency sample.
		if stamp := binary.LittleEndian.Uint64(reply[probeStampOffset:]); stamp != 0 && from.rtt > 0 {
			credit := uint64(float64(from.rtt.Milliseconds()) * probeCredit)
			binary.LittleEndian.PutUint64(reply[probeStampOffset:], stamp+credit*ticksPerMillisecond)
		}
		return append(out, relayDatagram{src, reply})
	}
	payload := data
	if len(data) > datagramHeaderSize && data[datagramHeaderSize] == datagramInputKind &&
		binary.LittleEndian.Uint32(data)&datagramAck == 0 {
		if p.match == nil || now.Sub(p.match.last) > matchGap {
			if p.match != nil {
				p.match.finish(r.log, "new match")
			}
			p.match = newSyncTracker(r.log, r.config.CaptureDir, [2]uint64{p.ends[0].player, p.ends[1].player}, now)
		}
		markers := p.match.observe(p.side(player), data, now)
		if r.config.MaskSync && len(markers) > 0 {
			payload = append([]byte(nil), data...)
			for _, offset := range markers {
				payload[offset] &^= markerMask
			}
		}
	}
	if p.match != nil {
		p.match.capture(player, data, now)
	}
	from.sent++
	return append(out, relayDatagram{to.addr, payload})
}
