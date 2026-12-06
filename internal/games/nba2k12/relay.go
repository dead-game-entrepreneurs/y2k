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
	// A link with no forwarded traffic for this long is removed.
	relayIdle        = 60 * time.Second
	relaySweep       = 15 * time.Second
	relayMaxDatagram = 2048
	// Limits that keep one client or a flood of introductions from exhausting
	// the relay. Gameplay sends about 60 datagrams a second and voice about 17.
	relayMaxPlayers        = 4096
	relayMaxLinksPerPlayer = 16
	relayRate              = 400.0 // datagrams per second per endpoint
	relayBurst             = 800.0
	relayStatsEvery        = 5 * time.Minute
	// A new introduction releases a selection that has been quiet this long,
	// so a player who finished one match can be routed to the next opponent.
	relayReselect = 5 * time.Second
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

// gameRelay forwards native peer UDP between introduced players. Every peer
// address the server hands a relayed player is the relay's IPv4, so the
// client sends all of its peer datagrams here on the title's fixed port.
//
// A player can hold several links at once: a Quick Match searcher probes
// every candidate it was introduced to, and lobby members are introduced to
// each other. Probes name the target's armed ID and route by it. Nothing
// else carries a target, so the rest follows the player's selected link: the
// one the server locked when it knew the pair (an accepted challenge, a
// private match or voice chat), the one gameplay already runs on, or the one
// candidate whose probes the relay answers, which is the one the client can
// pick.
type gameRelay struct {
	public [4]byte
	conn   *net.UDPConn
	log    *slog.Logger
	config relayConfig

	mu      sync.Mutex
	ends    map[uint64]*relayEnd
	links   map[[2]uint64]*relayLink
	routes  map[netip.AddrPort]uint64
	stats   relayStats
	statsAt time.Time
}

type relayEnd struct {
	player uint64
	ip     netip.Addr     // authenticated TCP peer address
	addr   netip.AddrPort // learned UDP source, once proven
	// arms are the IDs the client's probe responder may be armed with: its
	// Quick Match advertisement and its lobby probe ID from 0x35.
	arms [2]uint64
	// rtt is the smallest measured UDP round trip to the relay, or zero.
	rtt   time.Duration
	links []*relayLink // in introduction order
	// locked carries this player's data. candidate is the only link whose
	// probes the relay answers until a link locks.
	locked, candidate *relayLink
	tokens            float64
	refill            time.Time
}

type relayLink struct {
	players [2]uint64
	sent    [2]uint64
	last    time.Time
	active  bool // non-probe data has crossed it
	match   *syncTracker
}

type relayStats struct {
	forwarded, answered, unknown, limited, unrouted uint64
}

func linkKey(a, b uint64) [2]uint64 {
	if a < b {
		return [2]uint64{a, b}
	}
	return [2]uint64{b, a}
}

func (l *relayLink) side(player uint64) int {
	if l.players[0] == player {
		return 0
	}
	return 1
}

func (l *relayLink) other(player uint64) uint64 { return l.players[1-l.side(player)] }

func (e *relayEnd) armed(id uint64) bool {
	return id != 0 && (e.arms[0] == id || e.arms[1] == id)
}

// allow spends one datagram from the endpoint's token bucket.
func (e *relayEnd) allow(now time.Time) bool {
	if e.refill.IsZero() {
		e.tokens, e.refill = relayBurst, now
	}
	e.tokens = min(relayBurst, e.tokens+now.Sub(e.refill).Seconds()*relayRate)
	e.refill = now
	if e.tokens < 1 {
		return false
	}
	e.tokens--
	return true
}

// relayDatagram is one datagram the relay sends.
type relayDatagram struct {
	dst     netip.AddrPort
	payload []byte
}

