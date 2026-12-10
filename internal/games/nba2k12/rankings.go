package nba2k12

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

const (
	rankedIntroWindow  = 2 * time.Minute
	rankedReportWindow = 2 * time.Hour
)

type rankedRegistration struct {
	wire uint64
	at   time.Time
}

type registeredMatch struct {
	match game.RankedMatch
	start time.Time
	seq   uint64 // public stats ID
}

// Called with the lobby lock held. Retain introductions after 0x31 withdraws
// advertisements, since the title registers the ranked match after 0x31.
func (s *lobbySession) introduceRanked(peer *lobbySession) {
	now := time.Now()
	for _, side := range []*lobbySession{s, peer} {
		if side.introductions == nil {
			side.introductions = make(map[*lobbySession]time.Time)
		}
		for candidate, at := range side.introductions {
			if now.Sub(at) > rankedIntroWindow {
				delete(side.introductions, candidate)
			}
		}
	}
	s.introductions[peer], peer.introductions[s] = now, now
}

func (s *lobbySession) registerRanked(wire uint64) {
	if wire == 0 || s.services.Rankings == nil {
		return
	}
	s.lobby.mu.Lock()
	defer s.lobby.mu.Unlock()
	if s.registration.wire == wire {
		return
	}
	now := time.Now()
	s.registration = rankedRegistration{wire, now}
	s.ranked = nil
	var opponent *lobbySession
	for candidate, introduced := range s.introductions {
		if now.Sub(introduced) > rankedIntroWindow || now.Sub(candidate.registration.at) > rankedIntroWindow ||
			candidate.registration.wire != wire || candidate.ranked != nil {
			continue
		}
		if opponent != nil {
			return // More than one candidate claims the same match.
		}
		opponent = candidate
	}
	if opponent == nil {
		return
	}
	a, b := s.player.ID, opponent.player.ID
	s.lobby.nextGameSeq++
	m := &registeredMatch{match: game.RankedMatch{WireID: wire, Players: [2]uint64{min(a, b), max(a, b)}}, start: now, seq: s.lobby.nextGameSeq}
	rand.Read(m.match.ID[:])
	s.ranked, opponent.ranked = m, m
	slog.Info("ranked match registered", "wire_match", wire, "players", m.match.Players)
	// A new match must come from a fresh introduction.
	clear(s.introductions)
	clear(opponent.introductions)
}

func (s *lobbySession) rankedReport(ctx context.Context, kind game.ReportKind, wire uint64, body []byte) bool {
	s.lobby.mu.Lock()
	ranked := s.ranked
	s.lobby.mu.Unlock()
	if ranked == nil || time.Since(ranked.start) > rankedReportWindow ||
		(kind != game.RecordSnapshot && ranked.match.WireID != wire) {
		// The retail teardown can also run before both sides register.
		return kind != game.RecordSnapshot
	}
	report := game.MatchReport{PlayerID: s.player.ID, Kind: kind, Body: body}
	err := s.services.Rankings.RecordReport(ctx, ranked.match, report, func(parts []game.MatchReport) *game.RankedResult {
		return finishRankedMatch(ranked.match, parts)
	})
	if err != nil {
		slog.WarnContext(ctx, "ranked report storage", "part", kind, "err", err)
		return false
	}
	return true
}

type reportKey struct {
	player uint64
	scope  uint32
	id     uint16
}

type rankedClaim struct {
	winner uint64
	scope  uint32
	deltas map[reportKey]uint64
}

func finishRankedMatch(match game.RankedMatch, reports []game.MatchReport) *game.RankedResult {
	var claims [2]rankedClaim
	var result game.RankedResult
	for i, player := range match.Players {
		var unregister, completion []byte
		for _, report := range reports {
			if report.PlayerID != player {
				continue
			}
			switch report.Kind {
			case game.UnregisterReport:
				unregister = report.Body
			case game.CompletionReport:
				completion = report.Body
			case game.RecordSnapshot:
				if row, ok := decodeSnapshot(report.Body, player); ok {
					result.Snapshots = append(result.Snapshots, row)
				}
			}
		}
		claim, ok := decodeRankedClaim(match, unregister, completion)
		if !ok {
			return nil
		}
		claims[i] = claim
	}
	first, second := claims[0], claims[1]
	if first.winner != second.winner || first.scope != second.scope {
		return nil
	}
	result.Winner, result.Scope = first.winner, first.scope
	// Project counters that both clients reported with the same value. Sort
	// by player, scope and field so concurrent finalizations lock in order.
	for _, player := range match.Players {
		for _, scope := range [...]uint32{1, 2, 3, 4, 5, 6, 7, 8} {
			row := vc.RecordRow{PlayerID: player, Scope: scope}
			for id := uint16(1); id <= 17; id++ {
				key := reportKey{player, scope, id}
				value, ok := first.deltas[key]
				if ok && value == second.deltas[key] && value != 0 {
					row.Fields = append(row.Fields, vc.RecordField{ID: id, Type: 1, Value: value})
				}
			}
			if len(row.Fields) > 0 {
				result.Deltas = append(result.Deltas, row)
			}
		}
	}
	return &result
}

