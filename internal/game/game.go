// Package game defines the contract for title-specific adapters.
package game

import (
	"context"
	"log/slog"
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

// PresenceSession is implemented by sessions that track the client's generic
// presence flags, which arrive in 0x08 without a reply.
type PresenceSession interface {
	Presence(flags uint32)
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
}

// RelayConfig configures a title's forced gameplay relay.
type RelayConfig struct {
	Bind, Public netip.Addr
	// MaskSync hides the title's peer sync check from both clients.
	MaskSync bool
	// CaptureDir, when set, receives per-match capture files.
	CaptureDir string
	// Adaptive introduces players directly first and relays a pair only after
	// a direct attempt fails. Otherwise every pair is relayed.
	Adaptive bool
	Log      *slog.Logger
}

// Definition is selected before opening the listener. The greeting precedes
// the first frame, so a listener starts with the selected title's greeting key.
type Definition struct {
	Key      string
	Hostname string
	TitleID  uint16
	Version  uint32
	Port     uint16
	// Material is the login key material built into the retail client.
	Material    Material
	OpenSession func(vc.Player, Endpoint, func(vc.Frame), Services) Session
	// OpenRelay, when set, binds the title's forced gameplay relay and hands
	// clients its public address as every peer address. The returned function
	// serves until its context ends. It is called before sessions start.
	OpenRelay func(RelayConfig) (func(context.Context) error, error)
}
