package nba2k12

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

const (
	matchAttributeTypeMask = 0x00f00000
	matchWildcard          = matchAttributeTypeMask
	matchModePrivate       = 1
	matchModeQuick         = 2
	matchModeFiltered      = 3
	matchSearchComplete    = 0x80000000
	maxMatchProbes         = 128 // retail candidate ID buffer at 0x001f6878
	// Two players who search at once each find the other's advertisement.
	// The first introduction wins for this long.
	crossProbeWindow = 30 * time.Second
)

type matchAdvertisement struct {
	host                                        *lobbySession
	games, rating, version, maxGames, minRating uint64
	private                                     bool
	options                                     []byte
}

type matchAttribute struct {
	tag   uint32
	value []byte
}

// compatibleVersion compares the version words from 0x00195c08. Bits 0-15
// hold the build value 0x27 and bits 16-30 hold the truncated measured refresh
// rate, with 0x8000000 set by 0x001a7118. Real consoles report 60 Hz on NTSC
// while PCSX2 can report 59, so allow a one-hertz difference.
func compatibleVersion(a, b uint64) bool {
	if a == b {
		return true
	}
	const flag = 0x8000000
	if a&0xffff != b&0xffff || a&flag != b&flag || a>>31 != b>>31 {
		return false
	}
	rateA, rateB := int64(a>>16&0x7ff), int64(b>>16&0x7ff)
	return rateA-rateB <= 1 && rateB-rateA <= 1
}

// describeAttributes renders tags and numeric values for the server log.
func describeAttributes(fields []matchAttribute) []string {
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if number, ok := field.number(); ok {
			out = append(out, fmt.Sprintf("%#x=%d", field.tag, number))
		} else {
			out = append(out, fmt.Sprintf("%#x:%dB", field.tag, len(field.value)))
		}
	}
	return out
}

// The final words of both request headers contain the attribute count and
// byte length. Each attribute has a tag and a byte length before its value.
func decodeMatchAttributes(payload []byte) ([]matchAttribute, bool) {
	if len(payload) < 8 {
		return nil, false
	}
	count := binary.LittleEndian.Uint32(payload)
	size := binary.LittleEndian.Uint32(payload[4:])
	payload = payload[8:]
	if size != uint32(len(payload)) || count > size/8 {
		return nil, false
	}
	attributes := make([]matchAttribute, 0, count)
	for range count {
		if len(payload) < 8 {
			return nil, false
		}
		tag := binary.LittleEndian.Uint32(payload)
		size := binary.LittleEndian.Uint32(payload[4:])
		payload = payload[8:]
		if size > uint32(len(payload)) {
			return nil, false
		}
		attributes = append(attributes, matchAttribute{tag: tag, value: payload[:size]})
		payload = payload[size:]
	}
	return attributes, len(payload) == 0
}

func (a matchAttribute) number() (uint64, bool) {
	if a.tag&matchAttributeTypeMask != 0 || len(a.value) != 8 {
		return 0, false
	}
	return binary.LittleEndian.Uint64(a.value), true
}

func (s *lobbySession) publishMatch(payload []byte) [][]byte {
	if len(payload) < 20 || !s.peerIP.Is4() {
		return nil
	}
	privacy := binary.LittleEndian.Uint32(payload)
	fields, ok := decodeMatchAttributes(payload[12:])
	if !ok || privacy > 1 {
		return nil
	}
	var values [9]uint64
	var options []byte
	for _, field := range fields {
		if value, ok := field.number(); ok && field.tag < uint32(len(values)) {
			values[field.tag] = value
		}
		if privacy == 1 && field.tag == 0x200006 && len(field.value) == 0xb0 {
			options = bytes.Clone(field.value)
		}
	}
	slog.Info("match published", "player", s.player.ID, "private", privacy, "games", values[1], "rating", values[2],
		"version", values[3], "max_games", values[7], "min_rating", values[8], "attributes", describeAttributes(fields))
	if values[5] != s.player.ID {
		return [][]byte{{1, 0, 0, 0}}
	}
	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	s.removeMatch()
	s.lobby.nextMatchID++
	s.matchID = s.lobby.nextMatchID
	s.lobby.matches[s.matchID] = matchAdvertisement{
		host: s, games: values[1], rating: values[2], version: values[3],
		maxGames: values[7], minRating: values[8], private: privacy == 1, options: options,
	}
	return [][]byte{binary.LittleEndian.AppendUint64(make([]byte, 4), s.matchID)}
}

// removeMatch runs while the lobby service lock is held.
func (s *lobbySession) removeMatch() {
	delete(s.lobby.matches, s.matchID)
	s.matchID = 0
}

