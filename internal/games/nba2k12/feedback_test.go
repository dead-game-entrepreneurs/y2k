package nba2k12

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

type feedbackRecorder struct {
	reports []game.OpponentFeedback
}

func (r *feedbackRecorder) SaveOpponentFeedback(_ context.Context, feedback game.OpponentFeedback) error {
	r.reports = append(r.reports, feedback)
	return nil
}

func TestOpponentFeedback(t *testing.T) {
	store := &feedbackRecorder{}
	s := &lobbySession{player: vc.Player{ID: 12}, services: game.Services{Feedback: store}}
	send := func(payload []byte) [][]byte {
		return s.Replies(context.Background(), vc.Frame{Opcode: 0x0e, Payload: payload})
	}
	for _, payload := range [][]byte{
		make([]byte, 9),
		append(binary.LittleEndian.AppendUint64(nil, 12), 1, 2),
		append(binary.LittleEndian.AppendUint64(nil, 34), 3, 2),
		append(binary.LittleEndian.AppendUint64(nil, 34), 1, 4),
	} {
		if send(payload) != nil || len(store.reports) != 0 {
			t.Fatalf("accepted invalid feedback %x", payload)
		}
	}
	payload := append(binary.LittleEndian.AppendUint64(nil, 34), 1, 3)
	if reply := send(payload); reply == nil || len(reply) != 0 {
		t.Fatalf("feedback should be handled without a reply, got %v", reply)
	}
	want := game.OpponentFeedback{ReporterID: 12, OpponentID: 34, Sentiment: 1, Detail: 3}
	if len(store.reports) != 1 || store.reports[0] != want {
		t.Fatalf("saved feedback %+v, want %+v", store.reports, want)
	}
}
