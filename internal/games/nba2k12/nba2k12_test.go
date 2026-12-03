package nba2k12

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"testing"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
	"github.com/dead-game-entrepreneurs/y2k/internal/storage"
)

func TestStartupAndVIPReplies(t *testing.T) {
	player := vc.Player{ID: 1, Name: "TestPlayer"}
	profiles := &storage.MemoryProfiles{}
	session := Definition().OpenSession(player, netip.Addr{}, nil, game.Services{Profiles: profiles})
	defer session.Close()
	list := replies(vc.Frame{Opcode: 0x22, Payload: []byte{7, 0, 0, 0}})
	if len(list) != 1 || !bytes.Equal(list[0], []byte{7, 0, 0, 0, 0, 0, 0, 0}) {
		t.Fatalf("startup list = %x", list)
	}

	request := []byte{0, 0, 1, 0, 1, 0, 0, 0, 0, 0, 0, 0, 'V', 'I', 'P', 0}
	var profile []byte
	for _, chunk := range session.Replies(t.Context(), vc.Frame{Opcode: 0x4c, Payload: request}) {
		if len(chunk) < 8 {
			t.Fatalf("short chunk: %x", chunk)
		}
		offset, size := binary.LittleEndian.Uint32(chunk), binary.LittleEndian.Uint32(chunk[4:])
		if int(offset) != len(profile) || int(size) != len(chunk)-8 || size > 1024 {
			t.Fatalf("unexpected chunk %d+%d (%d bytes)", offset, size, len(chunk))
		}
		profile = append(profile, chunk[8:]...)
	}
	if len(profile) != 0x8078 || binary.LittleEndian.Uint32(profile) != 0x8078 {
		t.Fatalf("profile has %d bytes", len(profile))
	}
	if !bytes.Equal(profile[4:26], []byte("T\x00e\x00s\x00t\x00P\x00l\x00a\x00y\x00e\x00r\x00\x00\x00")) {
		t.Fatal("missing UTF-16 profile name")
	}
	request[4] = 2
	if got := session.Replies(t.Context(), vc.Frame{Opcode: 0x4c, Payload: request}); len(got) != 1 || !bytes.Equal(got[0], make([]byte, 8)) {
		t.Fatalf("offer for another account = %x", got)
	}
}

func TestStartupRecordReplies(t *testing.T) {
	// One scope-1 row for player 1, using the retail nine fields in wire order.
	request, err := hex.DecodeString(
		"01000000" + "01000000010000000000000009000000" +
			"01000100ffffffffffffffff" + "02000100ffffffffffffffff" +
			"03000100ffffffffffffffff" + "04000100ffffffffffffffff" +
			"05000100ffffffffffffffff" + "06000100ffffffffffffffff" +
			"09000100ffffffffffffffff" + "feff0200ffffffffffffffff" +
			"ffff0100ffffffffffffffff",
	)
	if err != nil {
		t.Fatal(err)
	}
	frame := vc.Frame{Opcode: 0x50, Payload: request}
	got := (&lobbySession{}).rankReplies(t.Context(), frame)
	want := bytes.Clone(request)
	for offset := 24; offset < len(want); offset += 12 {
		clear(want[offset : offset+8])
	}
	if frame.ReplyOpcode() != 0xd0 || len(got) != 1 || !bytes.Equal(got[0], want) {
		t.Fatalf("record reply = %x", got)
	}
	for _, size := range []int{3, 19, len(request) - 1} {
		frame.Payload = request[:size]
		if got := (&lobbySession{}).rankReplies(t.Context(), frame); got != nil {
			t.Fatalf("accepted truncated %d-byte record query", size)
		}
	}

	rating := vc.Frame{Opcode: 0x0f, Payload: []byte{1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0}}
	if got := (&lobbySession{}).rankReplies(t.Context(), rating); rating.ReplyOpcode() != 0x8e || len(got) != 1 || !bytes.Equal(got[0], make([]byte, 4)) {
		t.Fatalf("rating reply = %02x %x", rating.ReplyOpcode(), got)
	}

	leaderboard := vc.Frame{Opcode: 0x52, Payload: make([]byte, 26)}
	binary.LittleEndian.PutUint32(leaderboard.Payload, 1)
	binary.LittleEndian.PutUint32(leaderboard.Payload[16:], 5)
	binary.LittleEndian.PutUint32(leaderboard.Payload[20:], 1)
	binary.LittleEndian.PutUint16(leaderboard.Payload[24:], 2)
	if got := (&lobbySession{}).rankReplies(t.Context(), leaderboard); leaderboard.ReplyOpcode() != 0xd2 || len(got) != 1 || !bytes.Equal(got[0], make([]byte, 8)) {
		t.Fatalf("leaderboard reply = %02x %x", leaderboard.ReplyOpcode(), got)
	}
}

func TestEmptyDetailedRatingReply(t *testing.T) {
	frame := vc.Frame{Opcode: 0x1c, Payload: []byte{1, 0, 0, 0, 0, 0, 0, 0, 15, 0, 0, 0}}
	if got := (&lobbySession{}).rankReplies(t.Context(), frame); frame.ReplyOpcode() != 0x8f || len(got) != 1 || !bytes.Equal(got[0], make([]byte, 54)) {
		t.Fatalf("detailed rating reply = %02x %x", frame.ReplyOpcode(), got)
	}

	frame.Payload = frame.Payload[:11]
	if got := (&lobbySession{}).rankReplies(t.Context(), frame); got != nil {
		t.Fatalf("accepted truncated detailed rating request: %x", got)
	}
}
