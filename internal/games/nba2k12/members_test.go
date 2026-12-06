package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

func TestLobbyMemberEvents(t *testing.T) {
	definition := Definition()
	open := func(id uint64, name string) *countClient {
		client := &countClient{}
		client.Session = definition.OpenSession(vc.Player{ID: id, Name: name}, game.Endpoint{},
			func(frame vc.Frame) { client.frames = append(client.frames, frame) }, game.Services{})
		return client
	}
	join := func(c *countClient, info byte) {
		t.Helper()
		payload := binary.LittleEndian.AppendUint32(nil, publicLobbyID)
		payload = binary.LittleEndian.AppendUint16(payload, 0) // empty password
		payload = binary.LittleEndian.AppendUint16(payload, memberInfoSize)
		payload = append(payload, bytes.Repeat([]byte{info}, memberInfoSize)...)
		if got := c.Replies(context.Background(), vc.Frame{Opcode: 0x60, Payload: payload}); len(got) != 1 || !bytes.Equal(got[0], []byte{0x60, 0, 0, 0, 0}) {
			t.Fatalf("0x60 replies %x", got)
		}
	}
	expectEvent := func(c *countClient, want []byte) {
		t.Helper()
		frames := c.take()
		if len(frames) != 1 || frames[0].Opcode != 0xeb || !bytes.Equal(frames[0].Payload, want) {
			t.Fatalf("frames = %+v, want 0xeb %x", frames, want)
		}
	}

	pc, tablet, third := open(1, "PC"), open(2, "Tablet"), open(3, "Third")
	join(pc, 0xaa)
	if frames := pc.take(); len(frames) != 0 {
		t.Fatalf("first member got %+v", frames)
	}

	join(tablet, 0xbb)
	row := binary.LittleEndian.AppendUint32(nil, memberJoined)
	row = binary.LittleEndian.AppendUint64(row, 2)
	row = appendLobbyString(row, "Tablet")
	row = append(row, make([]byte, 8)...)
	row = binary.LittleEndian.AppendUint16(row, memberInfoSize)
	row = append(row, bytes.Repeat([]byte{0xbb}, memberInfoSize)...)
	expectEvent(pc, row)
	if frames := tablet.take(); len(frames) != 0 {
		t.Fatalf("joiner got its own event %+v", frames)
	}

	left := func(id uint64) []byte {
		return binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint32(nil, memberLeft), id)
	}
	tablet.Replies(context.Background(), vc.Frame{Opcode: 0x61})
	expectEvent(pc, left(2))

	join(third, 0xcc)
	pc.take()
	third.Close() // a disconnect leaves the lobby too
	expectEvent(pc, left(3))
	if frames := tablet.take(); len(frames) != 0 {
		t.Fatalf("player outside the lobby got %+v", frames)
	}
}
