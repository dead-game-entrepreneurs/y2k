package storage

import (
	"context"
	"errors"
	"math"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
	"github.com/jackc/pgx/v5"
)

const (
	contactLimit = 100
	blockFilter  = 1
	muteFilter   = 2
)

func (db *Postgres) ResolvePlayer(ctx context.Context, name string) (vc.Player, error) {
	account, err := db.FindAccount(ctx, name)
	return account.Player, err
}

func (db *Postgres) Friends(ctx context.Context, player uint64) ([]game.Friend, error) {
	rows, err := db.pool.Query(ctx, `SELECT a.player_id, a.name, f.proposer, f.accepted
		FROM friendships f JOIN accounts a ON a.title_id = f.title_id
		AND a.player_id = CASE WHEN f.player_low = $2 THEN f.player_high ELSE f.player_low END
		WHERE f.title_id = $1 AND $2 IN (f.player_low, f.player_high)
		ORDER BY a.player_id LIMIT $3`, db.titleID, int64(player), contactLimit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (game.Friend, error) {
		var friend game.Friend
		var id, proposer int64
		err := row.Scan(&id, &friend.Player.Name, &proposer, &friend.Accepted)
		friend.Player.ID, friend.Proposer = uint64(id), uint64(proposer)
		return friend, err
	})
}

// Lock the title while checking roster limits and committing paired changes.
func (db *Postgres) socialTx(ctx context.Context) (pgx.Tx, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1092792571, $1)", db.titleID); err != nil {
		tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func validPair(player, target uint64) bool {
	return player != 0 && target != 0 && player != target && player <= math.MaxInt64 && target <= math.MaxInt64
}

func (db *Postgres) ChangeFriend(ctx context.Context, player, target uint64, action game.FriendAction) (vc.Player, bool, error) {
	if !validPair(player, target) {
		return vc.Player{}, false, game.ErrSocialRejected
	}
	tx, err := db.socialTx(ctx)
	if err != nil {
		return vc.Player{}, false, err
	}
	defer tx.Rollback(ctx)

	peer := vc.Player{ID: target}
	if err := tx.QueryRow(ctx, "SELECT name FROM accounts WHERE title_id = $1 AND player_id = $2",
		db.titleID, int64(target)).Scan(&peer.Name); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = game.ErrSocialRejected
		}
		return vc.Player{}, false, err
	}

	low, high := int64(min(player, target)), int64(max(player, target))
	var proposer int64
	var accepted bool
	err = tx.QueryRow(ctx, `SELECT proposer, accepted FROM friendships
		WHERE title_id = $1 AND player_low = $2 AND player_high = $3`, db.titleID, low, high).Scan(&proposer, &accepted)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return vc.Player{}, false, err
	}

	changed := false
	switch action {
	case game.ProposeFriend:
		if proposer != 0 {
			return peer, false, nil
		}
		ok, contactErr := db.canContact(ctx, tx, int64(player), int64(target), false)
		if contactErr != nil {
			return peer, false, contactErr
		}
		if !ok {
			return peer, false, game.ErrSocialRejected
		}
		var full bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM unnest(ARRAY[$2::bigint, $3::bigint]) AS p(id)
			WHERE (SELECT count(*) FROM friendships WHERE title_id = $1
				AND p.id IN (player_low, player_high)) >= $4
		)`, db.titleID, low, high, contactLimit).Scan(&full)
		if err != nil {
			return peer, false, err
		}
		if full {
			return peer, false, game.ErrSocialRejected
		}
		_, err = tx.Exec(ctx, `INSERT INTO friendships (title_id, player_low, player_high, proposer)
			VALUES ($1, $2, $3, $4)`, db.titleID, low, high, int64(player))
		changed = true
	case game.AcceptFriend:
		if proposer == 0 || proposer == int64(player) {
			return peer, false, game.ErrSocialRejected
		}
		if accepted {
			return peer, false, nil
		}
		_, err = tx.Exec(ctx, `UPDATE friendships SET accepted = true
			WHERE title_id = $1 AND player_low = $2 AND player_high = $3`, db.titleID, low, high)
		changed = true
	case game.DeclineFriend, game.RemoveFriend, game.BlockFriend:
		if action == game.DeclineFriend && (accepted || proposer != int64(target)) {
			return peer, false, nil
		}
		if action == game.BlockFriend {
			if _, err := tx.Exec(ctx, `INSERT INTO player_social_filters (title_id, owner_id, target_id, filter)
				VALUES ($1, $2, $3, 1) ON CONFLICT DO NOTHING`, db.titleID, int64(player), int64(target)); err != nil {
				return peer, false, err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM friendships WHERE title_id = $1
			AND player_low = $2 AND player_high = $3`, db.titleID, low, high)
		changed = proposer != 0
	default:
		return peer, false, game.ErrSocialRejected
	}
	if err != nil {
		return peer, false, err
	}
	return peer, changed, tx.Commit(ctx)
}

type contactQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (db *Postgres) CanContact(ctx context.Context, player, target uint64, friendsOnly bool) (bool, error) {
	if !validPair(player, target) {
		return false, nil
	}
	return db.canContact(ctx, db.pool, int64(player), int64(target), friendsOnly)
}

func (db *Postgres) canContact(ctx context.Context, dbq contactQueryer, player, target int64, friendsOnly bool) (bool, error) {
	var allowed bool
	err := dbq.QueryRow(ctx, `SELECT NOT EXISTS (
		SELECT 1 FROM player_social_filters WHERE title_id = $1 AND filter = $4
		AND ((owner_id = $2 AND target_id = $3) OR (owner_id = $3 AND target_id = $2))
	) AND (NOT $5::boolean OR EXISTS (
		SELECT 1 FROM friendships WHERE title_id = $1 AND accepted
		AND player_low = least($2, $3) AND player_high = greatest($2, $3)
	))`, db.titleID, player, target, blockFilter, friendsOnly).Scan(&allowed)
	return allowed, err
}

func (db *Postgres) Mutes(ctx context.Context, owner uint64) ([]uint64, error) {
	rows, err := db.pool.Query(ctx, `SELECT target_id FROM player_social_filters
		WHERE title_id = $1 AND owner_id = $2 AND filter = $3 ORDER BY target_id LIMIT $4`,
		db.titleID, int64(owner), muteFilter, contactLimit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (uint64, error) {
		var id int64
		err := row.Scan(&id)
		return uint64(id), err
	})
}

func (db *Postgres) SetMute(ctx context.Context, owner, target uint64, muted bool) error {
	if !validPair(owner, target) {
		return game.ErrSocialRejected
	}
	tx, err := db.socialTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if muted {
		_, err = tx.Exec(ctx, `INSERT INTO player_social_filters (title_id, owner_id, target_id, filter)
			SELECT $1, $2, player_id, $4 FROM accounts WHERE title_id = $1 AND player_id = $3
			AND (SELECT count(*) FROM player_social_filters WHERE title_id = $1
				AND owner_id = $2 AND filter = $4) < $5
			ON CONFLICT DO NOTHING`, db.titleID, int64(owner), int64(target), muteFilter, contactLimit)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM player_social_filters WHERE title_id = $1
			AND owner_id = $2 AND target_id = $3 AND filter = $4`, db.titleID, int64(owner), int64(target), muteFilter)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