func (s *lobbySession) searchMatches(payload []byte) [][]byte {
	if len(payload) < 16 {
		return nil
	}
	mode := binary.LittleEndian.Uint32(payload)
	limit := binary.LittleEndian.Uint32(payload[4:])
	fields, ok := decodeMatchAttributes(payload[8:])
	if !ok {
		return nil
	}
	body := binary.LittleEndian.AppendUint32(make([]byte, 4), matchSearchComplete)
	if mode == matchModePrivate {
		return s.searchPrivateMatch(body, fields, limit)
	}

	maxGames, minRating := ^uint64(0), uint64(0)
	switch {
	case mode == matchModeQuick && len(fields) == 2:
	case mode == matchModeFiltered && len(fields) == 4:
		if number, ok := fields[0].number(); ok {
			maxGames = number
		} else if fields[0].tag != matchWildcard || len(fields[0].value) != 0 {
			return nil
		}
		if number, ok := fields[1].number(); ok {
			minRating = number
		} else if fields[1].tag != matchWildcard || len(fields[1].value) != 0 {
			return nil
		}
		fields = fields[2:]
	default:
		return nil
	}
	version, ok := fields[0].number()
	if !ok {
		return nil
	}

	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	ids := make([]uint64, 0, len(s.lobby.matches))
	var skipped []string
	for id, match := range s.lobby.matches {
		if !match.private && match.host.player.ID != s.player.ID &&
			compatibleVersion(match.version, version) && match.games <= maxGames && match.rating >= minRating {
			ids = append(ids, id)
		} else if match.host.player.ID != s.player.ID {
			skipped = append(skipped, fmt.Sprintf("host=%d private=%t version=%d games=%d rating=%d",
				match.host.player.ID, match.private, match.version, match.games, match.rating))
		}
	}
	slog.Info("match search", "player", s.player.ID, "mode", mode, "version", version, "max_games", maxGames,
		"min_rating", minRating, "found", len(ids), "skipped", skipped)
	slices.Sort(ids)
	ids = ids[:min(uint32(len(ids)), limit)]
	binary.LittleEndian.PutUint32(body[4:], matchSearchComplete|uint32(len(ids)))
	for _, id := range ids {
		match := s.lobby.matches[id]
		body = s.appendMatchEndpoint(body, id, match)
		body = binary.LittleEndian.AppendUint64(body, match.games)
		body = binary.LittleEndian.AppendUint64(body, match.rating)
		body = binary.LittleEndian.AppendUint64(body, match.maxGames)
		body = binary.LittleEndian.AppendUint64(body, match.minRating)
	}
	return [][]byte{body}
}

func (s *lobbySession) appendMatchEndpoint(body []byte, id uint64, match matchAdvertisement) []byte {
	body = binary.LittleEndian.AppendUint64(body, id)
	ip := s.addressOf(match.host)
	return append(append(body, ip[:]...), make([]byte, 12)...)
}

type privateMatchAccess struct {
	id      uint64
	host    *lobbySession
	expires time.Time
}

func (s *lobbySession) searchPrivateMatch(body []byte, fields []matchAttribute, limit uint32) [][]byte {
	// Mode 1 requests one specific match. The title sizes its reply for
	// four numeric attributes and a length-prefixed 0xb0-byte options record.
	if limit != 1 || len(fields) != 1 || fields[0].tag != 0 {
		return [][]byte{body}
	}
	id, ok := fields[0].number()
	if !ok {
		return [][]byte{body}
	}
	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	match, live := s.lobby.matches[id]
	access := s.privateMatch
	if !live || !match.private || len(match.options) != 0xb0 || access.id != id ||
		access.host != match.host || !access.expires.After(time.Now()) || !s.peerIP.Is4() {
		return [][]byte{body}
	}
	binary.LittleEndian.PutUint32(body[4:], matchSearchComplete|1)
	body = s.appendMatchEndpoint(body, id, match)
	body = binary.LittleEndian.AppendUint64(body, match.games)
	body = binary.LittleEndian.AppendUint64(body, match.rating)
	body = binary.LittleEndian.AppendUint64(body, match.version)
	body = binary.LittleEndian.AppendUint64(body, match.host.player.ID)
	body = binary.LittleEndian.AppendUint16(body, uint16(len(match.options)))
	body = append(body, match.options...)
	// The PCSX2 host patch enables the title's existing introduction handler
	// while waiting for this invite. The guest opens UDP after reading the row.
	s.notifyMatchHost(match.host, id)
	return [][]byte{append(body, 0, 0)} // pad attributes to four bytes
}

// The host checks its own advertisement ID and sends a UDP probe to the guest.
func (s *lobbySession) notifyMatchHost(host *lobbySession, id uint64) {
	notice := binary.LittleEndian.AppendUint64(nil, id)
	ip := host.addressOf(s)
	host.notify(vc.Frame{Opcode: 0x06, Payload: append(notice, ip[:]...)})
}

type matchProbe struct {
	id uint64
	at time.Time
}

// probedMatch reports whether this player recently asked to join match id.
// It runs while the lobby lock is held. Refusing the reverse introduction
// leaves the other player as host instead of both acting as host and joiner.
func (s *lobbySession) probedMatch(id uint64) bool {
	return id != 0 && s.probed.id == id && time.Since(s.probed.at) < crossProbeWindow
}

func (s *lobbySession) probeMatches(payload []byte) [][]byte {
	if len(payload) < 4 || (len(payload)-4)%8 != 0 {
		return nil
	}
	count := binary.LittleEndian.Uint32(payload)
	if count != uint32((len(payload)-4)/8) || count > maxMatchProbes {
		return nil
	}

	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	searcher, searching := s.lobby.matches[s.matchID]
	seen := make(map[uint64]bool, count)
	replies := make([][]byte, 0, count)
	for offset := 4; offset < len(payload); offset += 8 {
		id := binary.LittleEndian.Uint64(payload[offset:])
		if seen[id] {
			continue
		}
		seen[id] = true
		candidate, found := s.lobby.matches[id]
		status := uint32(0)
		if !found && s.lobbyProbe(id) {
			status = 1
		} else if searching && found && !searcher.private && !candidate.private &&
			candidate.host.player.ID != s.player.ID && compatibleVersion(candidate.version, searcher.version) &&
			!candidate.host.probedMatch(s.matchID) {
			status = 1
			s.probed = matchProbe{id, time.Now()}
			s.introduceRanked(candidate.host)
			s.notifyMatchHost(candidate.host, id)
		}
		// A zero status marks an unavailable candidate complete in the client.
		reply := binary.LittleEndian.AppendUint64(nil, id)
		replies = append(replies, binary.LittleEndian.AppendUint32(reply, status))
	}
	return replies
}
