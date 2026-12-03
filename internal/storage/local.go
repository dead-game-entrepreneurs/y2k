package storage

import (
	"bytes"
	"context"
	"strings"
	"sync"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

// TestAccounts supports the existing standalone server configuration.
type TestAccounts []vc.Account

func (accounts TestAccounts) FindAccount(_ context.Context, name string) (vc.Account, error) {
	for _, account := range accounts {
		if strings.EqualFold(account.Player.Name, name) {
			return account, nil
		}
	}
	return vc.Account{}, vc.ErrAccountNotFound
}

func (accounts TestAccounts) CreateAccount(ctx context.Context, name string, _ [20]byte) (vc.Account, error) {
	if _, err := accounts.FindAccount(ctx, name); err == nil {
		return vc.Account{}, vc.ErrAccountExists
	}
	return vc.Account{}, vc.ErrRegistrationDisabled
}

// MemoryProfiles keeps test profiles for the lifetime of a standalone server.
type MemoryProfiles struct {
	mu       sync.Mutex
	profiles map[uint64][]byte
}

func (store *MemoryProfiles) LoadProfile(_ context.Context, playerID uint64) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return bytes.Clone(store.profiles[playerID]), nil
}

func (store *MemoryProfiles) SaveProfile(_ context.Context, playerID uint64, profile []byte) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.profiles == nil {
		store.profiles = make(map[uint64][]byte)
	}
	store.profiles[playerID] = bytes.Clone(profile)
	return nil
}
