package main

import (
	"encoding/binary"
	"time"

	"github.com/pion/webrtc/v4"
)

type panelPoint struct {
	x, y  uint16
	shape uint8
}

// One producer per channel. Neither a slow viewer nor the input writer
// should ever wait for a point that has already been superseded.
func latestPoint(ch chan panelPoint, v panelPoint) {
	select {
	case ch <- v:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- v:
	default:
	}
}

// A validated cross-screen event was just handed to the native controller.
// Only the matching, already authorized display viewer may get its position.
// The main desktop, clicks, keys and arbitrary IDs are never forwarded.
func (s *Session) mirrorCrossPoint(ev Event) {
	if s.cross == nil || s.cross.Primary || !s.panel.Primary || s.opt.View ||
		s.opt.InputVersion != 1 || (ev.T != "move" && ev.T != "button") ||
		!(ev.X >= 0 && ev.X <= 1 && ev.Y >= 0 && ev.Y <= 1) || !state.TryLock() {
		return
	}
	defer state.Unlock()
	if state.active[s.id] != s || state.paused {
		return
	}
	point := panelPoint{}
	if ev.Side {
		point = panelPoint{uint16(ev.X*65535 + 0.5), uint16(ev.Y*65535 + 0.5), 1}
	}
	for _, peer := range state.active {
		if peer != s && peer.panel == *s.cross && peer.opt.View && peer.opt.PanelCursor && peer.remoteCursor != nil {
			latestPoint(peer.remoteCursor, point)
		}
	}
}

// Only bridge the few milliseconds before the OS samples the applied move.
// If a window warps the pointer or local input takes over, native state wins.
type panelTracking struct {
	actual, recent panelPoint
	until          time.Time
}

func (p *panelTracking) forwarded(v panelPoint, now time.Time) {
	p.recent, p.until = v, now.Add(16*time.Millisecond)
}
func (p *panelTracking) point(now time.Time) panelPoint {
	if now.Before(p.until) {
		return p.recent
	}
	return p.actual
}

// A single repair should still arrive within one 60 Hz refresh on a
// healthy link. The per-channel byte budget still governs all repeats.
const cursorRepair = 12 * time.Millisecond

type cursorPublisher struct {
	last   panelPoint
	seq    uint32
	sent   time.Time
	settle bool
}

// Never queue motion. Resample on the next tick, repeat the last change once
// to repair an isolated loss and refresh a stationary visible pointer at 2 Hz.
func (c *cursorPublisher) publish(now time.Time, v panelPoint, write func([]byte) bool) {
	changed := c.last != v
	if !changed {
		if c.settle {
			if now.Sub(c.sent) < cursorRepair {
				return
			}
		} else if v.shape == 0 || now.Sub(c.sent) < 500*time.Millisecond {
			return
		}
	}
	var b [10]byte
	b[0], b[1] = 0x50, v.shape
	binary.BigEndian.PutUint32(b[2:], c.seq+1)
	binary.BigEndian.PutUint16(b[6:], v.x)
	binary.BigEndian.PutUint16(b[8:], v.y)
	if write(b[:]) {
		c.last, c.sent, c.settle = v, now, changed
		c.seq++
	}
}

func (s *Session) publishPoint(out *cursorPublisher, control *webrtc.DataChannel, sample panelPoint, now time.Time) {
	out.publish(now, sample, func(b []byte) bool {
		if s.ctx.Err() != nil {
			return false
		}
		dc := s.cursorLink.Load()
		elapsed := now.Sub(out.sent)
		if dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen {
			inflight := dc.BufferedAmount()
			if cursorBudget(false, inflight, elapsed) {
				return dc.Send(b) == nil
			}
			// The unordered channel can stay open with a full send buffer.
			// Rescue only the newest position, never queue a track of old points.
			if !cursorRescue(inflight, elapsed) {
				return false
			}
		}
		return control.ReadyState() == webrtc.DataChannelStateOpen &&
			cursorBudget(true, control.BufferedAmount(), elapsed) && control.Send(b) == nil
	})
}

func cursorRescue(bytes uint64, elapsed time.Duration) bool {
	return bytes >= 480 && elapsed >= 64*time.Millisecond
}

// Pion counts bytes in flight until the receiver's SACK. Requiring zero
// stalls a single small datagram behind the delayed-ACK timer. Back off
// progressively on a long RTT, with a hard bound on outstanding cursor data.
func cursorBudget(ordered bool, bytes uint64, elapsed time.Duration) bool {
	switch {
	case ordered:
		return bytes < 40 && elapsed >= 28*time.Millisecond
	case bytes >= 480:
		return false
	case bytes >= 240:
		return elapsed >= 25*time.Millisecond
	case bytes >= 80:
		return elapsed >= 12*time.Millisecond
	default:
		return true
	}
}
