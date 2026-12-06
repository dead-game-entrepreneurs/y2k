package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

func quietRelay(public string) *gameRelay {
	return newGameRelay(netip.MustParseAddr(public), slog.New(slog.NewTextHandler(io.Discard, nil)), relayConfig{})
}

// probe builds the 29-byte kind 1 or 2 frame from 0x001f63e8.
func probe(kind byte, sender, advertisement uint64) []byte {
	frame := binary.LittleEndian.AppendUint32(nil, 27)
	frame = append(frame, kind)
	frame = binary.LittleEndian.AppendUint64(frame, sender)
	frame = binary.LittleEndian.AppendUint64(frame, advertisement)
	return binary.LittleEndian.AppendUint64(frame, 0)
}

// handshake builds a kind 0 datagram, which carries the sender ID like every
// kind except gameplay input.
func handshake(sender uint64) []byte {
	frame := binary.LittleEndian.AppendUint32(nil, 17)
	frame = append(frame, 0)
	frame = binary.LittleEndian.AppendUint64(frame, sender)
	return binary.LittleEndian.AppendUint64(frame, 1)
}

// forwarded returns the single datagram route sends, if any, ignoring the
// relay's own round-trip probes.
func forwarded(t *testing.T, out []relayDatagram) (netip.AddrPort, []byte, bool) {
	t.Helper()
	var kept []relayDatagram
	for _, d := range out {
		if isProbe(d.payload, probeRequest) && binary.LittleEndian.Uint64(d.payload[probeStampOffset:])&^measureMask == measureTag {
			continue
		}
		kept = append(kept, d)
	}
	if len(kept) > 1 {
		t.Fatalf("route sent %d datagrams", len(kept))
	}
	if len(kept) == 0 {
		return netip.AddrPort{}, nil, false
	}
	return kept[0].dst, kept[0].payload, true
}

func TestRelayRoutesIntroducedPlayers(t *testing.T) {
	relay := quietRelay("203.0.113.50")
	host := &lobbySession{player: vc.Player{ID: 1}, peerIP: netip.MustParseAddr("198.51.100.1")}
	guest := &lobbySession{player: vc.Player{ID: 2}, peerIP: netip.MustParseAddr("192.0.2.2")}
	hostUDP := netip.MustParseAddrPort("198.51.100.1:23658")
	guestUDP := netip.MustParseAddrPort("192.0.2.2:40000") // remapped by the guest's NAT
	now := time.Now()
	route := func(data []byte, src netip.AddrPort) (netip.AddrPort, []byte, bool) {
		t.Helper()
		return forwarded(t, relay.route(data, src, now))
	}

	if _, _, ok := route(probe(2, 1, 9), hostUDP); ok {
		t.Fatal("routed a datagram before the players were introduced")
	}
	relay.pair(guest, host)
	if _, _, ok := route(probe(2, 1, 9), hostUDP); ok {
		t.Fatal("forwarded to a guest whose address is unknown")
	}
	if _, _, ok := route(handshake(2), netip.MustParseAddrPort("203.0.113.99:23658")); ok {
		t.Fatal("bound a guest route from the wrong IPv4")
	}
	if dst, reply, ok := route(probe(1, 2, 9), guestUDP); !ok || dst != guestUDP || !bytes.Equal(reply, probe(2, 1, 9)) {
		t.Fatalf("probe answer = %v %x %t", dst, reply, ok)
	}
	if dst, data, ok := route(handshake(2), guestUDP); !ok || dst != hostUDP || !bytes.Equal(data, handshake(2)) {
		t.Fatalf("guest handshake routed to %v, %t", dst, ok)
	}
	input := append(binary.LittleEndian.AppendUint32(nil, 3), datagramInputKind, 5)
	if dst, _, ok := route(input, hostUDP); !ok || dst != guestUDP {
		t.Fatalf("host input routed to %v, %t", dst, ok)
	}
	ack := binary.LittleEndian.AppendUint32(nil, datagramAck|7)
	if dst, _, ok := route(ack, guestUDP); !ok || dst != hostUDP {
		t.Fatalf("guest ack routed to %v, %t", dst, ok)
	}
	if _, _, ok := route(input, netip.MustParseAddrPort("192.0.2.2:40001")); ok {
		t.Fatal("routed input from an unproven port")
	}

	// A later introduction adds a link; the pair already playing keeps theirs.
	other := &lobbySession{player: vc.Player{ID: 3}, peerIP: netip.MustParseAddr("192.0.2.3")}
	relay.pair(host, other)
	if dst, _, ok := route(handshake(2), guestUDP); !ok || dst != hostUDP {
		t.Fatalf("guest lost its route when the host was introduced again: %v %t", dst, ok)
	}
	relay.sweep(now.Add(relayIdle + time.Second))
	if len(relay.links) != 0 || len(relay.ends) != 0 || len(relay.routes) != 0 {
		t.Fatalf("idle sweep left %d links, %d ends and %d routes", len(relay.links), len(relay.ends), len(relay.routes))
	}
}

