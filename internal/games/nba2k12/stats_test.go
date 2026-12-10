package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/app"
	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
	"github.com/dead-game-entrepreneurs/y2k/internal/statstest"
)

type statsDoc struct {
	Games []struct {
		Slug             string `json:"slug"`
		Name             string `json:"name"`
		Platform         string `json:"platform"`
		PlayersOnline    int    `json:"players_online"`
		PlayersInLobbies int    `json:"players_in_lobbies"`
		Lobbies          []struct {
			ID         string         `json:"id"`
			State      string         `json:"state"`
			Players    int            `json:"players"`
			MaxPlayers *int           `json:"max_players"`
			GameType   *string        `json:"game_type"`
			Map        *string        `json:"map"`
			Attributes map[string]any `json:"attributes"`
			StartedAt  *string        `json:"started_at"`
		} `json:"lobbies"`
	} `json:"games"`
}

func fetchStats(t *testing.T, definition game.Definition) ([]byte, statsDoc) {
	t.Helper()
	recorder := httptest.NewRecorder()
	app.HTTPHandler(definition).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/stats", nil))
	body, err := io.ReadAll(recorder.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	statstest.Validate(t, body)
	var doc statsDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Games) != 1 || doc.Games[0].Slug != "nba2k12" || doc.Games[0].Name != "NBA 2K12" || doc.Games[0].Platform != "PS2" {
		t.Fatalf("games %s", body)
	}
	return body, doc
}

func TestStatsListsNBA2K12WithNobodyOnline(t *testing.T) {
	_, doc := fetchStats(t, Definition())
	title := doc.Games[0]
	if title.PlayersOnline != 0 || title.PlayersInLobbies != 0 || len(title.Lobbies) != 1 {
		t.Fatalf("title %+v", title)
	}
	lobby := title.Lobbies[0]
	if lobby.ID != "lobby-1" || lobby.State != "waiting" || lobby.Players != 0 || *lobby.MaxPlayers != 16 ||
		*lobby.GameType != "Public Lobby" || lobby.Map != nil || len(lobby.Attributes) != 0 || lobby.StartedAt != nil {
		t.Fatalf("the always-open Public Lobby is %+v", lobby)
	}
}

type registeringRankings struct{ game.RankingsStore }

// publishPayload is a 0x30 advertisement with the host's games played and
// rating, as the retail client sends them.
func publishPayload(host uint64, private bool, games, rating uint64) []byte {
	var privacy uint32
	if private {
		privacy = 1
	}
	var attributes []byte
	count := 0
	add := func(tag uint32, value []byte) {
		attributes = binary.LittleEndian.AppendUint32(attributes, tag)
		attributes = binary.LittleEndian.AppendUint32(attributes, uint32(len(value)))
		attributes = append(attributes, value...)
		count++
	}
	number := func(tag uint32, value uint64) { add(tag, binary.LittleEndian.AppendUint64(nil, value)) }
	number(1, games)
	number(2, rating)
	number(3, 0x3c0027)
	number(5, host)
	number(7, 40)
	number(8, 900)
	if private {
		add(0x200006, bytes.Repeat([]byte{0x5a}, 0xb0))
	}
	payload := binary.LittleEndian.AppendUint32(nil, privacy)
	payload = append(payload, make([]byte, 8)...)
	payload = binary.LittleEndian.AppendUint32(payload, uint32(count))
	payload = binary.LittleEndian.AppendUint32(payload, uint32(len(attributes)))
	return append(payload, attributes...)
}

func registerPayload(match, player uint64, name string) []byte {
	payload := binary.LittleEndian.AppendUint64(nil, match)
	payload = binary.LittleEndian.AppendUint16(payload, 0xe10)
	payload = binary.LittleEndian.AppendUint16(payload, 1)
	payload = binary.LittleEndian.AppendUint64(payload, player)
	return append(payload, (name + "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")[:16]...)
}

