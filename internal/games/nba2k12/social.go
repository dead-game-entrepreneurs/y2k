package nba2k12

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

const (
	friendOnline   = 1
	friendOutgoing = 0x100000
	friendIncoming = 0x200000
	// A voice request waits in the recipient's request list until they open it,
	// and the sender's "End Voice Chat" revokes it, so keep it for a while.
	offerLifetime     = 10 * time.Minute
	gameOfferLifetime = 5 * time.Minute
)

type socialOffer struct {
	from, to  *lobbySession
	route     uint16
	voice     bool
	challenge bool
}

type offerState struct {
	expires time.Time
	matchID uint64
}

func (s *lobbySession) friendSnapshot(ctx context.Context, frame vc.Frame) [][]byte {
	if len(frame.Payload) != 0 {
		return nil
	}
	store := s.services.Social
	if store == nil {
		return [][]byte{make([]byte, 4)}
	}
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()

	friends, err := store.Friends(ctx, s.player.ID)
	if err != nil {
		slog.WarnContext(ctx, "load friend roster", "err", err)
		return [][]byte{make([]byte, 4)}
	}
	body := binary.LittleEndian.AppendUint32(nil, uint32(len(friends)))
	for _, friend := range friends {
		body = binary.LittleEndian.AppendUint64(body, friend.Player.ID)
		var name [16]byte
		copy(name[:], friend.Player.Name)
		body = append(body, name[:]...)
		var flags uint32
		if !friend.Accepted {
			flags = friendIncoming
			if friend.Proposer == s.player.ID {
				flags = friendOutgoing
			}
		}
		body = appendPresence(body, flags, lobby.online[friend.Player.ID] != nil, 0)
	}
	previous := lobby.online[s.player.ID]
	if previous != nil && previous != s {
		lobby.removeOffers(previous)
	}
	lobby.online[s.player.ID] = s
	// Queue the snapshot before any pushes that add or update its rows.
	s.notify(vc.Frame{Opcode: 0xc1, Token: frame.Token, Payload: body})
	if previous == nil {
		s.pushPresence(friends, true)
	}
	return [][]byte{}
}

func appendPresence(body []byte, flags uint32, online bool, value uint64) []byte {
	var title uint16
	if online {
		flags |= friendOnline
		title = titleID
	}
	body = binary.LittleEndian.AppendUint32(body, flags)
	body = binary.LittleEndian.AppendUint16(body, title)
	body = binary.LittleEndian.AppendUint64(body, value)
	return binary.LittleEndian.AppendUint16(body, 0) // no attachment
}

// These helpers are called with the social lock held.
func (s *lobbySession) pushPresence(friends []game.Friend, online bool) {
	body := appendPresence(binary.LittleEndian.AppendUint64(nil, s.player.ID), 0, online, 0)
	for _, friend := range friends {
		if peer := s.lobby.online[friend.Player.ID]; peer != nil {
			peer.notify(vc.Frame{Opcode: 0xc3, Payload: body})
		}
	}
}