func validUnregister(data []byte) bool {
	return len(data) >= 20 && binary.LittleEndian.Uint32(data[12:]) == uint32(len(data)-20) &&
		binary.LittleEndian.Uint32(data[len(data)-4:]) == 0
}

func validCompletion(data []byte) bool {
	return len(data) == 42 && binary.LittleEndian.Uint32(data) == 3 &&
		binary.LittleEndian.Uint16(data[12:]) == titleID
}

func decodeRankedClaim(match game.RankedMatch, unregister, completion []byte) (rankedClaim, bool) {
	if !validUnregister(unregister) || !validCompletion(completion) ||
		binary.LittleEndian.Uint64(unregister) != match.WireID ||
		binary.LittleEndian.Uint64(completion[4:]) != match.WireID ||
		binary.LittleEndian.Uint32(unregister[8:]) != 0 {
		return rankedClaim{}, false
	}
	a, b := binary.LittleEndian.Uint64(completion[14:]), binary.LittleEndian.Uint64(completion[22:])
	if min(a, b) != match.Players[0] || max(a, b) != match.Players[1] {
		return rankedClaim{}, false
	}
	// The first float is the team-A win input. The other two are progress
	// inputs. The report's actual victory/loss counters establish the result.
	teamAResult := binary.LittleEndian.Uint32(completion[30:])
	if (teamAResult != 0 && teamAResult != math.Float32bits(1)) ||
		!positiveFloat(completion[34:]) || !positiveFloat(completion[38:]) {
		return rankedClaim{}, false
	}

	claim := rankedClaim{deltas: make(map[reportKey]uint64)}
	payload := unregister[16 : len(unregister)-4]
	for len(payload) >= 2 {
		kind := binary.LittleEndian.Uint16(payload)
		payload = payload[2:]
		switch kind {
		case 0x8005:
			if len(payload) < 32 || claim.scope != 0 ||
				!bytes.Equal(payload[:16], completion[14:30]) || !bytes.Equal(payload[20:32], completion[30:42]) {
				return rankedClaim{}, false
			}
			claim.scope = binary.LittleEndian.Uint32(payload[16:])
			payload = payload[32:]
		case 0x8003:
			row, rest, ok := vc.DecodeRecordUpdateRow(payload)
			if !ok || (row.PlayerID != a && row.PlayerID != b) || row.Scope < 1 || row.Scope > 8 {
				return rankedClaim{}, false
			}
			for _, field := range row.Fields {
				if field.Type != 1 || field.ID < 1 || field.ID > 17 {
					continue
				}
				key := reportKey{row.PlayerID, row.Scope, field.ID}
				if _, exists := claim.deltas[key]; exists {
					return rankedClaim{}, false
				}
				claim.deltas[key] = uint64(uint32(field.Value))
			}
			payload = rest
		default:
			return rankedClaim{}, false
		}
	}
	if len(payload) != 0 || (claim.scope != 1 && claim.scope != 2) {
		return rankedClaim{}, false
	}
	winner, loser := b, a
	if teamAResult != 0 {
		winner, loser = a, b
	}
	claim.winner = winner
	for _, scope := range [2]uint32{claim.scope, 1} {
		win, loss := reportKey{winner, scope, 2}, reportKey{loser, scope, 3}
		if claim.deltas[win] == 1 && claim.deltas[loss] == 1 &&
			claim.deltas[reportKey{winner, scope, 3}] == 0 &&
			claim.deltas[reportKey{loser, scope, 2}] == 0 &&
			claim.deltas[reportKey{winner, scope, 4}] == 0 &&
			claim.deltas[reportKey{winner, scope, 5}] == 0 &&
			claim.deltas[reportKey{loser, scope, 4}] == 0 && claim.deltas[reportKey{loser, scope, 5}] == 0 {
			return claim, true
		}
	}
	return rankedClaim{}, false
}