func TestRelayMeasuresRoundTripAndCreditsProbes(t *testing.T) {
	relay := quietRelay("203.0.113.50")
	host := &lobbySession{player: vc.Player{ID: 1}, peerIP: netip.MustParseAddr("198.51.100.1"), matchID: 7}
	guest := &lobbySession{player: vc.Player{ID: 2}, peerIP: netip.MustParseAddr("192.0.2.2"), matchID: 8, probeID: 0x22}
	relay.pair(host, guest)
	hostUDP, guestUDP := netip.MustParseAddrPort("198.51.100.1:23658"), netip.MustParseAddrPort("192.0.2.2:23658")
	now := time.Now()
	relay.route(probe(2, 1, 7), hostUDP, now)

	// Proving the guest's endpoint asks its responder for both armed IDs.
	out := relay.route(handshake(2), guestUDP, now)
	var measures [][]byte
	for _, d := range out {
		if d.dst == guestUDP && isProbe(d.payload, probeRequest) {
			measures = append(measures, d.payload)
		}
	}
	if len(measures) != 2 || binary.LittleEndian.Uint64(measures[0][probeEchoOffset:]) != 8 ||
		binary.LittleEndian.Uint64(measures[1][probeEchoOffset:]) != 0x22 {
		t.Fatalf("round-trip probes = %x", measures)
	}
	request := probe(1, 2, 7)
	binary.LittleEndian.PutUint64(request[probeStampOffset:], 1_000_000)
	if _, reply, _ := forwarded(t, relay.route(request, guestUDP, now)); binary.LittleEndian.Uint64(reply[probeStampOffset:]) != 1_000_000 {
		t.Fatal("credited a probe before the round trip was measured")
	}

	// The responder echoes the tagged timestamp 220 ms later.
	echo := probe(2, 2, 8)
	copy(echo[probeStampOffset:], measures[0][probeStampOffset:])
	if out := relay.route(echo, guestUDP, now.Add(220*time.Millisecond)); len(out) != 0 {
		t.Fatalf("forwarded the relay's own echo: %v", out)
	}
	_, reply, ok := forwarded(t, relay.route(request, guestUDP, now))
	if !ok {
		t.Fatal("probe was not answered")
	}
	if got, want := binary.LittleEndian.Uint64(reply[probeStampOffset:]), uint64(1_000_000+165*ticksPerMillisecond); got != want {
		t.Fatalf("echoed timestamp %d, want %d", got, want)
	}
	if _, reply, _ := forwarded(t, relay.route(probe(1, 2, 7), guestUDP, now)); binary.LittleEndian.Uint64(reply[probeStampOffset:]) != 0 {
		t.Fatal("a zero timestamp punch gained a latency sample")
	}
}

// inputDatagram builds a kind 4 datagram with one-pad records, as 0x0012f5f0
// does, starting at frame first.
func inputDatagram(first int, markers ...byte) []byte {
	data := append(binary.LittleEndian.AppendUint32(nil, 0), datagramInputKind, byte(first&0x7f))
	for _, m := range markers {
		data = append(data, m, 0x01, 0, 0, 0)
		data = append(data, make([]byte, 6)...)
	}
	return data
}

