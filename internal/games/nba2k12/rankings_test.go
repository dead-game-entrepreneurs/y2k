package nba2k12

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
)

func TestRankedResultRequiresCorroboratedOrdinaryFinish(t *testing.T) {
	match := game.RankedMatch{WireID: 0xfedc000000000401, Players: [2]uint64{23, 56}}
	report := func(reporter, winner, loser uint64) []game.MatchReport {
		players := binary.LittleEndian.AppendUint64(nil, match.Players[0])
		players = binary.LittleEndian.AppendUint64(players, match.Players[1])
		var outcome uint32
		if winner == match.Players[0] {
			outcome = math.Float32bits(1)
		}
		floatWords := binary.LittleEndian.AppendUint32(nil, outcome)
		floatWords = binary.LittleEndian.AppendUint32(floatWords, math.Float32bits(1))
		floatWords = binary.LittleEndian.AppendUint32(floatWords, math.Float32bits(1))

		unregister := binary.LittleEndian.AppendUint64(nil, match.WireID)
		unregister = append(unregister, make([]byte, 8)...)
		unregister = append(unregister, outcomeEntry(winner, 2)...)
		unregister = append(unregister, outcomeEntry(loser, 3)...)
		unregister = binary.LittleEndian.AppendUint16(unregister, 0x8005)
		unregister = append(unregister, players...)
		unregister = binary.LittleEndian.AppendUint32(unregister, 1)
		unregister = append(unregister, floatWords...)
		binary.LittleEndian.PutUint32(unregister[12:], uint32(len(unregister)-16))
		unregister = binary.LittleEndian.AppendUint32(unregister, 0)

		complete := binary.LittleEndian.AppendUint32(nil, 3)
		complete = binary.LittleEndian.AppendUint64(complete, match.WireID)
		complete = binary.LittleEndian.AppendUint16(complete, titleID)
		complete = append(complete, players...)
		complete = append(complete, floatWords...)
		return []game.MatchReport{
			{PlayerID: reporter, Kind: game.UnregisterReport, Body: unregister},
			{PlayerID: reporter, Kind: game.CompletionReport, Body: complete},
		}
	}

	first := report(23, 23, 56)
	matched := append(first, report(56, 23, 56)...)
	if result := finishRankedMatch(match, matched); result == nil || result.Winner != 23 || len(result.Deltas) != 2 {
		t.Fatalf("matching finish did not produce standings: %+v", result)
	}
	if result := finishRankedMatch(match, first); result != nil {
		t.Fatalf("one-sided finish produced standings: %+v", result)
	}
	conflict := append(first[:2:2], report(56, 56, 23)...)
	if result := finishRankedMatch(match, conflict); result != nil {
		t.Fatalf("conflicting reports produced standings: %+v", result)
	}
	var aborted [20]byte
	binary.LittleEndian.PutUint64(aborted[:], match.WireID)
	matched[2].Body = aborted[:]
	if result := finishRankedMatch(match, matched); result != nil {
		t.Fatalf("empty unregister report produced standings: %+v", result)
	}
}

func outcomeEntry(player uint64, field uint16) []byte {
	body := binary.LittleEndian.AppendUint16(nil, 0x8003)
	body = binary.LittleEndian.AppendUint64(body, player)
	body = binary.LittleEndian.AppendUint32(body, 1)
	body = binary.LittleEndian.AppendUint32(body, 0)
	body = binary.LittleEndian.AppendUint32(body, 1)
	body = binary.LittleEndian.AppendUint16(body, field)
	body = binary.LittleEndian.AppendUint16(body, 1)
	return binary.LittleEndian.AppendUint64(body, 1)
}