func positiveFloat(data []byte) bool {
	v := math.Float32frombits(binary.LittleEndian.Uint32(data))
	return v > 0 && v <= math.MaxFloat32
}

func decodeSnapshot(body []byte, player uint64) (vc.RecordRow, bool) {
	if len(body) < 4 || binary.LittleEndian.Uint16(body) != 1 || binary.LittleEndian.Uint16(body[2:]) != 0x8001 {
		return vc.RecordRow{}, false
	}
	row, rest, ok := vc.DecodeRecordUpdateRow(body[4:])
	if !ok || len(rest) != 0 || row.PlayerID != player || row.Scope != 11 || len(row.Fields) != 13 {
		return vc.RecordRow{}, false
	}
	var seen uint16
	for _, field := range row.Fields {
		if field.ID < 17 || field.ID > 29 || (field.ID == 17 && field.Type != 1) || (field.ID != 17 && field.Type != 2) {
			return vc.RecordRow{}, false
		}
		seen |= 1 << (field.ID - 17)
	}
	return row, seen == (1<<13)-1
}

func (s *lobbySession) rankReplies(ctx context.Context, frame vc.Frame) [][]byte {
	data := frame.Payload
	switch frame.Opcode {
	case 0x53:
		if len(data) != 36 || binary.LittleEndian.Uint16(data[10:]) != 1 ||
			binary.LittleEndian.Uint64(data[12:]) != s.player.ID {
			return nil
		}
		s.registerRanked(binary.LittleEndian.Uint64(data))
		return [][]byte{}
	case 0x54:
		if !validUnregister(data) || !s.rankedReport(ctx, game.UnregisterReport, binary.LittleEndian.Uint64(data), data) {
			return nil
		}
		return [][]byte{nil}
	case 0x55:
		if len(data) >= 26 && len(data) <= 56 && binary.LittleEndian.Uint32(data) == 2 &&
			binary.LittleEndian.Uint16(data[14:]) == 1 && binary.LittleEndian.Uint64(data[16:]) == s.player.ID &&
			len(data)%2 == 0 && binary.LittleEndian.Uint16(data[len(data)-2:]) == 0 {
			s.registerRanked(binary.LittleEndian.Uint64(data[4:]))
			return [][]byte{}
		}
		if !validCompletion(data) || !s.rankedReport(ctx, game.CompletionReport, binary.LittleEndian.Uint64(data[4:]), data) {
			return nil
		}
		return [][]byte{{3, 0, 0, 0}}
	case 0x51:
		if _, ok := decodeSnapshot(data, s.player.ID); ok && s.rankedReport(ctx, game.RecordSnapshot, 0, data) {
			return [][]byte{make([]byte, 4)}
		}
		return [][]byte{{1, 0, 0, 0}}
	case 0x50:
		rows, ok := vc.DecodeRecordQuery(data)
		if !ok || len(data) > vc.MaxReplyPayload {
			return nil
		}
		s.readRankedRecords(ctx, rows)
		return [][]byte{vc.EncodeRecordReply(rows)}
	case 0x0f:
		return s.playerRatings(ctx, data)
	case 0x1c:
		return s.detailedRating(ctx, data)
	case 0x52:
		return s.leaderboard(ctx, data)
	}
	return nil
}

func (s *lobbySession) readRankedRecords(ctx context.Context, rows []vc.RecordRow) {
	if store := s.services.Rankings; store != nil {
		if err := store.ReadRecords(ctx, rows); err != nil {
			slog.WarnContext(ctx, "read ranked records", "err", err)
		}
	}
}

func (s *lobbySession) standings(ctx context.Context, ids []uint64) map[uint64]game.Standing {
	if store := s.services.Rankings; store != nil {
		standings, err := store.Standings(ctx, ids)
		if err != nil {
			slog.WarnContext(ctx, "read ranked standings", "err", err)
		}
		return standings
	}
	return nil
}

func rating(standing game.Standing) byte {
	total := uint64(standing.Wins) + uint64(standing.Losses)
	if total == 0 {
		return 0
	}
	return byte(uint64(standing.Wins) * 100 / total)
}

