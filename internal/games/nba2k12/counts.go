package nba2k12

import (
	"encoding/binary"
	"slices"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

// The online menu shows "Online: %d" and "Playing: %d" from two words that
// the 0x8c callback (0x001917e0) writes. The client asks with 0x0c each time
// it enters the online menu and leaves the callback installed, so later 0x8c
// pushes update the menu in place.
const (
	countRowSize    = 10
	maxCountRows    = 16
	countOnline     = 0
	countPlaying    = 1
	presenceInMatch = 0x2 // 0x08 flag set by match setup (0x00190650), cleared by 0x00190a68
)

// playerCounts answers 0x0c. The request is a u16 row count, then rows of
// u8 type (1), u8 counter, u32 title ID, u32 zero. 0x8c echoes the rows with
// the counter value in the last word.
func (s *lobbySession) playerCounts(payload []byte) [][]byte {
	if len(payload) < 2 {
		return nil
	}
	rows := int(binary.LittleEndian.Uint16(payload))
	if rows > maxCountRows || len(payload) != 2+rows*countRowSize {
		return nil
	}
	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	s.countQuery = slices.Clone(payload)
	return [][]byte{s.lobby.countReply(s.countQuery)}
}

// Presence records the client's 0x08 flags.
func (s *lobbySession) Presence(flags uint32) {
	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	s.lobby.updateCounts(func() { s.presence = flags })
	if flags&presenceInMatch != 0 && s.lobby.relay != nil {
		s.lobby.policy.playing(s.player.ID)
	}
}

// join counts a new session. A reconnecting player replaces the old session.
func (l *lobbyService) join(s *lobbySession) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.updateCounts(func() { l.players[s.player.ID] = s })
}

// leave runs with the lobby lock held.
func (l *lobbyService) leave(s *lobbySession) {
	l.updateCounts(func() {
		if l.players[s.player.ID] == s {
			delete(l.players, s.player.ID)
		}
	})
}

// updateCounts applies change and pushes new counts to every client that has
// asked for them, if either count moved. It runs with the lobby lock held.
func (l *lobbyService) updateCounts(change func()) {
	online, playing := l.counts()
	change()
	if nowOnline, nowPlaying := l.counts(); nowOnline == online && nowPlaying == playing {
		return
	}
	for _, player := range l.players {
		if player.countQuery != nil {
			player.notify(vc.Frame{Opcode: 0x8c, Payload: l.countReply(player.countQuery)})
		}
	}
}

func (l *lobbyService) counts() (online, playing uint32) {
	for _, player := range l.players {
		online++
		if player.presence&presenceInMatch != 0 {
			playing++
		}
	}
	return online, playing
}

func (l *lobbyService) countReply(query []byte) []byte {
	online, playing := l.counts()
	body := slices.Clone(query)
	for row := body[2:]; len(row) >= countRowSize; row = row[countRowSize:] {
		var value uint32
		if row[0] == 1 {
			switch row[1] {
			case countOnline:
				value = online
			case countPlaying:
				value = playing
			}
		}
		binary.LittleEndian.PutUint32(row[6:], value)
	}
	return body
}
