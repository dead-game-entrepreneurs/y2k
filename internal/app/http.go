package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
)

// The public stats document (docs/stats-api.md, revival-stats/v1).
const (
	statsSchema  = "revival-stats/v1"
	statsService = "y2k"
)

type statsDocument struct {
	Schema      string       `json:"schema"`
	Service     string       `json:"service"`
	GeneratedAt string       `json:"generated_at"`
	Games       []statsTitle `json:"games"`
}

type statsTitle struct {
	Slug             string       `json:"slug"`
	Name             string       `json:"name"`
	Platform         string       `json:"platform"`
	PlayersOnline    int          `json:"players_online"`
	PlayersInLobbies int          `json:"players_in_lobbies"`
	Lobbies          []statsLobby `json:"lobbies"`
}

type statsLobby struct {
	ID         string         `json:"id"`
	State      string         `json:"state"`
	Players    int            `json:"players"`
	MaxPlayers *int           `json:"max_players"`
	GameType   *string        `json:"game_type"`
	Map        *string        `json:"map"`
	Attributes map[string]any `json:"attributes"`
	StartedAt  *string        `json:"started_at"`
}

// HTTPHandler serves /healthz and /api/v1/stats for the enabled titles, in
// registration order. It never logs requests or touches storage.
func HTTPHandler(titles ...game.Definition) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/v1/stats", func(w http.ResponseWriter, _ *http.Request) {
		body, err := json.Marshal(stats(titles, time.Now()))
		if err != nil {
			http.Error(w, "stats unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(append(body, '\n'))
	})
	return mux
}

func stats(titles []game.Definition, now time.Time) statsDocument {
	doc := statsDocument{Schema: statsSchema, Service: statsService, GeneratedAt: rfc3339(now), Games: []statsTitle{}}
	for _, title := range titles {
		entry := statsTitle{Slug: title.Key, Name: title.Name, Platform: title.Platform, Lobbies: []statsLobby{}}
		if title.Activity != nil {
			activity := title.Activity()
			entry.PlayersOnline = max(activity.PlayersOnline, 0)
			entry.PlayersInLobbies = min(max(activity.PlayersInLobbies, 0), entry.PlayersOnline)
			for _, lobby := range activity.Lobbies {
				entry.Lobbies = append(entry.Lobbies, statsLobbyOf(lobby))
			}
		}
		doc.Games = append(doc.Games, entry)
	}
	return doc
}

func statsLobbyOf(lobby game.Lobby) statsLobby {
	out := statsLobby{ID: lobby.ID, State: "waiting", Players: max(lobby.Players, 0), Attributes: map[string]any{}}
	if lobby.MaxPlayers > 0 {
		out.MaxPlayers = &lobby.MaxPlayers
	}
	if lobby.GameType != "" {
		out.GameType = &lobby.GameType
	}
	if lobby.Map != "" {
		out.Map = &lobby.Map
	}
	maps.Copy(out.Attributes, lobby.Attributes)
	if !lobby.StartedAt.IsZero() {
		started := rfc3339(lobby.StartedAt)
		out.State, out.StartedAt = "playing", &started
	}
	return out
}

func rfc3339(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

// serveHTTP runs the loopback HTTP listener until ctx ends.
func serveHTTP(ctx context.Context, listener net.Listener, handler http.Handler, log *slog.Logger) {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	stop := context.AfterFunc(ctx, func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	})
	defer stop()
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("HTTP listener stopped", "err", err)
	}
}
