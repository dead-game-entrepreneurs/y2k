package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/statstest"
)

func get(t *testing.T, handler http.Handler, path string) (*http.Response, []byte) {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	response := recorder.Result()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, body
}

func TestStatsDocumentMatchesSchema(t *testing.T) {
	started := time.Date(2026, 12, 10, 15, 31, 2, 500, time.FixedZone("EST", -5*3600))
	busy := game.Definition{Key: "busy", Name: "Busy Title", Platform: "PS2", Activity: func() game.Activity {
		return game.Activity{PlayersOnline: 3, PlayersInLobbies: 5, Lobbies: []game.Lobby{
			{ID: "lobby-1", Players: 2, MaxPlayers: 16, GameType: "Public Lobby"},
			{ID: "game-7", Players: 2, MaxPlayers: 2, Map: "map 7", StartedAt: started,
				Attributes: map[string]any{"quarter_minutes": 5, "ranked": true, "difficulty": "Pro"}},
		}}
	}}
	quiet := game.Definition{Key: "quiet", Name: "Quiet Title", Platform: "PS2", Activity: func() game.Activity { return game.Activity{} }}
	bare := game.Definition{Key: "bare", Name: "Bare Title", Platform: "PS2"}

	response, body := get(t, HTTPHandler(busy, quiet, bare), "/api/v1/stats")
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "application/json" ||
		response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, headers %v", response.StatusCode, response.Header)
	}
	statstest.Validate(t, body)

	var doc statsDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != "revival-stats/v1" || doc.Service != "y2k" || len(doc.Games) != 3 {
		t.Fatalf("document %s", body)
	}
	for i, slug := range []string{"busy", "quiet", "bare"} {
		if doc.Games[i].Slug != slug {
			t.Fatalf("game %d is %q, want registration order", i, doc.Games[i].Slug)
		}
	}
	got := doc.Games[0]
	if got.PlayersOnline != 3 || got.PlayersInLobbies != 3 {
		t.Fatalf("counts %+v; players in lobbies must not exceed players online", got)
	}
	lobby, match := got.Lobbies[0], got.Lobbies[1]
	if lobby.State != "waiting" || lobby.StartedAt != nil || lobby.Map != nil || *lobby.GameType != "Public Lobby" || *lobby.MaxPlayers != 16 {
		t.Fatalf("lobby %+v", lobby)
	}
	if match.State != "playing" || *match.StartedAt != "2026-12-10T20:31:02Z" || match.GameType != nil || *match.Map != "map 7" {
		t.Fatalf("match %+v", match)
	}
}

func TestStatsListsTitlesWithNobodyOnline(t *testing.T) {
	quiet := game.Definition{Key: "quiet", Name: "Quiet Title", Platform: "PS2", Activity: func() game.Activity { return game.Activity{} }}
	_, body := get(t, HTTPHandler(quiet), "/api/v1/stats")
	statstest.Validate(t, body)
	var doc struct {
		Games []map[string]any `json:"games"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Games) != 1 || doc.Games[0]["slug"] != "quiet" || doc.Games[0]["players_online"] != 0.0 ||
		doc.Games[0]["players_in_lobbies"] != 0.0 {
		t.Fatalf("document %s", body)
	}
	if lobbies, ok := doc.Games[0]["lobbies"].([]any); !ok || len(lobbies) != 0 {
		t.Fatalf("lobbies must be an empty array: %s", body)
	}
}

func TestHealthz(t *testing.T) {
	response, body := get(t, HTTPHandler(), "/healthz")
	if response.StatusCode != http.StatusOK || string(body) != "ok\n" || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d body %q", response.StatusCode, body)
	}
	if response, _ := get(t, HTTPHandler(), "/api/v1/missing"); response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path status %d", response.StatusCode)
	}
}

func TestHTTPListenerConfig(t *testing.T) {
	definition := game.Definition{Key: "test", Port: 3659}
	load := func(t *testing.T, args ...string) (Config, error) {
		t.Helper()
		t.Setenv("Y2K_TEST_PASSWORD", "test-password")
		t.Setenv("Y2K_HTTP_BIND", "")
		t.Setenv("Y2K_HTTP_PORT", "")
		return LoadConfig(append([]string{"-game", "test"}, args...), io.Discard, definition)
	}
	cfg, err := load(t)
	if err != nil || cfg.HTTPListen != netip.MustParseAddrPort("127.0.0.1:18110") {
		t.Fatalf("default HTTP listener %v, %v", cfg.HTTPListen, err)
	}
	if cfg, err := load(t, "-http-port", "0"); err != nil || cfg.HTTPListen.IsValid() {
		t.Fatalf("port 0 should turn HTTP off: %v, %v", cfg.HTTPListen, err)
	}
	for _, args := range [][]string{
		{"-http-bind", "::1"},
		{"-http-port", "65536"},
		{"-http-port", "3659"},
	} {
		if _, err := load(t, args...); err == nil {
			t.Fatalf("%v was accepted", args)
		}
	}
}
