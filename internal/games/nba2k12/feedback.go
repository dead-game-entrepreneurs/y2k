package nba2k12

import (
	"context"
	"encoding/binary"
	"log/slog"
	"math"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
)

// The postgame menu (0x001910b8) sends an opponent ID, the sentiment
// (positive, neutral, negative), and one of four descriptions for that choice.
// 0x001f1068 sends the request without installing a reply callback.
func (s *lobbySession) saveOpponentFeedback(ctx context.Context, payload []byte) [][]byte {
	if len(payload) != 10 || payload[8] > 2 || payload[9] > 3 {
		return nil
	}
	opponent := binary.LittleEndian.Uint64(payload)
	if opponent == 0 || opponent > math.MaxInt64 || opponent == s.player.ID {
		return nil
	}
	if store := s.services.Feedback; store != nil {
		feedback := game.OpponentFeedback{
			ReporterID: s.player.ID, OpponentID: opponent, Sentiment: payload[8], Detail: payload[9],
		}
		if err := store.SaveOpponentFeedback(ctx, feedback); err != nil {
			slog.WarnContext(ctx, "save opponent feedback", "err", err)
		}
	}
	return [][]byte{}
}
