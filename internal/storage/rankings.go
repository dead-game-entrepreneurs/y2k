package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (db *Postgres) RecordReport(ctx context.Context, match game.RankedMatch, report game.MatchReport, resultFor func([]game.MatchReport) *game.RankedResult) error {
	if report.PlayerID != match.Players[0] && report.PlayerID != match.Players[1] {
		return errors.New("reporter is outside ranked match")
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	id := pgtype.UUID{Bytes: match.ID, Valid: true}
	if _, err := tx.Exec(ctx, `INSERT INTO ranked_matches (title_id, match_id, wire_id, player_low, player_high)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
		db.titleID, id, int64(match.WireID), int64(match.Players[0]), int64(match.Players[1])); err != nil {
		return err
	}

	var finished *time.Time
	var wireID, low, high int64
	if err := tx.QueryRow(ctx, `SELECT wire_id, player_low, player_high, finished_at FROM ranked_matches
		WHERE title_id = $1 AND match_id = $2 FOR UPDATE`, db.titleID, id).Scan(&wireID, &low, &high, &finished); err != nil {
		return err
	}
	if uint64(wireID) != match.WireID || uint64(low) != match.Players[0] || uint64(high) != match.Players[1] {
		return errors.New("ranked match identity changed")
	}
	insert, err := tx.Exec(ctx, `INSERT INTO ranked_reports (title_id, match_id, reporter_id, part, body)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`, db.titleID, id, int64(report.PlayerID), report.Kind, report.Body)
	if err != nil {
		return err
	}
	if insert.RowsAffected() == 0 {
		var first []byte
		err := tx.QueryRow(ctx, `SELECT body FROM ranked_reports
			WHERE title_id = $1 AND match_id = $2 AND reporter_id = $3 AND part = $4`,
			db.titleID, id, int64(report.PlayerID), report.Kind).Scan(&first)
		if err != nil {
			return err
		}
		if !bytes.Equal(first, report.Body) {
			return errors.New("ranked report differs from first submission")
		}
		return nil
	}

	rows, err := tx.Query(ctx, `SELECT reporter_id, part, body FROM ranked_reports
		WHERE title_id = $1 AND match_id = $2 ORDER BY reporter_id, part`, db.titleID, id)
	if err != nil {
		return err
	}
	reports, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (game.MatchReport, error) {
		var report game.MatchReport
		var playerID int64
		err := row.Scan(&playerID, &report.Kind, &report.Body)
		report.PlayerID = uint64(playerID)
		return report, err
	})
	if err != nil {
		return err
	}
	result := resultFor(reports)
	if result == nil {
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		if report.Kind == game.CompletionReport && bothCompleted(reports) {
			slog.InfoContext(ctx, "ranked reports left standings unchanged", "wire_match", match.WireID)
		}
		return nil
	}
	newResult := finished == nil
	if newResult {
		if err := tx.QueryRow(ctx, `UPDATE ranked_matches SET winner_id = $3, scope = $4, finished_at = clock_timestamp()
			WHERE title_id = $1 AND match_id = $2 RETURNING finished_at`,
			db.titleID, id, int64(result.Winner), int32(result.Scope)).Scan(&finished); err != nil {
			return err
		}
		if err := db.applyRecords(ctx, tx, result.Deltas, nil); err != nil {
			return err
		}
	}
	if err := db.applyRecords(ctx, tx, result.Snapshots, finished); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if newResult {
		slog.InfoContext(ctx, "ranked result finalized", "wire_match", match.WireID, "scope", result.Scope, "winner", result.Winner)
	}
	return nil
}

func bothCompleted(reports []game.MatchReport) bool {
	count := 0
	for _, report := range reports {
		if report.Kind == game.CompletionReport {
			count++
		}
	}
	return count == 2
}

func (db *Postgres) applyRecords(ctx context.Context, tx pgx.Tx, rows []vc.RecordRow, snapshot *time.Time) error {
	batch := &pgx.Batch{}
	for _, row := range rows {
		for _, field := range row.Fields {
			key := []any{db.titleID, int64(row.PlayerID), int32(row.Scope), int32(field.ID), int32(field.Type)}
			if snapshot != nil {
				batch.Queue(`INSERT INTO player_record_fields (title_id, player_id, scope, field_id, field_type, value, snapshot_at)
					VALUES ($1, $2, $3, $4, $5, $6, $7)
					ON CONFLICT (title_id, player_id, scope, field_id, field_type) DO UPDATE
					SET value = excluded.value, snapshot_at = excluded.snapshot_at
					WHERE player_record_fields.snapshot_at IS NULL OR player_record_fields.snapshot_at <= excluded.snapshot_at`,
					append(key, int64(field.Value), *snapshot)...)
			} else {
				batch.Queue(`INSERT INTO player_record_fields (title_id, player_id, scope, field_id, field_type, value)
					VALUES ($1, $2, $3, $4, $5, $6)
					ON CONFLICT (title_id, player_id, scope, field_id, field_type) DO UPDATE
					SET value = greatest(-2147483648, least(2147483647, player_record_fields.value + excluded.value))`,
					append(key, int64(int32(field.Value)))...)
			}
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, batch).Close()
}

type recordKey struct {
	player int64
	scope  int32
	field  int32
	typ    int32
}

func (db *Postgres) ReadRecords(ctx context.Context, records []vc.RecordRow) error {
	players := make([]int64, 0, len(records))
	for _, row := range records {
		if row.PlayerID != 0 && row.PlayerID <= math.MaxInt64 {
			players = append(players, int64(row.PlayerID))
		}
	}
	if len(players) == 0 {
		return nil
	}
	rows, err := db.pool.Query(ctx, `SELECT player_id, scope, field_id, field_type, value FROM player_record_fields
		WHERE title_id = $1 AND player_id = ANY($2::bigint[])`, db.titleID, players)
	if err != nil {
		return err
	}
	defer rows.Close()
	values := make(map[recordKey]uint64)
	for rows.Next() {
		var key recordKey
		var value int64
		if err := rows.Scan(&key.player, &key.scope, &key.field, &key.typ, &value); err != nil {
			return err
		}
		values[key] = uint64(value)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, row := range records {
		for i := range row.Fields {
			field := &row.Fields[i]
			field.Value = values[recordKey{int64(row.PlayerID), int32(row.Scope), int32(field.ID), int32(field.Type)}]
			if field.Type == 1 {
				field.Value = uint64(uint32(field.Value))
			}
		}
	}
	return nil
}

func (db *Postgres) Standings(ctx context.Context, ids []uint64) (map[uint64]game.Standing, error) {
	players := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id != 0 && id <= math.MaxInt64 {
			players = append(players, int64(id))
		}
	}
	rows, err := db.pool.Query(ctx, `SELECT p.id,
			count(*) FILTER (WHERE m.winner_id = p.id),
			count(*) FILTER (WHERE m.winner_id <> p.id)
		FROM (SELECT DISTINCT unnest($2::bigint[]) AS id) AS p
		JOIN ranked_matches m ON m.title_id = $1 AND p.id IN (m.player_low, m.player_high)
		WHERE m.winner_id IS NOT NULL GROUP BY p.id`, db.titleID, players)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[uint64]game.Standing)
	for rows.Next() {
		var id, wins, losses int64
		if err := rows.Scan(&id, &wins, &losses); err != nil {
			return nil, err
		}
		result[uint64(id)] = game.Standing{Player: vc.Player{ID: uint64(id)}, Wins: count32(wins), Losses: count32(losses)}
	}
	return result, rows.Err()
}

func count32(n int64) uint32 {
	return uint32(min(n, math.MaxUint32))
}

func (db *Postgres) History(ctx context.Context, id uint64, limit int) ([]game.RankedHistory, error) {
	if id == 0 || id > math.MaxInt64 || limit == 0 {
		return nil, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT a.name, m.finished_at FROM ranked_matches m
		JOIN accounts a ON a.title_id = m.title_id
			AND a.player_id = CASE WHEN m.player_low = $2 THEN m.player_high ELSE m.player_low END
		WHERE m.title_id = $1 AND $2 IN (m.player_low, m.player_high) AND m.winner_id IS NOT NULL
		ORDER BY m.finished_at DESC, m.match_id DESC LIMIT $3`, db.titleID, int64(id), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (game.RankedHistory, error) {
		var match game.RankedHistory
		err := row.Scan(&match.Opponent, &match.PlayedAt)
		return match, err
	})
}

func (db *Postgres) Leaderboard(ctx context.Context, scope uint32, anchor uint64, offset, limit int) (uint32, []game.Standing, error) {
	if anchor > math.MaxInt64 {
		return 0, nil, nil
	}
	rows, err := db.pool.Query(ctx, `WITH totals AS (
		SELECT p.id, count(*) FILTER (WHERE m.winner_id = p.id) AS wins,
			count(*) FILTER (WHERE m.winner_id <> p.id) AS losses
		FROM ranked_matches m CROSS JOIN LATERAL (VALUES (m.player_low), (m.player_high)) AS p(id)
		WHERE m.title_id = $1 AND m.winner_id IS NOT NULL AND ($2 = 1 OR m.scope = $2)
		GROUP BY p.id
	), ranked AS (
		SELECT id, wins, losses, row_number() OVER (ORDER BY wins DESC, losses ASC, id) AS rank
		FROM totals
	), page AS (
		SELECT ranked.*, a.name FROM ranked JOIN accounts a ON a.title_id = $1 AND a.player_id = ranked.id
		WHERE rank > $4 + coalesce((SELECT rank - 1 FROM ranked WHERE id = $3), 0)
		ORDER BY rank LIMIT $5
	)
	SELECT (SELECT count(*) FROM ranked), page.id, page.name, page.wins, page.losses
	FROM (VALUES (1)) AS once(n) LEFT JOIN page ON true ORDER BY page.rank`,
		db.titleID, int32(scope), int64(anchor), int64(offset), limit)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var total int64
	var standings []game.Standing
	for rows.Next() {
		var id, wins, losses *int64
		var name *string
		if err := rows.Scan(&total, &id, &name, &wins, &losses); err != nil {
			return 0, nil, fmt.Errorf("leaderboard row: %w", err)
		}
		if id != nil {
			standings = append(standings, game.Standing{
				Player: vc.Player{ID: uint64(*id), Name: *name}, Wins: count32(*wins), Losses: count32(*losses),
			})
		}
	}
	return count32(total), standings, rows.Err()
}