func (s *lobbySession) playerRatings(ctx context.Context, data []byte) [][]byte {
	if len(data) < 4 || (len(data)-4)%8 != 0 ||
		binary.LittleEndian.Uint32(data) != uint32((len(data)-4)/8) || (len(data)-4)/8 > 100 {
		return nil
	}
	var ids []uint64
	for offset := 4; offset < len(data); offset += 8 {
		id := binary.LittleEndian.Uint64(data[offset:])
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	standings := s.standings(ctx, ids)
	body := binary.LittleEndian.AppendUint32(nil, uint32(len(standings)))
	for _, id := range ids {
		if standing, ok := standings[id]; ok {
			body = binary.LittleEndian.AppendUint64(body, id)
			body = binary.LittleEndian.AppendUint32(body, standing.Wins)
			body = binary.LittleEndian.AppendUint32(body, 0)
			body = binary.LittleEndian.AppendUint32(body, standing.Losses)
			body = append(body, rating(standing), 0)
		}
	}
	return [][]byte{body}
}

func (s *lobbySession) detailedRating(ctx context.Context, data []byte) [][]byte {
	if len(data) != 12 {
		return nil
	}
	id := binary.LittleEndian.Uint64(data)
	limit := min(binary.LittleEndian.Uint32(data[8:]), 15)
	standing := s.standings(ctx, []uint64{id})[id]
	var history []game.RankedHistory
	if store := s.services.Rankings; store != nil {
		rows, err := store.History(ctx, id, int(limit))
		if err == nil {
			history = rows
		} else {
			slog.WarnContext(ctx, "read ranked history", "err", err)
		}
	}
	body := make([]byte, 12*4+2+4)
	binary.LittleEndian.PutUint32(body, standing.Wins)
	binary.LittleEndian.PutUint32(body[8*4:], standing.Losses)
	body[12*4] = rating(standing)
	binary.LittleEndian.PutUint32(body[12*4+2:], uint32(len(history)))
	for _, row := range history {
		body = appendLobbyString(body, row.Opponent)
		year, month, day := row.PlayedAt.UTC().Date()
		body = binary.LittleEndian.AppendUint16(body, uint16(year))
		body = append(body, byte(month), byte(day), 0, 0, 0, 0)
	}
	return [][]byte{body}
}

func (s *lobbySession) leaderboard(ctx context.Context, data []byte) [][]byte {
	const header = 24
	if len(data) < header || (len(data)-header)%2 != 0 ||
		binary.LittleEndian.Uint32(data[20:]) != uint32((len(data)-header)/2) ||
		(len(data)-header)/2 > 70 {
		return nil
	}
	scope, anchor := binary.LittleEndian.Uint32(data), binary.LittleEndian.Uint64(data[4:])
	offset, limit := binary.LittleEndian.Uint32(data[12:]), min(binary.LittleEndian.Uint32(data[16:]), 25)
	store := s.services.Rankings
	if store == nil || scope == 0 || scope > 11 {
		return [][]byte{make([]byte, 8)}
	}
	total, standings, err := store.Leaderboard(ctx, scope, anchor, int(offset), int(limit))
	if err != nil {
		slog.WarnContext(ctx, "read leaderboard", "err", err)
		return [][]byte{make([]byte, 8)}
	}
	rows := make([]vc.RecordRow, len(standings))
	for i, standing := range standings {
		row := &rows[i]
		row.PlayerID, row.Scope = standing.Player.ID, scope
		for pos := header; pos < len(data); pos += 2 {
			id := binary.LittleEndian.Uint16(data[pos:])
			typ := uint16(1)
			if id == 0xfffe || (scope == 11 && id >= 18 && id <= 29) {
				typ = 2
			}
			row.Fields = append(row.Fields, vc.RecordField{ID: id, Type: typ})
		}
	}
	s.readRankedRecords(ctx, rows)
	body := binary.LittleEndian.AppendUint32(nil, total)
	body = binary.LittleEndian.AppendUint32(body, uint32(len(rows)))
	for i, row := range rows {
		name := standings[i].Player.Name
		body = append(body, name...)
		body = append(body, 0)
		body = binary.LittleEndian.AppendUint64(body, row.PlayerID)
		for _, field := range row.Fields {
			body = binary.LittleEndian.AppendUint16(body, field.Type)
			body = binary.LittleEndian.AppendUint64(body, field.Value)
		}
	}
	return [][]byte{body}
}
