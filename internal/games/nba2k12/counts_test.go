package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

type countClient struct {
	game.Session
	frames []vc.Frame
}

func (c *countClient) take() []vc.Frame {
	frames := c.frames
	c.frames = nil
	return frames
}

// countQuery is the 22-byte 0x0c the retail client sends on the online menu.
func countQuery() []byte {
	body := binary.LittleEndian.AppendUint16(nil, 2)
	for _, counter := range []byte{countOnline, countPlaying} {
		body = append(body, 1, counter)
		body = binary.LittleEndian.AppendUint32(body, titleID)
		body = binary.LittleEndian.AppendUint32(body, 0)
	}
	return body
}

func countReplyFor(online, playing uint32) []byte {
	body := binary.LittleEndian.AppendUint16(nil, 2)
	for _, row := range [][2]uint32{{countOnline, online}, {countPlaying, playing}} {
		body = append(body, 1, byte(row[0]))
		body = binary.LittleEndian.AppendUint32(body, titleID)
		body = binary.LittleEndian.AppendUint32(body, row[1])
	}
	return body
}

func TestPlayerCounts(t *testing.T) {
	definition := Definition()
	open := func(id uint64) *countClient {
		client := &countClient{}
		client.Session = definition.OpenSession(vc.Player{ID: id, Name: "Player"}, game.Endpoint{},
			func(frame vc.Frame) { client.frames = append(client.frames, frame) }, game.Services{})
		return client
	}
	presence := func(c *countClient, flags uint32) { c.Session.(game.PresenceSession).Presence(flags) }
	expectPush := func(c *countClient, online, playing uint32) {
		t.Helper()
		frames := c.take()
		if len(frames) != 1 || frames[0].Opcode != 0x8c || !bytes.Equal(frames[0].Payload, countReplyFor(online, playing)) {
			t.Fatalf("push = %+v, want 0x8c online %d playing %d", frames, online, playing)
		}
	}
	expectNone := func(c *countClient) {
		t.Helper()
		if frames := c.take(); len(frames) != 0 {
			t.Fatalf("unexpected push %+v", frames)
		}
	}

	a, b := open(1), open(2)
	got := a.Replies(context.Background(), vc.Frame{Opcode: 0x0c, Payload: countQuery()})
	if len(got) != 1 || !bytes.Equal(got[0], countReplyFor(2, 0)) {
		t.Fatalf("0x8c = %x, want %x", got, countReplyFor(2, 0))
	}

	presence(b, 1) // online flag only
	expectNone(a)
	presence(b, 1|presenceInMatch)
	expectPush(a, 2, 1)
	expectNone(b) // b never asked for counts
	presence(b, 1|presenceInMatch)
	expectNone(a)

	// A reconnect replaces the old session without changing the online count.
	b2 := open(2)
	expectPush(a, 2, 0)
	b.Close()
	expectNone(a)
	b2.Close()
	expectPush(a, 1, 0)

	for _, bad := range [][]byte{nil, {2, 0}, countQuery()[:21], append(countQuery(), 0)} {
		if got := a.Replies(context.Background(), vc.Frame{Opcode: 0x0c, Payload: bad}); got != nil {
			t.Fatalf("0x0c %x replies %x, want nil", bad, got)
		}
	}
}
