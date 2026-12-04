package nba2k12

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/bits"
	"os"
	"path/filepath"
	"time"
)

const (
	// Input records begin with a byte whose bits 4-0 hold the frame's RNG
	// sync marker (0x0012f988, checked by 0x0012fdc0).
	markerMask = 0x1f
	// A new input stream after this long without one is a new match.
	matchGap = 10 * time.Second
	// After a mismatch, this many consecutive agreeing frames count as the
	// markers agreeing again.
	syncRecovery = 64
	// Frames kept for pairing the two players' markers.
	syncWindow = 512
	// Compared frames between periodic summaries (about 30 s at 30 Hz).
	syncReport = 900
)

// syncTracker follows both players' sync markers through one relayed match.
// Both clients number lockstep frames the same way, so a frame's two markers
// should be equal whenever both are nonzero.
type syncTracker struct {
	log     *slog.Logger
	players [2]uint64
	start   time.Time
	last    time.Time

	frames  [2]int // first frame of the newest datagram from each side
	markers map[int][2]int8
	newest  int

	compared, mismatched int
	first, latest        int // mismatch frames, or -1
	streak               int
	recovered            int // times markers agreed again after mismatches
	reportCompared       int
	reportMismatched     int

	framesFile    *os.File
	framesOut     *bufio.Writer
	datagramsFile *os.File
	datagramsOut  *bufio.Writer
}

func newSyncTracker(log *slog.Logger, dir string, players [2]uint64, now time.Time) *syncTracker {
	t := &syncTracker{
		log: log, players: players, start: now, last: now,
		frames: [2]int{-1, -1}, markers: make(map[int][2]int8), first: -1, latest: -1,
	}
	log.Info("relay match started", "players", players[:])
	if dir == "" {
		return t
	}
	base := filepath.Join(dir, fmt.Sprintf("relay-%s-%d-%d", now.UTC().Format("20060102-150405"), players[0], players[1]))
	var err error
	if t.framesFile, err = os.OpenFile(base+"-frames.csv", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		t.framesOut = bufio.NewWriter(t.framesFile)
		fmt.Fprintf(t.framesOut, "frame,marker_%d,marker_%d,checked,match\n", players[0], players[1])
	} else {
		log.Warn("relay capture", "err", err)
	}
	if t.datagramsFile, err = os.OpenFile(base+"-datagrams.ndjson", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		t.datagramsOut = bufio.NewWriter(t.datagramsFile)
	} else {
		log.Warn("relay capture", "err", err)
	}
	return t
}

// unwrap turns a seven-bit frame number into a full frame number near the
// side's previous one.
func (t *syncTracker) unwrap(side, low int) int {
	base := t.frames[side]
	if base < 0 {
		return low
	}
	frame := base&^0x7f | low
	switch {
	case frame < base-64:
		frame += 128
	case frame >= base+64:
		frame -= 128
	}
	return frame
}

// observe parses a kind 4 input datagram the way 0x00130738 does, records each
// frame's marker and returns the offsets of the marker bytes. A payload of one
// byte after the kind is a resend request and has no records.
func (t *syncTracker) observe(side int, data []byte, now time.Time) []int {
	t.last = now
	body := data[datagramHeaderSize+1:]
	if len(body) < 2 {
		return nil
	}
	frame := t.unwrap(side, int(body[0]&0x7f))
	t.frames[side] = frame
	var offsets []int
	for offset := 1; offset+1 < len(body); {
		head, pads := body[offset], bits.OnesCount8(body[offset+1])
		size := 5 + 6*max(1, pads)
		if head&0x20 != 0 {
			size++
		}
		if offset+size > len(body) {
			break
		}
		// Repeated frames from one record store marker zero (0x00130738).
		t.record(side, frame, int8(head&markerMask))
		offsets = append(offsets, datagramHeaderSize+1+offset)
		frame += int(head>>6) + 1
		offset += size
	}
	return offsets
}

func (t *syncTracker) record(side, frame int, marker int8) {
	pair, seen := t.markers[frame]
	if !seen {
		pair = [2]int8{-1, -1}
		if frame < t.newest-syncWindow {
			return
		}
	}
	if pair[side] >= 0 {
		return // datagrams repeat the last eight frames
	}
	pair[side] = marker
	t.markers[frame] = pair
	if frame > t.newest {
		t.newest = frame
		for old := range t.markers {
			if old < frame-syncWindow {
				delete(t.markers, old)
			}
		}
	}
	if pair[0] >= 0 && pair[1] >= 0 {
		t.compare(frame, pair)
	}
}

func (t *syncTracker) compare(frame int, pair [2]int8) {
	checked := pair[0] != 0 && pair[1] != 0
	agree := pair[0] == pair[1]
	if t.framesOut != nil {
		fmt.Fprintf(t.framesOut, "%d,%d,%d,%t,%t\n", frame, pair[0], pair[1], checked, agree)
	}
	if !checked {
		return
	}
	t.compared++
	t.reportCompared++
	if !agree {
		t.mismatched++
		t.reportMismatched++
		if t.first < 0 {
			t.first = frame
			t.log.Warn("relay desync", "players", t.players[:], "frame", frame,
				"markers", []int8{pair[0], pair[1]}, "elapsed", time.Since(t.start).Round(time.Second).String())
		}
		t.latest = frame
		t.streak = 0
	} else {
		t.streak++
		if t.latest >= 0 && t.streak == syncRecovery {
			t.recovered++
			t.log.Info("relay sync markers agree again", "players", t.players[:], "frame", frame,
				"since_mismatch", frame-t.latest)
		}
	}
	if t.reportCompared >= syncReport {
		t.log.Info("relay sync", "players", t.players[:], "frame", frame, "compared", t.reportCompared,
			"mismatched", t.reportMismatched, "total_mismatched", t.mismatched)
		t.reportCompared, t.reportMismatched = 0, 0
	}
}

func (t *syncTracker) capture(player uint64, data []byte, now time.Time) {
	if t.datagramsOut == nil {
		return
	}
	line, _ := json.Marshal(struct {
		T    int64  `json:"t_ms"`
		From uint64 `json:"from"`
		Data string `json:"data"`
	}{now.Sub(t.start).Milliseconds(), player, hex.EncodeToString(data)})
	t.datagramsOut.Write(append(line, '\n'))
}

func (t *syncTracker) finish(log *slog.Logger, reason string) {
	log.Info("relay match ended", "players", t.players[:], "reason", reason,
		"duration", t.last.Sub(t.start).Round(time.Second).String(), "last_frame", t.newest,
		"compared", t.compared, "mismatched", t.mismatched, "first_mismatch", t.first,
		"last_mismatch", t.latest, "recovered", t.recovered)
	for _, f := range []struct {
		out  *bufio.Writer
		file *os.File
	}{{t.framesOut, t.framesFile}, {t.datagramsOut, t.datagramsFile}} {
		if f.out != nil {
			f.out.Flush()
			f.file.Close()
		}
	}
}
