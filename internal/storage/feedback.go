package storage

import (
	"context"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
)

func (db *Postgres) SaveOpponentFeedback(ctx context.Context, feedback game.OpponentFeedback) error {
	_, err := db.pool.Exec(ctx, `INSERT INTO opponent_feedback
		(title_id, reporter_id, opponent_id, sentiment, detail)
		SELECT $1, $2, player_id, $4, $5 FROM accounts
		WHERE title_id = $1 AND player_id = $3
		ON CONFLICT (title_id, reporter_id, opponent_id) DO UPDATE
		SET sentiment = EXCLUDED.sentiment, detail = EXCLUDED.detail, submitted_at = now()`,
		db.titleID, int64(feedback.ReporterID), int64(feedback.OpponentID), int16(feedback.Sentiment), int16(feedback.Detail))
	return err
}
