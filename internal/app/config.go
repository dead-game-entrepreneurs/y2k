package app

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

type Config struct {
	Listen      netip.AddrPort
	Game        game.Definition
	Material    game.Material
	DatabaseURL string
	Accounts    []vc.Account
	// RelayIP is the public IPv4 of the forced gameplay relay, or invalid
	// when the relay is off.
	RelayIP netip.Addr
	// RelayMaskSync hides the title's peer sync check, and RelayCaptureDir
	// receives per-match relay captures.
	RelayMaskSync   bool
	RelayCaptureDir string
	// RelayAdaptive introduces players directly and relays a pair only after
	// a direct attempt fails.
	RelayAdaptive bool
	// HTTPListen serves /healthz and /api/v1/stats, or is invalid when the
	// HTTP listener is off.
	HTTPListen netip.AddrPort
}

// DefaultHTTPPort is the loopback HTTP listener's port (docs/ports.md).
const DefaultHTTPPort = 18110

func LoadConfig(args []string, usage io.Writer, games ...game.Definition) (Config, error) {
	flags := flag.NewFlagSet("y2k", flag.ContinueOnError)
	flags.SetOutput(usage)
	key := flags.String("game", env("Y2K_GAME", "nba2k12"), "game adapter to run")
	bind := flags.String("bind", env("Y2K_BIND", "127.0.0.1"), "IPv4 listen address")
	portText := flags.String("port", env("Y2K_PORT", ""), "TCP port (defaults to the title's stock port)")
	name := flags.String("account", env("Y2K_TEST_ACCOUNT", "2KTest"), "name of the local test profile")
	peerName := flags.String("peer-account", os.Getenv("Y2K_PEER_ACCOUNT"), "optional second local test profile")
	relayMode := flags.String("relay", env("Y2K_RELAY", "off"), "gameplay relay: off, forced, or adaptive (direct first, relay after a failed attempt)")
	relayText := flags.String("relay-ip", env("Y2K_RELAY_IP", ""), "public IPv4 clients reach the relay on (defaults to the bind address)")
	relaySync := flags.String("relay-sync", env("Y2K_RELAY_SYNC", "check"), "relay sync markers: check (stock) or mask (hide desync checks)")
	relayCapture := flags.String("relay-capture-dir", env("Y2K_RELAY_CAPTURE_DIR", ""), "directory for per-match relay captures")
	httpBind := flags.String("http-bind", env("Y2K_HTTP_BIND", "127.0.0.1"), "IPv4 address for /healthz and /api/v1/stats; keep it on loopback")
	httpPortText := flags.String("http-port", env("Y2K_HTTP_PORT", strconv.Itoa(DefaultHTTPPort)), "HTTP port, or 0 to turn the HTTP listener off")
	databaseURL := os.Getenv("Y2K_DATABASE_URL")
	if err := flags.Parse(args); err != nil {
		return Config{}, err
	}
	if flags.NArg() != 0 {
		return Config{}, errors.New("unexpected positional arguments")
	}
	var selected game.Definition
	for _, definition := range games {
		if definition.Key == *key {
			selected = definition
			break
		}
	}
	if selected.Key == "" {
		return Config{}, fmt.Errorf("unknown game %q", *key)
	}
	addr, err := netip.ParseAddr(*bind)
	if err != nil || !addr.Is4() {
		return Config{}, fmt.Errorf("bind address %q must be IPv4", *bind)
	}
	var relayIP netip.Addr
	switch *relayMode {
	case "off", "":
	case "forced", "adaptive":
		if selected.OpenRelay == nil {
			return Config{}, fmt.Errorf("game %q has no relay", selected.Key)
		}
		relayIP = addr
		if *relayText != "" {
			if relayIP, err = netip.ParseAddr(*relayText); err != nil {
				return Config{}, fmt.Errorf("relay address %q: %w", *relayText, err)
			}
		}
		if !relayIP.Is4() || relayIP.IsUnspecified() || relayIP.IsLoopback() {
			return Config{}, errors.New("set Y2K_RELAY_IP to the relay's reachable IPv4 address")
		}
	default:
		return Config{}, fmt.Errorf("relay mode %q must be off, forced or adaptive", *relayMode)
	}
	if *relaySync != "check" && *relaySync != "mask" {
		return Config{}, fmt.Errorf("relay sync %q must be check or mask", *relaySync)
	}
	port := selected.Port
	if *portText != "" {
		value, err := strconv.ParseUint(*portText, 10, 16)
		if err != nil || value == 0 {
			return Config{}, errors.New("port must be between 1 and 65535")
		}
		port = uint16(value)
	}
	var httpListen netip.AddrPort
	httpPort, err := strconv.ParseUint(*httpPortText, 10, 16)
	if err != nil {
		return Config{}, errors.New("HTTP port must be between 0 and 65535")
	}
	if httpPort != 0 {
		httpAddr, err := netip.ParseAddr(*httpBind)
		if err != nil || !httpAddr.Is4() {
			return Config{}, fmt.Errorf("HTTP bind address %q must be IPv4", *httpBind)
		}
		if uint16(httpPort) == port {
			return Config{}, errors.New("HTTP port must differ from the game port")
		}
		httpListen = netip.AddrPortFrom(httpAddr, uint16(httpPort))
	}
	password := os.Getenv("Y2K_TEST_PASSWORD")
	if password == "" && databaseURL == "" {
		return Config{}, errors.New("set Y2K_TEST_PASSWORD to a local test password")
	}
	material := selected.Material
	var accounts []vc.Account
	if password != "" {
		account, err := vc.NewTestAccount(1, *name, password, material.PasswordSalt)
		if err != nil {
			return Config{}, err
		}
		accounts = append(accounts, account)
	}
	if *peerName != "" {
		if password != "" && strings.EqualFold(*name, *peerName) {
			return Config{}, errors.New("test profile names must be distinct")
		}
		peerPassword := os.Getenv("Y2K_PEER_PASSWORD")
		if peerPassword == "" {
			return Config{}, errors.New("set Y2K_PEER_PASSWORD for the second local test profile")
		}
		peer, err := vc.NewTestAccount(2, *peerName, peerPassword, material.PasswordSalt)
		if err != nil {
			return Config{}, err
		}
		accounts = append(accounts, peer)
	}
	return Config{
		Listen: netip.AddrPortFrom(addr, port), Game: selected, Material: material,
		DatabaseURL: databaseURL, Accounts: accounts, RelayIP: relayIP,
		RelayMaskSync: *relaySync == "mask", RelayCaptureDir: *relayCapture,
		RelayAdaptive: *relayMode == "adaptive", HTTPListen: httpListen,
	}, nil
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