func TestRelayTracksAndMasksSyncMarkers(t *testing.T) {
	relay := newGameRelay(netip.MustParseAddr("203.0.113.50"), slog.New(slog.NewTextHandler(io.Discard, nil)),
		relayConfig{MaskSync: true, CaptureDir: t.TempDir()})
	a := &lobbySession{player: vc.Player{ID: 1}, peerIP: netip.MustParseAddr("198.51.100.1")}
	b := &lobbySession{player: vc.Player{ID: 2}, peerIP: netip.MustParseAddr("192.0.2.2")}
	relay.pair(a, b)
	aUDP, bUDP := netip.MustParseAddrPort("198.51.100.1:23658"), netip.MustParseAddrPort("192.0.2.2:23658")
	now := time.Now()
	relay.route(handshake(1), aUDP, now)
	relay.route(handshake(2), bUDP, now)

	// The first seven-bit frame number, 126, counts as frame -2 because a match
	// starts with negative pre-roll frames. Frames -2 to 1 wrap the seven-bit
	// number, and frame 0 disagrees.
	_, masked, ok := forwarded(t, relay.route(inputDatagram(126, 5, 6, 7, 8), aUDP, now))
	if !ok {
		t.Fatal("input was not forwarded")
	}
	for i := 0; i < 4; i++ {
		if masked[datagramHeaderSize+2+i*11]&markerMask != 0 {
			t.Fatalf("marker %d was not masked: %x", i, masked)
		}
	}
	relay.route(inputDatagram(126, 5, 6, 9, 8), bUDP, now)
	match := relay.links[linkKey(1, 2)].match
	if match.compared != 4 || match.mismatched != 1 || match.first != 0 {
		t.Fatalf("compared %d, mismatched %d, first %d", match.compared, match.mismatched, match.first)
	}
	// Redundant copies of earlier frames are not compared twice.
	relay.route(inputDatagram(127, 6, 7, 8), aUDP, now)
	if match.compared != 4 {
		t.Fatalf("recompared redundant frames: %d", match.compared)
	}
	for frame := 130; frame < 130+syncRecovery; frame++ {
		relay.route(inputDatagram(frame, 3), aUDP, now)
		relay.route(inputDatagram(frame, 3), bUDP, now)
	}
	if match.recovered != 1 {
		t.Fatalf("recoveries = %d", match.recovered)
	}
	files, _ := filepath.Glob(filepath.Join(relay.config.CaptureDir, "relay-*"))
	relay.sweep(now.Add(relayIdle + time.Second))
	if len(files) != 2 {
		t.Fatalf("capture files = %v", files)
	}
	frames, _ := os.ReadFile(files[1])
	if !bytes.Contains(frames, []byte("\n0,7,9,true,false,")) {
		t.Fatalf("frame capture missing the mismatch:\n%s", frames)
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
	exchange := func(from, to *net.UDPConn, data []byte) []byte {
		t.Helper()
		buffer := make([]byte, 64)
		for range 20 {
			send(from, data)
			to.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			if n, addr, err := to.ReadFromUDP(buffer); err == nil {
				if addr.Port != relayAddr.Port {
					t.Fatalf("datagram came from %v, not the relay", addr)
				}
				return buffer[:n]
			}
		}
		t.Fatal("no datagram arrived")
		return nil
	}
	send(hostConn, probe(2, 1, 9))
	if got := exchange(guestConn, guestConn, probe(1, 2, 9)); !bytes.Equal(got, probe(2, 1, 9)) {
		t.Fatalf("guest probe answer %x", got)
	}
	if got := exchange(guestConn, hostConn, handshake(2)); !bytes.Equal(got, handshake(2)) {
		t.Fatalf("host received %x", got)
	}
	if got := exchange(hostConn, guestConn, handshake(1)); !bytes.Equal(got, handshake(1)) {
		t.Fatalf("guest received %x", got)
	}
}

func TestForcedRelayReplacesPeerAddresses(t *testing.T) {
	alice, bob := newChallengeLobby(t)
	alice.lobby.relay = quietRelay("203.0.113.50")
	alice.lobby.policy = newRelayPolicy(true, alice.lobby.relay.log)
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
	if alice.lobby.relay.links[linkKey(1, 2)] == nil {
		t.Fatal("introduction did not link the players on the relay")
	}
}

func TestSyncTrackerReportsStalls(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	now := time.Now()
	match := newSyncTracker(log, "", [2]uint64{1, 2}, now)
	// The first frame number, 122, is pre-roll frame -6.
	match.observe(0, inputDatagram(122, 1), now)
	match.observe(1, inputDatagram(122, 1), now)
	if match.frames[0] != -6 {
		t.Fatalf("first frame = %d, want -6", match.frames[0])
	}
	match.observe(0, inputDatagram(123, 2), now.Add(4*time.Second))
	if !strings.Contains(buf.String(), "relay input stalled") || !strings.Contains(buf.String(), "player=2") {
		t.Fatalf("stall not logged:\n%s", buf.String())
	}
	match.observe(1, inputDatagram(123, 2), now.Add(5*time.Second))
	if !strings.Contains(buf.String(), "relay input resumed") {
		t.Fatalf("resume not logged:\n%s", buf.String())
	}
	match.observe(0, inputDatagram(124, 3), now.Add(9*time.Second))
	match.finish(log, "input stopped")
	if !strings.Contains(buf.String(), "stopped_first=2") {
		t.Fatalf("first stopped side not logged:\n%s", buf.String())
	}
}

func TestSyncTrackerReportsDesyncContext(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	now := time.Now()
	match := newSyncTracker(log, "", [2]uint64{1, 2}, now)
	match.observe(0, inputDatagram(0, 4, 5, 6), now)
	match.observe(1, inputDatagram(0, 4, 5, 9), now)
	out := buf.String()
	if !strings.Contains(out, "relay desync detail") || !strings.Contains(out, "1: m5 s00 f0000 p000000000000 | m5") {
		t.Fatalf("desync detail missing:\n%s", out)
	}
}
