package nba2k12

import (
	"context"
	"encoding/binary"
	"log/slog"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

// Lobby challenges use 0x65 route 0 with delivery 0 and one recipient. The
// retail delivery dispatcher at 0x00191668 handles kinds 2-5 only on route 0.
const (
	challengeOffer   = 2 // 0x00196910: 0xb8-byte settings record
	challengeAccept  = 3 // 0x00198b70, received by 0x001990c0
	challengeDecline = 4 // 0x00198ab0: u32 reason, received by 0x00199110
	challengeCancel  = 5 // 0x00198af8, received by 0x001993b8

	challengeRecordSize = 0xb8
	// The settings record from 0x001974b8 holds the sender's player ID here.
	// 0x00199540 replies to that ID, and voice offers use the same layout.
	settingsSenderOffset = 0x68
	peerRecordSize       = 0x18
)

// registerProbe stores the u64 that 0x001ed5f8 sends in 0x35 on lobby entry.
// The client arms its UDP probe responder with the same value through
// 0x001a5310 and 0x001f6a18, so other players' probes must carry it.
func (s *lobbySession) registerProbe(payload []byte) [][]byte {
	if len(payload) != 8 {
		return nil
	}
	s.lobby.mu.Lock()
	s.probeID = binary.LittleEndian.Uint64(payload)
	s.lobby.mu.Unlock()
	return [][]byte{} // 0x35 has no completion callback.
}

// peerRecord answers 0x36 from 0x001ed688. The lobby player menu and the
// challenge accept path both look up a player ID. 0x001f51f0 copies the
// 24-byte record after a zero status, then 0x001f6878 probes the u64 ID at
// the IPv4 address and 0x00196bf0 uses the address for gameplay.
func (s *lobbySession) peerRecord(payload []byte) [][]byte {
	if len(payload) != 8 {
		return nil
	}
	target := binary.LittleEndian.Uint64(payload)
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()
	lobby.mu.Lock()
	defer lobby.mu.Unlock()
	peer := lobby.members[target]
	if peer == nil {
		peer = lobby.online[target]
	}
	if peer == nil || peer == s || !peer.peerIP.Is4() {
		return [][]byte{{1, 0, 0, 0}}
	}
	body := binary.LittleEndian.AppendUint32(nil, 0)
	body = binary.LittleEndian.AppendUint64(body, peer.probeID)
	ip := s.addressOf(peer)
	body = append(body, ip[:]...)
	return [][]byte{append(body, make([]byte, peerRecordSize-12)...)}
}

// lobbyProbe introduces a lobby probe requested through 0x06. It runs with the
// lobby lock held and returns false when id is not a lobby probe target.
func (s *lobbySession) lobbyProbe(id uint64) bool {
	if id == 0 || s.lobby.members[s.player.ID] != s {
		return false
	}
	for _, member := range s.lobby.members {
		if member != s && member.probeID == id {
			s.notifyMatchHost(member, id)
			return true
		}
	}
	return false
}

func (s *lobbySession) challenge(ctx context.Context, payload []byte) [][]byte {
	// route 0, delivery 0, kind, lobby ID, one recipient, body size
	const headerSize = 2 + 2 + 4 + 4 + 4 + 8 + 2
	if len(payload) < headerSize ||
		binary.LittleEndian.Uint16(payload) != 0 ||
		binary.LittleEndian.Uint16(payload[2:]) != 0 ||
		binary.LittleEndian.Uint32(payload[8:]) != publicLobbyID ||
		binary.LittleEndian.Uint32(payload[12:]) != 1 ||
		int(binary.LittleEndian.Uint16(payload[24:])) != len(payload)-headerSize {
		return nil
	}
	kind := binary.LittleEndian.Uint32(payload[4:])
	target := binary.LittleEndian.Uint64(payload[16:])
	data := payload[headerSize:]
	switch kind {
	case challengeOffer:
		if len(data) != challengeRecordSize ||
			binary.LittleEndian.Uint64(data[settingsSenderOffset:]) != s.player.ID {
			return nil
		}
	case challengeDecline:
		if len(data) != 4 {
			return nil
		}
	case challengeAccept, challengeCancel:
		if len(data) != 0 {
			return nil
		}
	default:
		return nil
	}

	// Leaving the lobby cancels toward a cleared target, so drop quietly.
	dropped := func(reason string) [][]byte {
		slog.InfoContext(ctx, "challenge not delivered", "player", s.player.ID, "kind", kind, "target", target, "reason", reason)
		return [][]byte{}
	}
	if target == 0 || target == s.player.ID {
		return dropped("no target")
	}
	if !s.contactAllowed(ctx, target, false) {
		return dropped("blocked")
	}
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()
	lobby.mu.Lock()
	defer lobby.mu.Unlock()
	peer := lobby.members[target]
	if lobby.members[s.player.ID] != s || peer == nil {
		return dropped("not both in lobby")
	}
	sent := socialOffer{from: s, to: peer, challenge: true}
	received := socialOffer{from: peer, to: s, challenge: true}
	switch kind {
	case challengeOffer:
		if lobby.relay != nil {
			lobby.policy.retry(s.player.ID)
		}
		lobby.takeOffer(sent)
		if !lobby.addOffer(sent, 0) {
			return dropped("duplicate offer")
		}
	case challengeAccept:
		if _, ok := lobby.takeOffer(received); !ok {
			return dropped("no offer from target")
		}
		s.introduceRanked(peer)
		lobby.introduced(s, peer, true)
		// Let the challenger's armed responder punch toward the accepting
		// player, as the 0x06 host notice does for Quick Match.
		if peer.probeID != 0 {
			s.notifyMatchHost(peer, peer.probeID)
		}
	case challengeDecline:
		if _, ok := lobby.takeOffer(received); !ok {
			return dropped("no offer from target")
		}
	case challengeCancel:
		if _, ok := lobby.takeOffer(sent); !ok {
			return dropped("no offer to target")
		}
	}
	peer.notify(vc.Frame{Opcode: 0xe5, Payload: encodeSocialDelivery(s.player, 0, kind, data)})
	return [][]byte{}
}
