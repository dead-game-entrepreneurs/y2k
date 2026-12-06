package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

func testPolicy(forced bool) (*relayPolicy, *time.Time) {
	p := newRelayPolicy(forced, slog.New(slog.NewTextHandler(io.Discard, nil)))
	clock := time.Unix(1_800_000_000, 0)
	p.now = func() time.Time { return clock }
	return p, &clock
}

func TestRelayPolicyFallsBackAfterFailedDirectAttempt(t *testing.T) {
	forced, _ := testPolicy(true)
	if !forced.relayed(1, 2) {
		t.Fatal("forced mode introduced a pair directly")
	}

	p, clock := testPolicy(false)
	if p.relayed(1, 2) {
		t.Fatal("adaptive mode relayed a fresh pair")
	}
	p.direct(1, 2)
	*clock = clock.Add(time.Second)
	p.retry(1)
	if p.relayed(1, 2) {
		t.Fatal("a retry during the probe window counted as a failure")
	}
	*clock = clock.Add(10 * time.Second)
	p.retry(1)
	if !p.relayed(1, 2) || p.relayed(1, 3) {
		t.Fatal("failure did not relay exactly the failed pair")
	}

	// A match clears the attempt.
	p.direct(1, 3)
	*clock = clock.Add(10 * time.Second)
	p.playing(3)
	p.retry(1)
	if p.relayed(1, 3) {
		t.Fatal("a pair that reached a match was relayed")
	}

	// A retry long after the introduction is a new attempt.
	p.direct(5, 6)
	*clock = clock.Add(2 * time.Minute)
	p.retry(5)
	if p.relayed(5, 6) {
		t.Fatal("a stale attempt counted as a failure")
	}

	// A second failed opponent relays the player with everyone.
	p.direct(1, 4)
	*clock = clock.Add(10 * time.Second)
	p.retry(4)
	if !p.relayed(1, 99) {
		t.Fatal("player who failed with two opponents is still introduced directly")
	}
	if p.relayed(4, 99) {
		t.Fatal("player with one failure was relayed with everyone")
	}

	*clock = clock.Add(relayPairTTL + time.Minute)
	if p.relayed(1, 2) || p.relayed(1, 99) {
		t.Fatal("relay marks did not expire")
	}
	p.direct(7, 8) // sweeps
	if len(p.pairs) != 0 || len(p.players) != 0 || len(p.failures) != 0 {
		t.Fatalf("sweep left %d pairs, %d players, %d failure sets", len(p.pairs), len(p.players), len(p.failures))
	}
}

func TestAdaptiveRelayAddressesFollowThePolicy(t *testing.T) {
	alice, bob := newChallengeLobby(t)
	alice.lobby.relay = quietRelay("203.0.113.50")
	alice.lobby.policy = newRelayPolicy(false, alice.lobby.relay.log)
	ctx := context.Background()
	record := func() []byte {
		t.Helper()
		got := alice.Replies(ctx, vc.Frame{Opcode: 0x36, Payload: binary.LittleEndian.AppendUint64(nil, 2)})
		if len(got) != 1 {
			t.Fatalf("0xb6 = %x", got)
		}
		return got[0][12:16]
	}
	if ip := record(); !bytes.Equal(ip, []byte{203, 0, 113, 2}) {
		t.Fatalf("adaptive 0xb6 = %v, want bob's own address", ip)
	}
	alice.lobby.policy.pairs[linkKey(1, 2)] = time.Now().Add(time.Hour)
	if ip := record(); !bytes.Equal(ip, []byte{203, 0, 113, 50}) {
		t.Fatalf("relayed 0xb6 = %v, want the relay", ip)
	}
	_ = bob
}

func TestAdaptiveRelaySameNATNeedsUsableLANAddresses(t *testing.T) {
	relay := quietRelay("203.0.113.50")
	lobby := &lobbyService{relay: relay, policy: newRelayPolicy(false, relay.log)}
	household := netip.MustParseAddr("198.51.100.7")
	session := func(id uint64, lan string) *lobbySession {
		return &lobbySession{lobby: lobby, player: vc.Player{ID: id}, peerIP: household, lanIP: netip.MustParseAddr(lan)}
	}
	// Emulators in sockets mode report their own virtual address.
	pc, tablet := session(1, "192.0.2.100"), session(2, "192.0.2.100")
	if !lobby.relayed(pc, tablet) || pc.addressOf(tablet) != relay.public {
		t.Fatal("same-NAT emulators were introduced without the relay")
	}
	// Consoles that report real LAN addresses connect over the LAN.
	a, b := session(3, "192.168.2.19"), session(4, "192.168.2.77")
	if lobby.relayed(a, b) || a.addressOf(b) != [4]byte{192, 168, 2, 77} {
		t.Fatalf("same-NAT consoles got %v, want the LAN address", a.addressOf(b))
	}
	// Players in different homes start direct.
	far := &lobbySession{lobby: lobby, player: vc.Player{ID: 5}, peerIP: netip.MustParseAddr("192.0.2.200")}
	if lobby.relayed(pc, far) {
		t.Fatal("players in different homes were relayed before any failure")
	}
}
