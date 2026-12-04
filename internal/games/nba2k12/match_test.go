package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

func TestPrivateMatchSearchIntroducesAcceptedGuest(t *testing.T) {
	const id = 0x1020304050607080
	lobby := &lobbyService{matches: make(map[uint64]matchAdvertisement)}
	var notices []vc.Frame
	host := &lobbySession{
		lobby:  lobby,
		player: vc.Player{ID: 1},
		peerIP: netip.MustParseAddr("192.0.2.1"),
		notify: func(frame vc.Frame) { notices = append(notices, frame) },
	}
	guest := &lobbySession{lobby: lobby, player: vc.Player{ID: 2}, peerIP: netip.MustParseAddr("192.0.2.2")}
	lobby.matches[id] = matchAdvertisement{host: host, private: true, options: make([]byte, 0xb0)}
	var query []byte
	for _, field := range []uint32{matchModePrivate, 1, 1, 16, 0, 8} {
		query = binary.LittleEndian.AppendUint32(query, field)
	}
	search := vc.Frame{Opcode: 0x33, Payload: binary.LittleEndian.AppendUint64(query, id)}
	find := func() []byte {
		t.Helper()
		replies := guest.Replies(context.Background(), search)
		if len(replies) != 1 || len(replies[0]) < 8 {
			t.Fatalf("unexpected search replies %x", replies)
		}
		return replies[0]
	}
	noMatch := func() {
		t.Helper()
		if body := find(); len(body) != 8 || binary.LittleEndian.Uint32(body[4:]) != matchSearchComplete || len(notices) != 0 {
			t.Fatalf("unauthorized search replied %x and sent %d notices", body, len(notices))
		}
	}
	noMatch()
	guest.privateMatch = privateMatchAccess{id: id, host: host, expires: time.Now().Add(-time.Minute)}
	noMatch()
	guest.privateMatch.expires = time.Now().Add(time.Minute)
	saved := lobby.matches[id]
	delete(lobby.matches, id)
	noMatch()
	lobby.matches[id] = saved

	body := find()
	if len(body) != 244 || binary.LittleEndian.Uint32(body[4:]) != matchSearchComplete|1 ||
		binary.LittleEndian.Uint64(body[8:]) != id || !bytes.Equal(body[16:20], []byte{192, 0, 2, 1}) {
		t.Fatalf("unexpected private match result %x", body)
	}
	want := append(binary.LittleEndian.AppendUint64(nil, id), 192, 0, 2, 2)
	if len(notices) != 1 || notices[0].Opcode != 0x06 || notices[0].Token != 0 || !bytes.Equal(notices[0].Payload, want) {
		t.Fatalf("expected a host notice with match ID and guest IPv4, got %+v", notices)
	}
}

func TestSimultaneousQuickMatchKeepsOneHost(t *testing.T) {
	lobby := &lobbyService{matches: make(map[uint64]matchAdvertisement)}
	var aliceFrames, bobFrames []vc.Frame
	alice := &lobbySession{lobby: lobby, player: vc.Player{ID: 1}, peerIP: netip.MustParseAddr("192.0.2.1"), matchID: 10,
		notify: func(frame vc.Frame) { aliceFrames = append(aliceFrames, frame) }}
	bob := &lobbySession{lobby: lobby, player: vc.Player{ID: 2}, peerIP: netip.MustParseAddr("192.0.2.2"), matchID: 11,
		notify: func(frame vc.Frame) { bobFrames = append(bobFrames, frame) }}
	lobby.matches[10] = matchAdvertisement{host: alice, version: 3}
	lobby.matches[11] = matchAdvertisement{host: bob, version: 3}
	probe := func(from *lobbySession, id uint64) uint32 {
		t.Helper()
		replies := from.Replies(context.Background(), vc.Frame{Opcode: 0x06,
			Payload: binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint32(nil, 1), id)})
		if len(replies) != 1 || len(replies[0]) != 12 {
			t.Fatalf("0x86 = %x", replies)
		}
		return binary.LittleEndian.Uint32(replies[0][8:])
	}
	if probe(alice, 11) != 1 || len(bobFrames) != 1 {
		t.Fatalf("first introduction failed; Bob received %d notices", len(bobFrames))
	}
	if probe(bob, 10) != 0 || len(aliceFrames) != 0 {
		t.Fatalf("crossed introduction was accepted; Alice received %d notices", len(aliceFrames))
	}
	alice.probed.at = time.Now().Add(-time.Minute)
	if probe(bob, 10) != 1 || len(aliceFrames) != 1 {
		t.Fatal("a later search after the window was refused")
	}
}

func TestQuickMatchIgnoresVersionAttribute(t *testing.T) {
	lobby := &lobbyService{matches: make(map[uint64]matchAdvertisement)}
	var notices []vc.Frame
	host := &lobbySession{lobby: lobby, player: vc.Player{ID: 1}, peerIP: netip.MustParseAddr("192.0.2.1"), matchID: 10,
		notify: func(frame vc.Frame) { notices = append(notices, frame) }}
	searcher := &lobbySession{lobby: lobby, player: vc.Player{ID: 2}, peerIP: netip.MustParseAddr("192.0.2.2"), matchID: 11}
	lobby.matches[10] = matchAdvertisement{host: host, version: 0x3c0027}     // PS2
	lobby.matches[11] = matchAdvertisement{host: searcher, version: 0x3b0027} // PCSX2 with nearest division
	replies := searcher.Replies(context.Background(), vc.Frame{Opcode: 0x06,
		Payload: binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint32(nil, 1), 10)})
	if len(replies) != 1 || binary.LittleEndian.Uint32(replies[0][8:]) != 1 || len(notices) != 1 {
		t.Fatalf("0x86 = %x with %d host notices", replies, len(notices))
	}
}
