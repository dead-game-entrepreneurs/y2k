package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

func quietRelay(public string) *gameRelay {
	return newGameRelay(netip.MustParseAddr(public), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// probe builds the 29-byte kind 1 or 2 frame from 0x001f63e8.
func probe(kind byte, sender, advertisement uint64) []byte {
	frame := binary.LittleEndian.AppendUint32(nil, 27)
	frame = append(frame, kind)
	frame = binary.LittleEndian.AppendUint64(frame, sender)
	frame = binary.LittleEndian.AppendUint64(frame, advertisement)
	return binary.LittleEndian.AppendUint64(frame, 0)
}

func TestRelayRoutesIntroducedPlayers(t *testing.T) {
	relay := quietRelay("203.0.113.50")
	host := &lobbySession{player: vc.Player{ID: 1}, peerIP: netip.MustParseAddr("198.51.100.1")}
	guest := &lobbySession{player: vc.Player{ID: 2}, peerIP: netip.MustParseAddr("192.0.2.2")}
	hostUDP := netip.MustParseAddrPort("198.51.100.1:23658")
	guestUDP := netip.MustParseAddrPort("192.0.2.2:40000") // remapped by the guest's NAT
	now := time.Now()

	if _, ok := relay.route(probe(2, 1, 9), hostUDP, now); ok {
		t.Fatal("routed a datagram before the players were introduced")
	}
	relay.pair(guest, host)
	if _, ok := relay.route(probe(2, 1, 9), hostUDP, now); ok {
		t.Fatal("forwarded to a guest whose address is unknown")
	}
	// A forged sender ID from another address does not take the guest's route.
	if _, ok := relay.route(probe(1, 2, 9), netip.MustParseAddrPort("203.0.113.99:23658"), now); ok {
		t.Fatal("bound a guest route from the wrong IPv4")
	}
	if dst, ok := relay.route(probe(1, 2, 9), guestUDP, now); !ok || dst != hostUDP {
		t.Fatalf("guest probe routed to %v, %t", dst, ok)
	}
	// Gameplay input (kind 4) and acknowledgements carry no sender ID.
	input := append(binary.LittleEndian.AppendUint32(nil, 3), datagramInputKind, 5, 0)
	if dst, ok := relay.route(input, hostUDP, now); !ok || dst != guestUDP {
		t.Fatalf("host input routed to %v, %t", dst, ok)
	}
	ack := binary.LittleEndian.AppendUint32(nil, datagramAck|7)
	if dst, ok := relay.route(ack, guestUDP, now); !ok || dst != hostUDP {
		t.Fatalf("guest ack routed to %v, %t", dst, ok)
	}
	if _, ok := relay.route(input, netip.MustParseAddrPort("192.0.2.2:40001"), now); ok {
		t.Fatal("routed input from an unproven port")
	}

	// A new introduction replaces the pairing, and idle pairings expire.
	other := &lobbySession{player: vc.Player{ID: 3}, peerIP: netip.MustParseAddr("192.0.2.3")}
	relay.pair(host, other)
	if _, ok := relay.route(probe(1, 2, 9), guestUDP, now); ok {
		t.Fatal("old guest still routed after the host was paired again")
	}
	relay.sweep(now.Add(relayIdle + time.Second))
	if len(relay.pairs) != 0 || len(relay.routes) != 0 {
		t.Fatalf("idle sweep left %d pairs and %d routes", len(relay.pairs), len(relay.routes))
	}
}

func TestRelayForwardsOverUDP(t *testing.T) {
	relay := quietRelay("203.0.113.50")
	serve, err := relay.open(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	relayAddr := relay.conn.LocalAddr().(*net.UDPAddr)
	dial := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	hostConn, guestConn := dial(), dial()
	loopback := netip.MustParseAddr("127.0.0.1")
	relay.pair(&lobbySession{player: vc.Player{ID: 1}, peerIP: loopback}, &lobbySession{player: vc.Player{ID: 2}, peerIP: loopback})

	send := func(conn *net.UDPConn, data []byte) {
		t.Helper()
		if _, err := conn.WriteToUDP(data, relayAddr); err != nil {
			t.Fatal(err)
		}
	}
	receive := func(conn *net.UDPConn) []byte {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		buffer := make([]byte, 64)
		n, from, err := conn.ReadFromUDP(buffer)
		if err != nil {
			t.Fatal(err)
		}
		if from.Port != relayAddr.Port {
			t.Fatalf("datagram came from %v, not the relay", from)
		}
		return buffer[:n]
	}
	send(hostConn, probe(2, 1, 9)) // the host's punch after its 0x06 notice
	// Retry until the host's route is learned, as the stock client does.
	want := probe(1, 2, 9)
	var got []byte
	for range 20 {
		send(guestConn, want)
		hostConn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		buffer := make([]byte, 64)
		if n, _, err := hostConn.ReadFromUDP(buffer); err == nil {
			got = buffer[:n]
			break
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("host received %x, want %x", got, want)
	}
	reply := probe(2, 1, 9)
	send(hostConn, reply)
	if got := receive(guestConn); !bytes.Equal(got, reply) {
		t.Fatalf("guest received %x", got)
	}
}

func TestForcedRelayReplacesPeerAddresses(t *testing.T) {
	alice, bob := newChallengeLobby(t)
	alice.lobby.relay = quietRelay("203.0.113.50")
	ctx := context.Background()
	got := alice.Replies(ctx, vc.Frame{Opcode: 0x36, Payload: binary.LittleEndian.AppendUint64(nil, 2)})
	if len(got) != 1 || !bytes.Equal(got[0][12:16], []byte{203, 0, 113, 50}) {
		t.Fatalf("0xb6 = %x, want the relay address", got)
	}
	request := binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint32(nil, 1), 0xbbbb0002)
	alice.Replies(ctx, vc.Frame{Opcode: 0x06, Payload: request})
	if frames := bob.take(); len(frames) != 1 || !bytes.Equal(frames[0].Payload[8:], []byte{203, 0, 113, 50}) {
		t.Fatalf("probe notice = %+v, want the relay address", frames)
	}
	if p := alice.lobby.relay.pairs[1]; p == nil || p != alice.lobby.relay.pairs[2] {
		t.Fatal("introduction did not pair the players on the relay")
	}
}
