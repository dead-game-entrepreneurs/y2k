package nba2k12

import (
	"context"
	"encoding/binary"
	"net/netip"
	"slices"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

const (
	publicLobbyID  = 1
	lobbyCapacity  = 16
	memberInfoSize = 0x2c
)

type lobbyService struct {
	mu          sync.Mutex
	socialMu    sync.Mutex
	online      map[uint64]*lobbySession
	offers      map[socialOffer]offerState
	members     map[uint64]*lobbySession
	matches     map[uint64]matchAdvertisement
	nextMatchID uint64
	// relay is set before sessions start when forced relay is enabled.
	relay *gameRelay
}

type lobbySession struct {
	lobby         *lobbyService
	player        vc.Player
	peerIP        netip.Addr
	lanIP         netip.Addr
	rtt           func() time.Duration
	notify        func(vc.Frame)
	info          [memberInfoSize]byte
	matchID       uint64
	probeID       uint64
	probed        matchProbe
	introductions map[*lobbySession]time.Time
	registration  rankedRegistration
	ranked        *registeredMatch
	privateMatch  privateMatchAccess
	mailboxReady  bool
	services      game.Services
}

func (s *lobbySession) Close() {
	s.lobby.mu.Lock()
	s.removeMatch()
	s.leaveLobby()
	for peer := range s.introductions {
		delete(peer.introductions, s)
	}
	s.lobby.mu.Unlock()
	s.closeSocial()
}

// addressOf returns the IPv4 this player should use to reach peer. With the
// forced relay it is always the relay. Otherwise players
// behind one NAT share a public address, so they get each other's LAN address
// instead of relying on hairpin NAT.
func (s *lobbySession) addressOf(peer *lobbySession) [4]byte {
	if s.lobby.relay != nil {
		return s.lobby.relay.public
	}
	if peer.peerIP == s.peerIP && peer.lanIP.Is4() && peer.lanIP.IsPrivate() &&
		s.lanIP.Is4() && s.lanIP.IsPrivate() {
		return peer.lanIP.As4()
	}
	return peer.peerIP.As4()
}

func (s *lobbySession) leaveLobby() {
	if s.lobby.members[s.player.ID] == s {
		delete(s.lobby.members, s.player.ID)
	}
}

func (s *lobbySession) Replies(ctx context.Context, frame vc.Frame) [][]byte {
	payload := frame.Payload
	switch frame.Opcode {
	case 0x10, 0x11, 0x12, 0x13:
		return s.mailbox(ctx, frame)
	case 0x0e:
		return s.saveOpponentFeedback(ctx, payload)
	case 0x2d, 0x2e, 0x2f:
		return s.socialMutes(ctx, frame)
	case 0x40:
		return s.friendAction(ctx, payload)
	case 0x41:
		return s.friendSnapshot(ctx, frame)
	case 0x06:
		return s.probeMatches(payload)
	case 0x30:
		return s.publishMatch(payload)
	case 0x31:
		if len(payload) != 8 {
			return nil
		}
		s.lobby.mu.Lock()
		if s.matchID == binary.LittleEndian.Uint64(payload) {
			s.removeMatch()
		}
		s.lobby.mu.Unlock()
		return [][]byte{} // unpublish has no reply
	case 0x33:
		return s.searchMatches(payload)
	case 0x35:
		return s.registerProbe(payload)
	case 0x36:
		return s.peerRecord(payload)
	case 0x1e:
		// 0x001ef168 frees the list buffer before sending, so 0x9e is ignored.
		return [][]byte{}
	case 0x0f, 0x1c, 0x50, 0x51, 0x52, 0x53, 0x54, 0x55:
		return s.rankReplies(ctx, frame)
	case 0x4a:
		return s.uploadVIP(ctx, payload)
	case 0x4c:
		return s.downloadVIP(ctx, payload)
	case 0x64: // Catalog
		if len(payload) != 4 {
			return nil
		}
		body := binary.LittleEndian.AppendUint32(nil, 1)
		body = binary.LittleEndian.AppendUint32(body, publicLobbyID)
		// A single browser group, with no category, flags, or restrictions.
		body = append(body, make([]byte, 3*4)...)
		body = appendLobbyString(body, "Public Lobby")
		body = appendLobbyString(body, "Open to all players")
		s.lobby.mu.Lock()
		players := len(s.lobby.members)
		s.lobby.mu.Unlock()
		body = binary.LittleEndian.AppendUint16(body, uint16(players))
		body = binary.LittleEndian.AppendUint16(body, lobbyCapacity)
		body = binary.LittleEndian.AppendUint16(body, 0) // no restriction data
		return [][]byte{body}
	case 0x60:
		if len(payload) != 4+2+2+memberInfoSize ||
			binary.LittleEndian.Uint32(payload) != publicLobbyID ||
			binary.LittleEndian.Uint16(payload[4:]) != 0 ||
			binary.LittleEndian.Uint16(payload[6:]) != memberInfoSize {
			body := appendLobbyString([]byte{0x60, 1, 0, 0, 0}, "Lobby unavailable")
			return [][]byte{body}
		}
		s.lobby.mu.Lock()
		copy(s.info[:], payload[8:])
		s.lobby.members[s.player.ID] = s
		s.lobby.mu.Unlock()
		return [][]byte{{0x60, 0, 0, 0, 0}}
	case 0x61:
		if len(payload) != 0 {
			return nil
		}
		s.lobby.mu.Lock()
		s.leaveLobby()
		s.lobby.mu.Unlock()
		return [][]byte{{0x61, 0, 0, 0, 0}}
	case 0x63:
		if len(payload) != 4 {
			return nil
		}
		return [][]byte{s.memberList(binary.LittleEndian.Uint32(payload))}
	case 0x65:
		if len(payload) >= 8 && binary.LittleEndian.Uint16(payload[2:]) == 0 {
			if kind := binary.LittleEndian.Uint32(payload[4:]); kind >= challengeOffer && kind <= challengeCancel {
				return s.challenge(ctx, payload)
			}
			return s.voiceInvitation(ctx, payload)
		}
		return s.lobbyChat(payload)
	default:
		return replies(frame)
	}
}

func (s *lobbySession) lobbyChat(payload []byte) [][]byte {
	const headerSize = 18
	if len(payload) < headerSize ||
		binary.LittleEndian.Uint16(payload) != 0 ||
		binary.LittleEndian.Uint16(payload[2:]) != 1 ||
		binary.LittleEndian.Uint32(payload[4:]) != 1 ||
		binary.LittleEndian.Uint32(payload[8:]) != publicLobbyID ||
		binary.LittleEndian.Uint32(payload[12:]) != 0 {
		return nil
	}
	message := payload[headerSize:]
	if len(message) < 2 || len(message) > 0x102 || len(message)%2 != 0 ||
		int(binary.LittleEndian.Uint16(payload[16:])) != len(message) ||
		binary.LittleEndian.Uint16(message[len(message)-2:]) != 0 {
		return nil
	}

	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	if s.lobby.members[s.player.ID] != s {
		return [][]byte{}
	}

	body := encodeSocialDelivery(s.player, 0, 1, message)
	for _, member := range s.lobby.members {
		member.notify(vc.Frame{Opcode: 0xe5, Payload: body})
	}
	return [][]byte{} // The broadcast also delivers the message to the sender.
}

func (s *lobbySession) memberList(id uint32) []byte {
	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	if id != publicLobbyID || s.lobby.members[s.player.ID] != s {
		return make([]byte, 4)
	}
	ids := make([]uint64, 0, len(s.lobby.members))
	for id := range s.lobby.members {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	body := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
	for _, id := range ids {
		member := s.lobby.members[id]
		body = binary.LittleEndian.AppendUint64(body, id)
		body = appendLobbyString(body, member.player.Name)
		body = append(body, make([]byte, 2*4)...)
		body = binary.LittleEndian.AppendUint16(body, memberInfoSize)
		body = append(body, member.info[:]...)
	}
	return body
}

func appendLobbyString(body []byte, value string) []byte {
	for _, unit := range utf16.Encode([]rune(value)) {
		body = binary.LittleEndian.AppendUint16(body, unit)
	}
	return binary.LittleEndian.AppendUint16(body, 0)
}