func (s *lobbySession) closeSocial() {
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()
	lobby.removeOffers(s)
	if lobby.online[s.player.ID] != s {
		return
	}
	delete(lobby.online, s.player.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	friends, err := s.services.Social.Friends(ctx, s.player.ID)
	if err != nil {
		slog.WarnContext(ctx, "load friend roster on disconnect", "err", err)
		return
	}
	s.pushPresence(friends, false)
}

func (l *lobbyService) removeOffers(session *lobbySession) {
	for offer := range l.offers {
		if offer.from == session || offer.to == session {
			delete(l.offers, offer)
		}
	}
}

func readFriendName(payload []byte) (string, bool) {
	if len(payload) < 4 || len(payload) > 32 || len(payload)%2 != 0 ||
		binary.LittleEndian.Uint16(payload[len(payload)-2:]) != 0 {
		return "", false
	}
	name := make([]byte, 0, len(payload)/2-1)
	for pos := 0; pos < len(payload)-2; pos += 2 {
		unit := binary.LittleEndian.Uint16(payload[pos:])
		if unit <= 32 || unit >= 127 {
			return "", false
		}
		name = append(name, byte(unit))
	}
	return string(name), true
}

func friendFailure(message string) [][]byte {
	return [][]byte{appendLobbyString([]byte{1, 0, 0, 0}, message)}
}

func (s *lobbySession) friendAction(ctx context.Context, payload []byte) [][]byte {
	if len(payload) < 12 {
		return nil
	}
	action, target := binary.LittleEndian.Uint32(payload), binary.LittleEndian.Uint64(payload[4:])
	if action != 9 && len(payload) != 12 {
		return nil
	}
	if action == 5 && target == 0 {
		return [][]byte{} // matchmaking cleanup
	}
	store := s.services.Social
	if store == nil {
		if action == 9 {
			return friendFailure("Friends are unavailable.")
		}
		return [][]byte{}
	}
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()
	if lobby.online[s.player.ID] != s {
		if action == 9 {
			return friendFailure("Friends are unavailable.")
		}
		return [][]byte{}
	}
	if action == 9 {
		name, ok := readFriendName(payload[12:])
		if !ok || target != 0 {
			return friendFailure("Enter a valid account name.")
		}
		player, err := store.ResolvePlayer(ctx, name)
		if err != nil {
			return friendFailure("Player unavailable.")
		}
		target = player.ID
	}

	var change game.FriendAction
	switch action {
	case 0, 9:
		change = game.ProposeFriend
	case 1:
		change = game.DeclineFriend
	case 2:
		change = game.AcceptFriend
	case 7:
		change = game.RemoveFriend
	case 8:
		change = game.BlockFriend
	case 3, 4, 5, 6:
		s.gameInvitation(ctx, action, target)
		return [][]byte{}
	default:
		return nil
	}
	peer, changed, err := store.ChangeFriend(ctx, s.player.ID, target, change)
	if err != nil {
		if !errors.Is(err, game.ErrSocialRejected) {
			slog.WarnContext(ctx, "change friend relationship", "err", err)
		}
		if action == 9 {
			return friendFailure("Friend request unavailable.")
		}
		return [][]byte{}
	}
	if changed {
		online := lobby.online[peer.ID]
		if change == game.ProposeFriend {
			s.pushNewFriend(peer, friendOutgoing, online != nil)
			if online != nil {
				online.pushNewFriend(s.player, friendIncoming, true)
			}
		} else if online != nil {
			if change != game.AcceptFriend {
				lobby.mu.Lock()
				if online.privateMatch.host == s {
					online.privateMatch = privateMatchAccess{}
				}
				if s.privateMatch.host == online {
					s.privateMatch = privateMatchAccess{}
				}
				lobby.mu.Unlock()
				for offer := range lobby.offers {
					if (offer.from == s && offer.to == online) || (offer.from == online && offer.to == s) {
						delete(lobby.offers, offer)
					}
				}
			}
			online.pushFriendAction(action, s.player.ID)
		}
	}
	if action == 9 {
		return [][]byte{make([]byte, 4)}
	}
	return [][]byte{}
}

func (s *lobbySession) pushNewFriend(other vc.Player, flags uint32, online bool) {
	if online {
		flags |= friendOnline
	}
	body := appendLobbyString(binary.LittleEndian.AppendUint64(nil, other.ID), other.Name)
	s.notify(vc.Frame{Opcode: 0xc2, Payload: binary.LittleEndian.AppendUint32(body, flags)})
	if online {
		body := appendPresence(binary.LittleEndian.AppendUint64(nil, other.ID), 0, true, 0)
		s.notify(vc.Frame{Opcode: 0xc3, Payload: body})
	}
}

func (s *lobbySession) pushFriendAction(action uint32, other uint64) {
	body := binary.LittleEndian.AppendUint32(nil, action)
	s.notify(vc.Frame{Opcode: 0x40, Payload: binary.LittleEndian.AppendUint64(body, other)})
}

func (s *lobbySession) socialMutes(ctx context.Context, frame vc.Frame) [][]byte {
	store := s.services.Social
	if frame.Opcode == 0x2f {
		if len(frame.Payload) != 0 {
			return nil
		}
		var mutes []uint64
		if store != nil {
			var err error
			mutes, err = store.Mutes(ctx, s.player.ID)
			if err != nil {
				slog.WarnContext(ctx, "load voice mutes", "err", err)
			}
		}
		body := binary.LittleEndian.AppendUint32(nil, uint32(len(mutes)))
		for _, id := range mutes {
			body = binary.LittleEndian.AppendUint64(body, id)
		}
		return [][]byte{body}
	}
	if len(frame.Payload) != 8 {
		return nil
	}
	if store != nil {
		err := store.SetMute(ctx, s.player.ID, binary.LittleEndian.Uint64(frame.Payload), frame.Opcode == 0x2d)
		if err != nil && !errors.Is(err, game.ErrSocialRejected) {
			slog.WarnContext(ctx, "set voice mute", "err", err)
		}
	}
	return [][]byte{}
}

func (s *lobbySession) gameInvitation(ctx context.Context, action uint32, target uint64) {
	peer := s.lobby.online[target]
	if peer == nil || peer == s || !s.contactAllowed(ctx, target, true) {
		return
	}
	offer := socialOffer{from: s, to: peer}
	switch action {
	case 3:
		s.lobby.mu.Lock()
		var matchID uint64
		if match, found := s.lobby.matches[s.matchID]; found && match.private && len(match.options) == 0xb0 {
			matchID = s.matchID
		}
		s.lobby.mu.Unlock()
		if !s.lobby.addOffer(offer, matchID) {
			return
		}
		// The retail accept menu reads this presence value as its match ID
		// before it submits a mode-1 search.
		if matchID != 0 {
			body := appendPresence(binary.LittleEndian.AppendUint64(nil, s.player.ID), 0, true, matchID)
			peer.notify(vc.Frame{Opcode: 0xc3, Payload: body})
		}
	case 4, 6:
		pending, ok := s.lobby.takeOffer(socialOffer{from: peer, to: s})
		if !ok {
			return
		}
		if action == 6 && pending.matchID != 0 {
			s.lobby.mu.Lock()
			s.privateMatch = privateMatchAccess{pending.matchID, peer, pending.expires}
			s.lobby.mu.Unlock()
		}
	case 5:
		if _, ok := s.lobby.takeOffer(offer); !ok {
			return
		}
	}
	peer.pushFriendAction(action, s.player.ID)
}

func (s *lobbySession) contactAllowed(ctx context.Context, target uint64, friendsOnly bool) bool {
	if s.services.Social == nil {
		return !friendsOnly
	}
	allowed, err := s.services.Social.CanContact(ctx, s.player.ID, target, friendsOnly)
	if err != nil {
		slog.WarnContext(ctx, "check social delivery", "err", err)
	}
	return allowed
}

func (l *lobbyService) addOffer(offer socialOffer, matchID uint64) bool {
	now := time.Now()
	for previous, state := range l.offers {
		if !state.expires.After(now) {
			delete(l.offers, previous)
		}
	}
	if _, duplicate := l.offers[offer]; duplicate {
		return false
	}
	lifetime := offerLifetime
	if !offer.voice {
		lifetime = gameOfferLifetime
	}
	l.offers[offer] = offerState{now.Add(lifetime), matchID}
	return true
}

func (l *lobbyService) takeOffer(offer socialOffer) (offerState, bool) {
	state := l.offers[offer]
	delete(l.offers, offer)
	return state, state.expires.After(time.Now())
}

func (s *lobbySession) voiceInvitation(ctx context.Context, payload []byte) [][]byte {
	if len(payload) < 8 || binary.LittleEndian.Uint16(payload[2:]) != 0 {
		return nil
	}
	route, kind := binary.LittleEndian.Uint16(payload), binary.LittleEndian.Uint32(payload[4:])
	if route > 1 || kind < 6 || kind > 9 {
		return nil
	}
	payload = payload[8:]
	if route == 0 {
		if len(payload) < 4 || binary.LittleEndian.Uint32(payload) != publicLobbyID {
			return nil
		}
		payload = payload[4:]
	}
	if len(payload) < 14 || binary.LittleEndian.Uint32(payload) != 1 ||
		int(binary.LittleEndian.Uint16(payload[12:])) != len(payload)-14 {
		return nil
	}
	target := binary.LittleEndian.Uint64(payload[4:])
	data := payload[14:]
	if kind == 6 {
		if len(data) != 0xa0 || binary.LittleEndian.Uint64(data[0x68:]) != s.player.ID {
			return nil
		}
	} else if len(data) != 0 {
		return nil
	}
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()
	peer := lobby.online[target]
	if route == 0 {
		lobby.mu.Lock()
		peer = lobby.members[target]
		member := lobby.members[s.player.ID] == s
		lobby.mu.Unlock()
		if !member {
			return [][]byte{}
		}
	} else if lobby.online[s.player.ID] != s {
		return [][]byte{}
	}
	if peer == nil || target == s.player.ID || !s.contactAllowed(ctx, target, route == 1) {
		return [][]byte{}
	}
	offer := socialOffer{from: s, to: peer, route: route, voice: true}
	delivered := true
	switch kind {
	case 6:
		delivered = lobby.addOffer(offer, 0)
	case 7, 8:
		_, delivered = lobby.takeOffer(socialOffer{from: peer, to: s, route: route, voice: true})
		if delivered && kind == 7 && lobby.relayed(s, peer) {
			lobby.relay.prefer(s, peer)
		}
	case 9:
		_, delivered = lobby.takeOffer(offer)
	}
	slog.InfoContext(ctx, "voice signal", "from", s.player.ID, "to", target, "route", route,
		"kind", voiceKinds[kind], "delivered", delivered)
	if !delivered {
		return [][]byte{}
	}
	peer.notify(vc.Frame{Opcode: 0xe5, Payload: encodeSocialDelivery(s.player, route, kind, data)})
	return [][]byte{}
}

var voiceKinds = map[uint32]string{6: "request", 7: "accept", 8: "decline", 9: "revoke"}

func encodeSocialDelivery(player vc.Player, route uint16, kind uint32, data []byte) []byte {
	body := binary.LittleEndian.AppendUint16(nil, route)
	body = binary.LittleEndian.AppendUint32(body, kind)
	body = binary.LittleEndian.AppendUint64(body, player.ID)
	body = appendLobbyString(body, player.Name)
	body = binary.LittleEndian.AppendUint32(body, 0)
	body = binary.LittleEndian.AppendUint16(body, uint16(len(data)))
	return append(body, data...)
}
