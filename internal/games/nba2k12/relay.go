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
	// echoes the last 16 bytes in kind 2.
	probeFrameSize   = 29
	probeHeader      = 27
	probeRequest     = 1
	probeResponse    = 2
	probeEchoOffset  = datagramSenderEnd
	probeStampOffset = probeEchoOffset + 8
	// 0x004f5360 converts timer ticks to seconds at 9.216 MHz.
	ticksPerMillisecond = 9216
	// The echoed timestamp is advanced by this share of the searcher's TCP
	// round trip, so the title measures a fraction of the real latency and
	// never a timestamp from its future.
	probeCredit = 0.75
)

// gameRelay forwards native peer UDP between two introduced players. In
// forced mode every peer address the server hands out is the relay's IPv4,
// so both clients send their stock datagrams here and never to each other.
type gameRelay struct {
	public [4]byte
	conn   *net.UDPConn
	log    *slog.Logger

	mu     sync.Mutex
	pairs  map[uint64]*relayPair
	routes map[netip.AddrPort]uint64
}

type relayEnd struct {
	player uint64
	rtt    func() time.Duration
	ip     netip.Addr     // authenticated TCP peer address
	addr   netip.AddrPort // learned UDP source, once proven
	sent   uint64
}

type relayPair struct {
	ends [2]relayEnd
	last time.Time
}

func (p *relayPair) end(player uint64) (*relayEnd, *relayEnd) {
	if p.ends[0].player == player {
		return &p.ends[0], &p.ends[1]
	}
	return &p.ends[1], &p.ends[0]
}

func newGameRelay(public netip.Addr, log *slog.Logger) *gameRelay {
	return &gameRelay{
		public: public.As4(), log: log,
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
	r.log.Info("relay listening", "addr", conn.LocalAddr(), "public", netip.AddrFrom4(r.public))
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
		if dst, payload, ok := r.route(buffer[:n], src, time.Now()); ok {
			if _, err := r.conn.WriteToUDPAddrPort(payload, dst); err != nil {
				r.log.Warn("relay write", "err", err, "dst", dst)
			}
		}
	}
}

// pair replaces any pairing either player had. It runs at each introduction.
func (r *gameRelay) pair(a, b *lobbySession) {
	if a == b || !a.peerIP.Is4() || !b.peerIP.Is4() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing := r.pairs[a.player.ID]; existing != nil && existing == r.pairs[b.player.ID] {
		existing.last = time.Now()
		return
	}
	r.removeLocked(a.player.ID, "replaced")
	r.removeLocked(b.player.ID, "replaced")
	p := &relayPair{
		ends: [2]relayEnd{{player: a.player.ID, rtt: a.rtt, ip: a.peerIP}, {player: b.player.ID, rtt: b.rtt, ip: b.peerIP}},
		last: time.Now(),
	}
	r.pairs[a.player.ID], r.pairs[b.player.ID] = p, p
	rtt := func(s *lobbySession) time.Duration {
		if s.rtt == nil {
			return 0
		}
		return s.rtt()
	}
	r.log.Info("relay pair", "players", []uint64{a.player.ID, b.player.ID},
		"tcp_rtt", []string{rtt(a).String(), rtt(b).String()})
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
	r.log.Info("relay pair closed", "players", []uint64{p.ends[0].player, p.ends[1].player},
		"reason", reason, "datagrams", []uint64{p.ends[0].sent, p.ends[1].sent})
}

func (r *gameRelay) sweep(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for player, p := range r.pairs {
		if now.Sub(p.last) > relayIdle {
			r.removeLocked(player, "idle")
		}
	}
}

// route learns a sender's UDP source from its player ID and returns where to
// send what. A source is accepted only from the IPv4 address of that player's
// authenticated control connection. Most datagrams are forwarded unchanged.
//
// The relay answers kind 1 probes itself once the partner's endpoint is
// known. The title drops candidates whose probe round trip exceeds 200 ms
// (0x001a4720), and a relayed probe would cross both players' paths to the
// relay. Answering here measures only the searcher's leg; gameplay still
// travels the full relayed path and the title's adaptive input delay covers it.
// The echoed timestamp is also advanced by part of the searcher's own round
// trip, so a player far from the relay still passes the 200 ms check.
func (r *gameRelay) route(data []byte, src netip.AddrPort, now time.Time) (netip.AddrPort, []byte, bool) {
	src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
	r.mu.Lock()
	defer r.mu.Unlock()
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
			}
		}
	}
	if !known {
		return netip.AddrPort{}, nil, false
	}
	p := r.pairs[player]
	if p == nil {
		delete(r.routes, src)
		return netip.AddrPort{}, nil, false
	}
	from, to := p.end(player)
	if from.addr != src || !to.addr.IsValid() {
		return netip.AddrPort{}, nil, false
	}
	p.last = now
	if len(data) == probeFrameSize && binary.LittleEndian.Uint32(data) == probeHeader && data[datagramHeaderSize] == probeRequest {
		reply := binary.LittleEndian.AppendUint32(make([]byte, 0, probeFrameSize), probeHeader)
		reply = append(reply, probeResponse)
		reply = binary.LittleEndian.AppendUint64(reply, to.player)
		reply = append(reply, data[probeEchoOffset:]...)
		// A zero timestamp marks a punch without a latency sample.
		if stamp := binary.LittleEndian.Uint64(reply[probeStampOffset:]); stamp != 0 && from.rtt != nil {
			credit := float64(from.rtt().Milliseconds()) * probeCredit
			binary.LittleEndian.PutUint64(reply[probeStampOffset:], stamp+uint64(credit)*ticksPerMillisecond)
		}
		return src, reply, true
	}
	from.sent++
	return to.addr, data, true
}
