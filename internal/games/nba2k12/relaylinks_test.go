package nba2k12

import (
	"bytes"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

func relayPlayer(id uint64, ip string, matchID uint64) *lobbySession {
	return &lobbySession{player: vc.Player{ID: id}, peerIP: netip.MustParseAddr(ip), matchID: matchID}
}

// A searcher introduced to several Quick Match hosts probes all of them. The
// relay answers only one candidate, so the client can only pick the host its
// data will reach, and a host it did not pick cannot reach it.
func TestRelayAnswersOneCandidateAndLocksOnData(t *testing.T) {
	relay := quietRelay("203.0.113.50")
	searcher := relayPlayer(10, "192.0.2.10", 100)
	first, second := relayPlayer(11, "198.51.100.11", 101), relayPlayer(12, "198.51.100.12", 102)
	sUDP := netip.MustParseAddrPort("192.0.2.10:40000")
	h1UDP, h2UDP := netip.MustParseAddrPort("198.51.100.11:23658"), netip.MustParseAddrPort("198.51.100.12:23658")
	relay.pair(searcher, first)
	relay.pair(searcher, second)
	now := time.Now()
	route := func(data []byte, src netip.AddrPort) (netip.AddrPort, []byte, bool) {
		t.Helper()
		return forwarded(t, relay.route(data, src, now))
	}
	route(probe(2, 11, 0), h1UDP) // hosts prove their endpoints
	route(probe(2, 12, 0), h2UDP)

	if dst, reply, ok := route(probe(1, 10, 102), sUDP); !ok || dst != sUDP || !bytes.Equal(reply, probe(2, 12, 102)) {
		t.Fatalf("probe for the second host = %v %x %t", dst, reply, ok)
	}
	if _, _, ok := route(probe(1, 10, 101), sUDP); ok {
		t.Fatal("answered a second candidate")
	}
	if dst, _, ok := route(handshake(10), sUDP); !ok || dst != h2UDP {
		t.Fatalf("searcher data went to %v, %t; want the answered host", dst, ok)
	}
	if _, _, ok := route(handshake(11), h1UDP); ok {
		t.Fatal("a host the searcher did not pick reached it")
	}
	if dst, _, ok := route(handshake(12), h2UDP); !ok || dst != sUDP {
		t.Fatalf("picked host's reply went to %v, %t", dst, ok)
	}
}

// Separate pairs run side by side, and a lobby member linked to several
// others follows the link the server locked for a challenge.
func TestRelayRunsPairsSideBySideAndHonoursLocks(t *testing.T) {
	relay := quietRelay("203.0.113.50")
	a, b := relayPlayer(1, "192.0.2.1", 0), relayPlayer(2, "192.0.2.2", 0)
	c, d := relayPlayer(3, "192.0.2.3", 0), relayPlayer(4, "192.0.2.4", 0)
	udp := func(p *lobbySession) netip.AddrPort { return netip.AddrPortFrom(p.peerIP, 23658) }
	relay.pair(a, b)
	relay.pair(c, d)
	relay.pair(a, c) // lobby introduction
	now := time.Now()
	for _, p := range []*lobbySession{a, b, c, d} {
		relay.route(probe(2, p.player.ID, 0), udp(p), now)
	}
	relay.prefer(c, d)
	if dst, _, ok := forwarded(t, relay.route(handshake(3), udp(c), now)); !ok || dst != udp(d) {
		t.Fatalf("locked pair routed to %v, %t", dst, ok)
	}
	relay.prefer(a, b)
	if dst, _, ok := forwarded(t, relay.route(handshake(1), udp(a), now)); !ok || dst != udp(b) {
		t.Fatalf("second pair routed to %v, %t", dst, ok)
	}
	if dst, _, ok := forwarded(t, relay.route(handshake(4), udp(d), now)); !ok || dst != udp(c) {
		t.Fatalf("first pair reply routed to %v, %t", dst, ok)
	}

	// A quiet lock is released by the next introduction.
	relay.links[linkKey(1, 2)].last = now.Add(-time.Minute)
	e := relay.relayEndFor(1)
	relay.pair(a, d)
	if e.locked != nil {
		t.Fatal("quiet lock survived a new introduction")
	}

	relay.release(1)
	if relay.links[linkKey(1, 2)] != nil || relay.links[linkKey(1, 3)] != nil || relay.ends[1] != nil {
		t.Fatal("release left the player's links")
	}
	if relay.links[linkKey(3, 4)] == nil {
		t.Fatal("release removed another pair")
	}
}

func TestRelayLimitsRateAndLinks(t *testing.T) {
	relay := newGameRelay(netip.MustParseAddr("203.0.113.50"), slog.New(slog.NewTextHandler(io.Discard, nil)), relayConfig{})
	a, b := relayPlayer(1, "192.0.2.1", 0), relayPlayer(2, "192.0.2.2", 0)
	relay.prefer(a, b)
	aUDP, bUDP := netip.MustParseAddrPort("192.0.2.1:23658"), netip.MustParseAddrPort("192.0.2.2:23658")
	now := time.Now()
	relay.route(probe(2, 2, 0), bUDP, now)
	for i := 0; i < int(relayBurst)+50; i++ {
		relay.route(handshake(1), aUDP, now)
	}
	if relay.stats.limited < 50 {
		t.Fatalf("limited %d datagrams, want at least 50", relay.stats.limited)
	}
	if !relay.ends[1].allow(now.Add(time.Second)) {
		t.Fatal("bucket did not refill")
	}

	for id := uint64(100); id < 100+relayMaxLinksPerPlayer+5; id++ {
		relay.pair(a, relayPlayer(id, "198.51.100.1", 0))
	}
	if n := len(relay.ends[1].links); n != relayMaxLinksPerPlayer {
		t.Fatalf("player holds %d links, want %d", n, relayMaxLinksPerPlayer)
	}
	if relay.links[linkKey(1, 2)] == nil {
		t.Fatal("link limit evicted the locked link")
	}
}

func (r *gameRelay) relayEndFor(player uint64) *relayEnd {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ends[player]
}
