package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Postgres struct {
	pool    *pgxpool.Pool
	titleID int32
}

func OpenPostgres(ctx context.Context, url string, titleID uint16, seeds []vc.Account) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		// A pgx config parse error can include the input connection string.
		return nil, errors.New("invalid PostgreSQL connection settings")
	}
	db := &Postgres{pool: pool, titleID: int32(titleID)}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("initialize PostgreSQL: %w", err)
	}
	if err := db.seedAccounts(ctx, seeds); err != nil {
		pool.Close()
		return nil, fmt.Errorf("seed test accounts: %w", err)
	}
	return db, nil
}

func (db *Postgres) Close() { db.pool.Close() }

func (db *Postgres) FindAccount(ctx context.Context, name string) (vc.Account, error) {
	var account vc.Account
	var id int64
	var verifier []byte
	err := db.pool.QueryRow(ctx, `SELECT player_id, name, verifier FROM accounts
		WHERE title_id = $1 AND lower(name COLLATE "C") = lower($2::text COLLATE "C")`,
		db.titleID, name).Scan(&id, &account.Player.Name, &verifier)
	if errors.Is(err, pgx.ErrNoRows) {
		return vc.Account{}, vc.ErrAccountNotFound
	}
	if err != nil {
		return vc.Account{}, err
	}
	account.Player.ID = uint64(id)
	copy(account.Verifier[:], verifier)
	return account, nil
}

func (db *Postgres) CreateAccount(ctx context.Context, name string, verifier [20]byte) (vc.Account, error) {
	var id int64
	err := db.pool.QueryRow(ctx, `INSERT INTO accounts (title_id, name, verifier)
		VALUES ($1, $2, $3) ON CONFLICT (title_id, lower(name COLLATE "C"))
		DO NOTHING RETURNING player_id`, db.titleID, name, verifier[:]).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return vc.Account{}, vc.ErrAccountExists
	}
	if err != nil {
		return vc.Account{}, err
	}
	return vc.Account{Player: vc.Player{ID: uint64(id), Name: name}, Verifier: verifier}, nil
}

func (db *Postgres) seedAccounts(ctx context.Context, accounts []vc.Account) error {
	if len(accounts) == 0 {
		return nil
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, account := range accounts {
		id, name := int64(account.Player.ID), account.Player.Name
		if _, err := tx.Exec(ctx, `INSERT INTO accounts (title_id, player_id, name, verifier)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, db.titleID, id, name, account.Verifier[:]); err != nil {
			return err
		}
		var existing string
		err := tx.QueryRow(ctx, "SELECT name FROM accounts WHERE title_id = $1 AND player_id = $2", db.titleID, id).Scan(&existing)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !strings.EqualFold(existing, name)) {
			return fmt.Errorf("configured test account %q conflicts with stored account data", name)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (db *Postgres) LoadProfile(ctx context.Context, playerID uint64) ([]byte, error) {
	var profile []byte
	err := db.pool.QueryRow(ctx, `SELECT profile FROM player_profiles
		WHERE title_id = $1 AND player_id = $2`, db.titleID, int64(playerID)).Scan(&profile)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return profile, err
}

func (db *Postgres) SaveProfile(ctx context.Context, playerID uint64, profile []byte) error {
	_, err := db.pool.Exec(ctx, `INSERT INTO player_profiles (title_id, player_id, profile)
		VALUES ($1, $2, $3) ON CONFLICT (title_id, player_id)
		DO UPDATE SET profile = EXCLUDED.profile`, db.titleID, int64(playerID), profile)
	return err
}
