package main

import (
	"encoding/json"
	"sort"
	"sync"
	"time"
)

// Nothing here stores images or input. Readback is restricted to the local
// authenticated origin and is discarded with the live session.
type viewerMeters struct {
	Full                                                bool
	Played, Decoded, Width, Height                      int
	RTT, ICE, Buffer, Decode, Present, Tail, ClockError int
	Callback95                                          int
	LossBP, Freeze, RateKbps, Matches, Resize           int
}

func (m viewerMeters) valid() bool {
	return m.Played >= -1 && m.Played <= 300 && m.Decoded >= -1 && m.Decoded <= 300 &&
		m.Width > 0 && m.Width <= 8192 && m.Height > 0 && m.Height <= 8192 &&
		m.RTT >= -1 && m.RTT <= 60000 && m.ICE >= -1 && m.ICE <= 60000 &&
		m.Buffer >= -1 && m.Buffer <= 60000 && m.Decode >= -1 && m.Decode <= 60000 &&
		m.Present >= -1 && m.Present <= 60000 && m.Tail >= -1 && m.Tail <= 60000 &&
		m.Callback95 >= -1 && m.Callback95 <= 2400 &&
		m.ClockError >= -1 && m.ClockError <= 60000 && m.LossBP >= -1 && m.LossBP <= 10000 &&
		m.Freeze >= -1 && m.Freeze <= 10000 && m.RateKbps >= -1 && m.RateKbps <= 500000 &&
		m.Matches >= 0 && m.Matches <= 600 && m.Resize >= 0 && m.Resize <= 10000
}

type frameTiming struct {
	epoch                  time.Time
	mu                     sync.Mutex
	viewer                 viewerMeters
	received, lastStamp    time.Time
	source, encode         []uint32
	stamps                 [][3]int64
	lastSource, lastEncode uint32
	// Owned solely by the capture goroutine, for the frame currently in send().
	nativeAge, nativeEncode uint32
}

func (t *frameTiming) ping(data []byte, now time.Time) []byte {
	var ping struct {
		T      string        `json:"t"`
		Time   float64       `json:"time"`
		Bench  bool          `json:"bench,omitempty"`
		Meters *viewerMeters `json:"meters,omitempty"`
		Clock  int64         `json:"clock"`
	}
	if json.Unmarshal(data, &ping) != nil || ping.Time < 0 {
		return data
	}
	if m := ping.Meters; m != nil && m.valid() {
		t.mu.Lock()
		if t.received.IsZero() || now.Sub(t.received) >= 400*time.Millisecond {
			t.viewer, t.received = *m, now
		}
		t.mu.Unlock()
	}
	ping.Meters = nil
	ping.Clock = now.Sub(t.epoch).Microseconds()
	b, _ := json.Marshal(ping)
	return b
}

func (t *frameTiming) picture(now time.Time, marker uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	work := int64(-1)
	if t.nativeEncode > 0 {
		work = int64(t.nativeEncode) + int64(t.nativeAge)
		if len(t.source) < 180 {
			t.source = append(t.source, t.nativeAge)
			t.encode = append(t.encode, t.nativeEncode)
		}
	}
	if marker != 0 && len(t.stamps) < 12 && (t.lastStamp.IsZero() || now.Sub(t.lastStamp) >= 98*time.Millisecond) {
		t.lastStamp = now
		// RTP timestamp, session-local time before packetization, native work
		// microseconds. Unknown source work must not be interpreted as zero.
		t.stamps = append(t.stamps, [3]int64{int64(uint32(marker >> 16)), now.Sub(t.epoch).Microseconds(), work})
	}
}

func (t *frameTiming) report(stats map[string]any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := len(t.source); n != 0 {
		sort.Slice(t.source, func(i, j int) bool { return t.source[i] < t.source[j] })
		sort.Slice(t.encode, func(i, j int) bool { return t.encode[i] < t.encode[j] })
		k := (n*95+99)/100 - 1
		t.lastSource, t.lastEncode = t.source[k], t.encode[k]
		stats["sourceUs"], stats["encodeUs"] = t.source[(n-1)/2], t.encode[(n-1)/2]
		stats["source95"], stats["encode95"], stats["workFrames"] = t.lastSource, t.lastEncode, n
		t.source, t.encode = t.source[:0], t.encode[:0]
	} else {
		t.lastSource, t.lastEncode = 0, 0
	}
	if len(t.stamps) > 0 {
		stats["marks"] = t.stamps
		t.stamps = nil // ownership passes to JSON serialization outside the lock
	}
}

type liveTiming struct {
	Video                       string
	Path                        string
	Extended, View, PanelCursor bool
	Source95, Encode95          uint32
	AgeMs                       int64
	Meters                      viewerMeters
}

func liveTimings() []liveTiming {
	state.Lock()
	defer state.Unlock()
	rows := make([]liveTiming, 0, len(state.active))
	for _, s := range state.active {
		t := s.timing
		if t == nil {
			continue
		}
		path, _ := s.route.Load().(string)
		row := liveTiming{Video: s.getEncoder(), Path: path, Extended: !s.panel.Primary,
			View: s.opt.View, PanelCursor: s.opt.PanelCursor, AgeMs: -1}
		t.mu.Lock()
		row.Source95, row.Encode95 = t.lastSource, t.lastEncode
		if !t.received.IsZero() {
			row.AgeMs = time.Since(t.received).Milliseconds()
			if row.AgeMs <= 3500 {
				row.Meters = t.viewer
			}
		}
		t.mu.Unlock()
		rows = append(rows, row)
	}
	return rows
}
