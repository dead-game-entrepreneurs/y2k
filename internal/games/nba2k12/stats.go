package nba2k12

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
)

// NBA 2K12 matches are one against one: a ranked match registers one
// participant from each console (0x53 player count 1, game.RankedMatch).
const matchPlayers = 2

// activity snapshots the public stats document's view of the title under the
// lobby lock (docs/games/nba2k12/public-stats.md). It reports counts and the
// server-side match kind only: no names, player IDs, ratings or addresses.
func (l *lobbyService) activity() game.Activity {
	l.mu.Lock()
	defer l.mu.Unlock()

	busy := make(map[uint64]bool)
	lobby := game.Lobby{ID: "lobby-" + strconv.Itoa(publicLobbyID), MaxPlayers: lobbyCapacity,
		GameType: "Public Lobby", Attributes: map[string]any{}}
	for id := range l.members {
		if l.players[id] != nil {
			lobby.Players++
			busy[id] = true
		}
	}
	var lobbies []game.Lobby
	if lobby.Players > 0 { // the fixed room counts only while in use (docs/stats-api.md)
		lobbies = append(lobbies, lobby)
	}

	// Advertisements wait for an opponent. 0x31 withdraws them when the match
	// starts, and a disconnect removes them.
	ids := make([]uint64, 0, len(l.matches))
	for id := range l.matches {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		match := l.matches[id]
		if l.players[match.host.player.ID] != match.host {
			continue
		}
		busy[match.host.player.ID] = true
		kind := "Quick Match"
		if match.private {
			kind = "Private Match"
		}
		lobbies = append(lobbies, game.Lobby{ID: "ad-" + strconv.FormatUint(id, 10), Players: 1,
			MaxPlayers: matchPlayers, GameType: kind, Attributes: map[string]any{}})
	}

	// A registered match is playing while one of its players reports the 0x08
	// in-match flag. Matches the client never registers (private invites, or
	// any match without a database) count only toward PlayersInLobbies.
	playing := make(map[*registeredMatch]int)
	for id, player := range l.players {
		if player.presence&presenceInMatch == 0 {
			continue
		}
		busy[id] = true
		if player.ranked != nil {
			playing[player.ranked]++
		}
	}
	matches := make([]*registeredMatch, 0, len(playing))
	for match := range playing {
		matches = append(matches, match)
	}
	slices.SortFunc(matches, func(a, b *registeredMatch) int { return cmp.Compare(a.seq, b.seq) })
	for _, match := range matches {
		lobbies = append(lobbies, game.Lobby{ID: "game-" + strconv.FormatUint(match.seq, 10), Players: playing[match],
			MaxPlayers: matchPlayers, Attributes: map[string]any{}, StartedAt: match.start})
	}
	return game.Activity{PlayersOnline: len(l.players), PlayersInLobbies: len(busy), Lobbies: lobbies}
}
