// Package game defines the contract for title-specific adapters.
package game

import (
	"context"
	"log/slog"
	"net/netip"
	"time"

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

// Endpoint holds a player's addresses. Public is the TCP peer address. LAN
// is the interface address the client reported at login; it is useful only
// between players behind the same NAT.
type Endpoint struct {
	Public netip.Addr
	LAN    netip.Addr
	// RTT, when set, returns the current round-trip estimate of the control
	// connection.
	RTT func() time.Duration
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
	OpenSession  func(vc.Player, Endpoint, func(vc.Frame), Services) Session
	// OpenRelay, when set, binds the title's forced gameplay relay on bind and
	// hands clients public as every peer address. The returned function serves
	// until its context ends. It is called before sessions start.
	OpenRelay func(bind, public netip.Addr, log *slog.Logger) (func(context.Context) error, error)
}
