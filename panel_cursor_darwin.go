package main

import (
	"encoding/binary"
	"io"
	"strconv"
	"time"

	"github.com/pion/webrtc/v4"
)

func allowPanelCursor(q Request, p Panel) bool {
	id, err := strconv.ParseUint(p.ID, 10, 32)
	return q.PanelCursor && q.Transport == "rtc" && q.LowDelay && !p.Primary &&
		p.ID == q.Panel && p.PointWidth > 1 && p.PointHeight > 1 && err == nil && id != 0
}

// The native sampler emits five bytes only for changes and occasional
// refreshes. Never put these behind an encoded video frame in the same pipe.
func (s *Session) readPanelPoints(r io.ReadCloser) {
	defer r.Close()
	var packet [5]byte
	for {
		if _, err := io.ReadFull(r, packet[:]); err != nil {
			return
		}
		v := panelPoint{}
		if packet[0] == 1 {
			v = panelPoint{x: binary.BigEndian.Uint16(packet[1:]), y: binary.BigEndian.Uint16(packet[3:]), shape: 1}
		}
		if s.ctx.Err() != nil {
			return
		}
		latestPoint(s.cursorEvents, v)
	}
}

func (s *Session) followPanelCursor(control *webrtc.DataChannel) {
	var out cursorPublisher
	var points panelTracking
	// The regular path is event driven. A brief fast retry only runs when
	// the newest sample hit the flight budget or awaits native confirmation.
	tick := time.NewTimer(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case points.actual = <-s.cursorEvents:
		case hint := <-s.remoteCursor:
			points.forwarded(hint, time.Now())
		case <-tick.C:
		}
		now := time.Now()
		v := points.point(now)
		s.publishPoint(&out, control, v, now)
		wait := 500 * time.Millisecond
		switch {
		case out.last != v:
			wait = 6 * time.Millisecond
		case now.Before(points.until):
			wait = points.until.Sub(now)
		case out.settle:
			wait = max(time.Millisecond, 32*time.Millisecond-now.Sub(out.sent))
		}
		tick.Reset(wait)
	}
}
