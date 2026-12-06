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
	"strings"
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
	// Frames before the first mismatch that the desync report shows.
	desyncContext = 24
	// One side sending input while the other has sent none for this long is
	// logged as a stall.
	stallLog = 3 * time.Second
)

// frameRecord is one side's decoded input record for a lockstep frame. See
// the input record table in docs/games/nba2k12/lockstep.md.
type frameRecord struct {
	seen   bool
	marker int8
	state  byte   // byte 2: high byte of the 0x00305188 game-state word
	flags  uint16 // bytes 3-4: flag bits from 0x0096ee34
	pads   string // hex of the active pads, six bytes each
	timing int    // trailing average wait byte, or -1
}

func (r frameRecord) String() string {
	if !r.seen {
		return "-"
	}
	s := fmt.Sprintf("m%d s%02x f%04x p%s", r.marker, r.state, r.flags, r.pads)
	if r.timing >= 0 {
		s += fmt.Sprintf(" t%d", r.timing)
	}
	return s
}

// syncTracker follows both players' sync markers through one relayed match.
// Both clients number lockstep frames the same way, so a frame's two markers
// should be equal whenever both are nonzero.
type syncTracker struct {
	log     *slog.Logger
	players [2]uint64
	start   time.Time
	last    time.Time

	frames  [2]int // first frame of the newest datagram from each side
	markers map[int][2]frameRecord
	newest  int

	// Stall statistics since the last periodic report.
	lastInput [2]time.Time
	maxGap    [2]time.Duration
	stalled   [2]bool // a stall of that side has been logged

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
		frames: [2]int{-1, -1}, markers: make(map[int][2]frameRecord), first: -1, latest: -1,
	}
	log.Info("relay match started", "players", players[:])
	if dir == "" {
		return t
	}
	base := filepath.Join(dir, fmt.Sprintf("relay-%s-%d-%d", now.UTC().Format("20060102-150405"), players[0], players[1]))
	var err error
	if t.framesFile, err = os.OpenFile(base+"-frames.csv", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		t.framesOut = bufio.NewWriter(t.framesFile)
		a, b := players[0], players[1]
		fmt.Fprintf(t.framesOut, "frame,marker_%d,marker_%d,checked,match,state_%d,state_%d,flags_%d,flags_%d,pads_%d,pads_%d,timing_%d,timing_%d\n",
			a, b, a, b, a, b, a, b, a, b)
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
// side's previous one. A match begins with frames numbered from minus the
// input delay (0x0012f988 fills frames 0 to ee08 before frame 0 runs), so the
// first number seen counts as negative when its seven bits are 64 or more.
func (t *syncTracker) unwrap(side, low int) int {
	base := t.frames[side]
	if base < 0 {
		if other := t.frames[1-side]; other >= 0 {
			base = other
		} else if low >= 64 {
			return low - 128
		} else {
			return low
		}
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
	if last := t.lastInput[side]; !last.IsZero() && now.Sub(last) > t.maxGap[side] {
		t.maxGap[side] = now.Sub(last)
	}
	if t.stalled[side] {
		t.stalled[side] = false
		t.log.Info("relay input resumed", "players", t.players[:], "player", t.players[side],
			"after", now.Sub(t.lastInput[side]).Round(time.Millisecond).String())
	}
	t.lastInput[side] = now
	if other := 1 - side; !t.stalled[other] && !t.lastInput[other].IsZero() && now.Sub(t.lastInput[other]) > stallLog {
		t.stalled[other] = true
		t.log.Warn("relay input stalled", "players", t.players[:], "player", t.players[other],
			"last_frame", t.frames[other], "other_frame", t.frames[side],
			"silent", now.Sub(t.lastInput[other]).Round(time.Millisecond).String())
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
		rec := frameRecord{
			seen:   true,
			marker: int8(head & markerMask),
			state:  body[offset+2],
			flags:  uint16(body[offset+3])<<8 | uint16(body[offset+4]),
			pads:   hex.EncodeToString(body[offset+5 : offset+5+6*max(1, pads)]),
			timing: -1,
		}
		if head&0x20 != 0 {
			rec.timing = int(body[offset+size-1])
		}
		// Repeated frames from one record store marker zero (0x00130738).
		for k := 0; k <= int(head>>6); k++ {
			if k == 1 {
				rec.marker, rec.timing = 0, -1
			}
			t.record(side, frame+k, rec)
		}
		offsets = append(offsets, datagramHeaderSize+1+offset)
		frame += int(head>>6) + 1
		offset += size
	}
	return offsets
}

func (t *syncTracker) record(side, frame int, rec frameRecord) {
	pair, seen := t.markers[frame]
	if !seen && frame < t.newest-syncWindow {
		return
	}
	if pair[side].seen {
		return // datagrams repeat the last eight frames
	}
	pair[side] = rec
	t.markers[frame] = pair
	if frame > t.newest {
		t.newest = frame
		for old := range t.markers {
			if old < frame-syncWindow {
				delete(t.markers, old)
			}
		}
	}
	if pair[0].seen && pair[1].seen {
		t.compare(frame, pair)
	}
}

func (t *syncTracker) compare(frame int, pair [2]frameRecord) {
	checked := pair[0].marker != 0 && pair[1].marker != 0
	agree := pair[0].marker == pair[1].marker
	if t.framesOut != nil {
		fmt.Fprintf(t.framesOut, "%d,%d,%d,%t,%t,%d,%d,%04x,%04x,%s,%s,%d,%d\n", frame, pair[0].marker, pair[1].marker,
			checked, agree, pair[0].state, pair[1].state, pair[0].flags, pair[1].flags, pair[0].pads, pair[1].pads,
			pair[0].timing, pair[1].timing)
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
				"markers", []int8{pair[0].marker, pair[1].marker}, "elapsed", time.Since(t.start).Round(time.Second).String())
			t.log.Warn("relay desync detail", "players", t.players[:], "frame", frame, "frames", t.context(frame))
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
			"mismatched", t.reportMismatched, "total_mismatched", t.mismatched,
			"lead", t.frames[0]-t.frames[1],
			"max_gap_ms", []int64{t.maxGap[0].Milliseconds(), t.maxGap[1].Milliseconds()})
		t.reportCompared, t.reportMismatched = 0, 0
		t.maxGap = [2]time.Duration{}
	}
}

// context lists both sides' records for the frames leading up to frame, one
// "frame: side0 | side1" entry per frame.
func (t *syncTracker) context(frame int) string {
	var lines []string
	for f := frame - desyncContext; f <= frame; f++ {
		pair, ok := t.markers[f]
		if !ok {
			continue
		}
		lines = append(lines, fmt.Sprintf("%d: %s | %s", f, pair[0], pair[1]))
	}
	return strings.Join(lines, "; ")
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
	// The side whose input stopped first, and how long before the other.
	stopped, by := uint64(0), time.Duration(0)
	if !t.lastInput[0].IsZero() && !t.lastInput[1].IsZero() {
		first := 0
		if t.lastInput[1].Before(t.lastInput[0]) {
			first = 1
		}
		stopped, by = t.players[first], t.lastInput[1-first].Sub(t.lastInput[first])
	}
	log.Info("relay match ended", "players", t.players[:], "reason", reason,
		"duration", t.last.Sub(t.start).Round(time.Second).String(), "last_frame", t.newest,
		"compared", t.compared, "mismatched", t.mismatched, "first_mismatch", t.first,
		"last_mismatch", t.latest, "recovered", t.recovered,
		"stopped_first", stopped, "stopped_first_by", by.Round(time.Millisecond).String())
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