// TestStatsReportsLobbiesAndMatchesWithoutNames drives real sessions through
// the lobby, both kinds of advertisement and a registered match, then checks
// the counts and that no synthetic name, ID, rating or address leaks.
func TestStatsReportsLobbiesAndMatchesWithoutNames(t *testing.T) {
	definition := Definition()
	services := game.Services{Rankings: registeringRankings{}}
	type player struct {
		id   uint64
		name string
		game.Session
	}
	open := func(id uint64, name string, octet byte) *player {
		endpoint := game.Endpoint{Public: netip.AddrFrom4([4]byte{198, 51, 100, octet}), LAN: netip.AddrFrom4([4]byte{10, 77, 0, octet})}
		return &player{id, name, definition.OpenSession(vc.Player{ID: id, Name: name}, endpoint, func(vc.Frame) {}, services)}
	}
	ctx := context.Background()
	send := func(p *player, opcode byte, payload []byte) [][]byte {
		return p.Replies(ctx, vc.Frame{Opcode: opcode, Payload: payload})
	}
	join := func(p *player) {
		t.Helper()
		payload := binary.LittleEndian.AppendUint32(nil, publicLobbyID)
		payload = binary.LittleEndian.AppendUint16(payload, 0)
		payload = binary.LittleEndian.AppendUint16(payload, memberInfoSize)
		payload = append(payload, bytes.Repeat([]byte{0x11}, memberInfoSize)...)
		if got := send(p, 0x60, payload); len(got) != 1 || got[0][1] != 0 {
			t.Fatalf("join %x", got)
		}
	}

	alpha, beta := open(7340001, "HoopsHostAlpha", 11), open(7340002, "BenchWarmerBeta", 12)
	gamma, delta := open(7340003, "CourtGammaQuick", 13), open(7340004, "DunkDeltaPrivate", 14)
	epsilon, zeta := open(7340005, "EpsilonRankedHome", 15), open(7340006, "ZetaRankedAway", 16)
	idle := open(7340007, "IdleOmegaMenu", 17)
	everyone := []*player{alpha, beta, gamma, delta, epsilon, zeta, idle}
	join(alpha)
	join(beta)
	if got := send(gamma, 0x30, publishPayload(gamma.id, false, 8765, 4321)); len(got) != 1 || len(got[0]) != 12 {
		t.Fatalf("quick match advertisement %x", got)
	}
	if got := send(delta, 0x30, publishPayload(delta.id, true, 8764, 4320)); len(got) != 1 || len(got[0]) != 12 {
		t.Fatalf("private match advertisement %x", got)
	}
	const wireMatch = 0x5eed5eed5eed
	home, away := epsilon.Session.(*lobbySession), zeta.Session.(*lobbySession)
	home.lobby.mu.Lock()
	home.introduceRanked(away)
	home.lobby.mu.Unlock()
	before := time.Now().UTC().Truncate(time.Second)
	send(epsilon, 0x53, registerPayload(wireMatch, epsilon.id, epsilon.name))
	send(zeta, 0x53, registerPayload(wireMatch, zeta.id, zeta.name))
	if home.ranked == nil || home.ranked != away.ranked {
		t.Fatal("the ranked match did not register")
	}
	for _, p := range []*player{epsilon, zeta} {
		p.Session.(game.PresenceSession).Presence(presenceInMatch)
	}

	body, doc := fetchStats(t, definition)
	title := doc.Games[0]
	if title.PlayersOnline != 7 || title.PlayersInLobbies != 6 || len(title.Lobbies) != 4 {
		t.Fatalf("stats %s", body)
	}
	lobby, quick, private, match := title.Lobbies[0], title.Lobbies[1], title.Lobbies[2], title.Lobbies[3]
	if lobby.ID != "lobby-1" || lobby.Players != 2 || lobby.State != "waiting" {
		t.Fatalf("lobby %+v", lobby)
	}
	for _, ad := range []struct {
		got  string
		kind *string
		n    int
	}{{quick.ID, quick.GameType, quick.Players}, {private.ID, private.GameType, private.Players}} {
		if ad.n != 1 || ad.kind == nil {
			t.Fatalf("advertisement %+v in %s", ad, body)
		}
	}
	if quick.ID != "ad-1" || *quick.GameType != "Quick Match" || quick.State != "waiting" || *quick.MaxPlayers != 2 ||
		private.ID != "ad-2" || *private.GameType != "Private Match" || len(quick.Attributes) != 0 {
		t.Fatalf("advertisements %+v %+v", quick, private)
	}
	if match.ID != "game-1" || match.State != "playing" || match.Players != 2 || *match.MaxPlayers != 2 ||
		match.GameType != nil || match.Map != nil || match.StartedAt == nil {
		t.Fatalf("match %+v", match)
	}
	if started, err := time.Parse(time.RFC3339, *match.StartedAt); err != nil || started.Before(before) {
		t.Fatalf("started_at %v (%v), want at or after %v", *match.StartedAt, err, before)
	}

	// Privacy: none of the synthetic names, player IDs, ratings, games played,
	// the match's wire ID or any address may appear.
	leaks := []string{"198.51.100.", "10.77.0.", strconv.FormatUint(wireMatch, 10), "8765", "4321", "8764", "4320"}
	for _, p := range everyone {
		leaks = append(leaks, p.name, strconv.FormatUint(p.id, 10))
	}
	for _, leak := range leaks {
		if bytes.Contains(body, []byte(leak)) {
			t.Errorf("stats contain %q: %s", leak, body)
		}
	}

	// The match ends when both clear the in-match flag; a disconnect removes
	// the host's advertisement and the player from the lobby counts.
	for _, p := range []*player{epsilon, zeta} {
		p.Session.(game.PresenceSession).Presence(0)
	}
	gamma.Close()
	alpha.Close()
	body, doc = fetchStats(t, definition)
	title = doc.Games[0]
	if title.PlayersOnline != 5 || title.PlayersInLobbies != 2 || len(title.Lobbies) != 2 ||
		title.Lobbies[0].Players != 1 || title.Lobbies[1].ID != "ad-2" {
		t.Fatalf("after the match and disconnects: %s", body)
	}
}
