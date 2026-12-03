// Package game defines the contract for title-specific adapters.
package game

import (
	"context"
	"net/netip"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

type Material struct {
	GreetingKey  [32]byte
	PasswordSalt [8]byte
}

type Session interface {
	Replies(context.Context, vc.Frame) [][]byte
	Close()
}

// ProfileStore holds optional title-specific player data. A missing profile
// returns nil, nil so the title can generate its own default.
type ProfileStore interface {
	LoadProfile(context.Context, uint64) ([]byte, error)
	SaveProfile(context.Context, uint64, []byte) error
}

// Definition is selected before opening the listener. The greeting precedes
// the first frame, so a listener starts with the selected title's greeting key.
type Definition struct {
	Key          string
	Hostname     string
	TitleID      uint16
	Version      uint32
	Port         uint16
	DefaultELF   string
	LoadMaterial func(string) (Material, error)
	OpenSession  func(vc.Player, netip.Addr, func(vc.Frame), Services) Session
}