func newGameRelay(public netip.Addr, log *slog.Logger, config relayConfig) *gameRelay {
	return &gameRelay{
		public: public.As4(), log: log, config: config,
		ends:   make(map[uint64]*relayEnd),
		links:  make(map[[2]uint64]*relayLink),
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

// pair links two introduced players. Earlier links of either player stay.
// It runs while the lobby lock is held.
func (r *gameRelay) pair(a, b *lobbySession) { r.link(a, b, false) }

// prefer links two players and selects the link for both, for pairs the
// server already knows will play or talk.
func (r *gameRelay) prefer(a, b *lobbySession) { r.link(a, b, true) }

func (r *gameRelay) link(a, b *lobbySession, lock bool) {
	if a == b || a.player.ID == b.player.ID || !a.peerIP.Is4() || !b.peerIP.Is4() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	ea, eb := r.endLocked(a), r.endLocked(b)
	if ea == nil || eb == nil {
		r.log.Warn("relay full", "players", len(r.ends))
		return
	}
	key := linkKey(a.player.ID, b.player.ID)
	l := r.links[key]
	if l == nil {
		l = &relayLink{players: [2]uint64{a.player.ID, b.player.ID}}
		r.links[key] = l
		r.addLinkLocked(ea, l)
		r.addLinkLocked(eb, l)
		r.log.Info("relay link", "players", []uint64{a.player.ID, b.player.ID}, "locked", lock)
	}
	for _, e := range []*relayEnd{ea, eb} {
		if e.locked != nil && e.locked != l && now.Sub(e.locked.last) > relayReselect {
			e.locked = nil
		}
		if e.candidate != nil && e.candidate != l && now.Sub(e.candidate.last) > relayReselect {
			e.candidate = nil
		}
	}
	l.last = now
	if lock {
		ea.locked, eb.locked = l, l
	}
}

// endLocked returns the player's relay end, creating it within the player
// limit, and refreshes what the session knows about it.
func (r *gameRelay) endLocked(s *lobbySession) *relayEnd {
	e := r.ends[s.player.ID]
	if e == nil {
		if len(r.ends) >= relayMaxPlayers {
			return nil
		}
		e = &relayEnd{player: s.player.ID}
		r.ends[s.player.ID] = e
	}
	if e.ip != s.peerIP {
		r.forgetAddrLocked(e)
		e.ip = s.peerIP
	}
	e.arms = [2]uint64{s.matchID, s.probeID}
	return e
}

func (r *gameRelay) addLinkLocked(e *relayEnd, l *relayLink) {
	if len(e.links) >= relayMaxLinksPerPlayer {
		for _, old := range e.links {
			if old != e.locked && !old.active {
				r.removeLinkLocked(old, "link limit")
				break
			}
		}
		if len(e.links) >= relayMaxLinksPerPlayer {
			r.removeLinkLocked(e.links[0], "link limit")
		}
	}
	e.links = append(e.links, l)
}

func (r *gameRelay) forgetAddrLocked(e *relayEnd) {
	if e.addr.IsValid() && r.routes[e.addr] == e.player {
		delete(r.routes, e.addr)
	}
	e.addr = netip.AddrPort{}
}

func (r *gameRelay) removeLinkLocked(l *relayLink, reason string) {
	if r.links[linkKey(l.players[0], l.players[1])] != l {
		return
	}
	delete(r.links, linkKey(l.players[0], l.players[1]))
	for _, player := range l.players {
		e := r.ends[player]
		if e == nil {
			continue
		}
		for i, link := range e.links {
			if link == l {
				e.links = append(e.links[:i], e.links[i+1:]...)
				break
			}
		}
		if e.locked == l {
			e.locked = nil
		}
		if e.candidate == l {
			e.candidate = nil
		}
		if len(e.links) == 0 {
			r.forgetAddrLocked(e)
			delete(r.ends, player)
		}
	}
	if l.match != nil {
		l.match.finish(r.log, reason)
		l.match = nil
	}
	if l.active || reason != "idle" {
		r.log.Info("relay link closed", "players", l.players[:], "reason", reason, "datagrams", l.sent[:])
	}
}

// release drops every link of a player who disconnected.
func (r *gameRelay) release(player uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.ends[player]; e != nil {
		for len(e.links) > 0 {
			r.removeLinkLocked(e.links[0], "disconnect")
		}
	}
}

func (r *gameRelay) sweep(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.links {
		if now.Sub(l.last) > relayIdle {
			r.removeLinkLocked(l, "idle")
		} else if l.match != nil && now.Sub(l.match.last) > matchGap {
			l.match.finish(r.log, "input stopped")
			l.match = nil
		}
	}
	if now.Sub(r.statsAt) >= relayStatsEvery {
		if r.stats != (relayStats{}) {
			active := 0
			for _, l := range r.links {
				if l.active {
					active++
				}
			}
			r.log.Info("relay stats", "players", len(r.ends), "links", len(r.links), "active", active,
				"forwarded", r.stats.forwarded, "probes_answered", r.stats.answered,
				"dropped_unknown", r.stats.unknown, "dropped_rate", r.stats.limited,
				"dropped_unrouted", r.stats.unrouted)
		}
		r.stats, r.statsAt = relayStats{}, now
	}
}

func (r *gameRelay) closeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.links {
		r.removeLinkLocked(l, "shutdown")
	}
}

// selectedLocked is the link that carries the player's non-probe datagrams.
func (r *gameRelay) selectedLocked(e *relayEnd) *relayLink {
	if e.locked != nil {
		return e.locked
	}
	if e.candidate != nil {
		return e.candidate
	}
	for _, l := range e.links {
		if peer := r.ends[l.other(e.player)]; peer != nil && peer.addr.IsValid() {
			return l
		}
	}
	return nil
}

// probeLinkLocked picks the link a kind 1 probe for target belongs to, or nil
// when the relay should not answer it. Only one candidate is answered before
// a link locks, so the client can only pick the link data will follow.
func (r *gameRelay) probeLinkLocked(e *relayEnd, target uint64) *relayLink {
	var named *relayLink
	for _, l := range e.links {
		if peer := r.ends[l.other(e.player)]; peer != nil && peer.addr.IsValid() && peer.armed(target) {
			named = l
			break
		}
	}
	chosen := e.locked
	if chosen == nil {
		chosen = e.candidate
	}
	switch {
	case chosen != nil && named != nil && named != chosen:
		return nil
	case chosen != nil:
		return chosen
	case named != nil:
		e.candidate = named
		return named
	}
	if l := r.selectedLocked(e); l != nil {
		e.candidate = l
		return l
	}
	return nil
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
		if e := r.ends[sender]; e != nil && e.ip == src.Addr() && e.addr != src {
			r.forgetAddrLocked(e)
			e.addr = src
			r.routes[src] = sender
			player, known = sender, true
			r.log.Info("relay endpoint", "player", sender, "addr", src)
			out = append(out, measureProbes(e, now)...)
		}
	}
	if !known {
		r.stats.unknown++
		return out
	}
	from := r.ends[player]
	if from == nil || from.addr != src {
		delete(r.routes, src)
		r.stats.unknown++
		return out
	}
	if !from.allow(now) {
		r.stats.limited++
		return out
	}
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
	if isProbe(data, probeRequest) {
		l := r.probeLinkLocked(from, binary.LittleEndian.Uint64(data[probeEchoOffset:]))
		if l == nil {
			r.stats.unrouted++
			return out
		}
		l.last = now
		reply := binary.LittleEndian.AppendUint32(make([]byte, 0, probeFrameSize), probeHeader)
		reply = append(reply, probeResponse)
		reply = binary.LittleEndian.AppendUint64(reply, l.other(player))
		reply = append(reply, data[probeEchoOffset:]...)
		// A zero timestamp marks a punch without a latency sample.
		if stamp := binary.LittleEndian.Uint64(reply[probeStampOffset:]); stamp != 0 && from.rtt > 0 {
			credit := uint64(float64(from.rtt.Milliseconds()) * probeCredit)
			binary.LittleEndian.PutUint64(reply[probeStampOffset:], stamp+credit*ticksPerMillisecond)
		}
		r.stats.answered++
		return append(out, relayDatagram{src, reply})
	}
	l := r.selectedLocked(from)
	if l == nil {
		r.stats.unrouted++
		return out
	}
	to := r.ends[l.other(player)]
	if to == nil || !to.addr.IsValid() || (to.locked != nil && to.locked != l) {
		// The receiver plays or talks with someone else: a candidate the
		// client did not pick must not reach it.
		r.stats.unrouted++
		return out
	}
	l.last = now
	ack := binary.LittleEndian.Uint32(data)&datagramAck != 0
	if !ack && !l.active && len(data) > datagramHeaderSize && !isProbe(data, probeResponse) {
		l.active = true
		from.locked, to.locked = l, l
		r.log.Info("relay link active", "players", l.players[:])
	}
	payload := data
	if len(data) > datagramHeaderSize && data[datagramHeaderSize] == datagramInputKind && !ack {
		if l.match == nil || now.Sub(l.match.last) > matchGap {
			if l.match != nil {
				l.match.finish(r.log, "new match")
			}
			l.match = newSyncTracker(r.log, r.config.CaptureDir, l.players, now)
		}
		markers := l.match.observe(l.side(player), data, now)
		if r.config.MaskSync && len(markers) > 0 {
			payload = append([]byte(nil), data...)
			for _, offset := range markers {
				payload[offset] &^= markerMask
			}
		}
	}
	if l.match != nil {
		l.match.capture(player, data, now)
	}
	l.sent[l.side(player)]++
	r.stats.forwarded++
	return append(out, relayDatagram{to.addr, payload})
}
