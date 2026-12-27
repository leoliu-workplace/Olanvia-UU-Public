package main

import (
	"strconv"
	"time"
	"unsafe"

	"github.com/pion/webrtc/v4"
)

// The reverse pointer is display-only. It never enters the input handler,
// grants control, sends a window handle or reveals positions on another display.
type desktopCursorInfo struct {
	size, flags uint32
	handle      uintptr
	x, y        int32
}

var queryDesktopCursor = user32.NewProc("GetCursorInfo")
var monitorFromCursor = user32.NewProc("MonitorFromPoint")

func readDesktopCursor() (desktopCursorInfo, bool) {
	var info desktopCursorInfo
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := queryDesktopCursor.Call(uintptr(unsafe.Pointer(&info)))
	return info, ok != 0
}

func allowPanelCursor(q Request, p Panel) bool {
	if !q.PanelCursor || q.Transport != "rtc" || !q.LowDelay || p.Primary ||
		p.Width < 2 || p.Height < 2 || q.Panel != p.ID {
		return false
	}
	id, err := strconv.ParseUint(p.ID, 10, 64)
	if err != nil || id == 0 {
		return false
	}
	_, ok := readDesktopCursor()
	return ok
}

func pointInPanel(p Panel, info desktopCursorInfo, shapes map[uintptr]byte) panelPoint {
	x, y := int(info.x)-p.Left, int(info.y)-p.Top
	if info.flags != 1 || info.handle == 0 || p.Primary || p.Width < 2 || p.Height < 2 ||
		x < 0 || y < 0 || x >= p.Width || y >= p.Height {
		return panelPoint{}
	}
	shape := shapes[info.handle]
	if shape == 0 {
		shape = 1
	}
	unit := func(pos, size int) uint16 { return uint16((pos*65535 + (size-1)/2) / (size - 1)) }
	return panelPoint{unit(x, p.Width), unit(y, p.Height), shape}
}

func panelSampler(p Panel) func() panelPoint {
	// Shared system resources. Unknown application-specific cursors use the arrow.
	shapes := make(map[uintptr]byte)
	load := user32.NewProc("LoadCursorW")
	for i, id := range []uintptr{32512, 32513, 32515, 32644, 32645, 32642, 32643, 32646, 32649, 32648, 32514, 32650} {
		if h, _, _ := load.Call(0, id); h != 0 {
			shapes[h] = byte(i + 1)
		}
	}
	expected, _ := strconv.ParseUint(p.ID, 10, 64)
	return func() panelPoint {
		c, ok := readDesktopCursor()
		if !ok {
			return panelPoint{}
		}
		v := pointInPanel(p, c, shapes)
		if v.shape != 0 {
			// POINT is passed by value on Windows x64/arm64. Recheck the
			// monitor identity while the display topology is changing.
			pt := uint64(uint32(c.x)) | uint64(uint32(c.y))<<32
			h, _, _ := monitorFromCursor.Call(uintptr(pt), 0)
			if h == 0 || uint64(h) != expected {
				return panelPoint{}
			}
		}
		return v
	}
}

func (s *Session) followPanelCursor(control *webrtc.DataChannel) {
	sample := panelSampler(s.panel)
	var out cursorPublisher
	// Faster updates while the mouse moves. Avoid high-frequency polling when
	// it has stayed still or is on another monitor for an extended period.
	interval := 4 * time.Millisecond
	t := time.NewTicker(interval)
	defer t.Stop()
	lastMotion := time.Now()
	var observed panelPoint
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			now := time.Now()
			point := sample()
			if point != observed {
				lastMotion, observed = now, point
			}
			next := 4 * time.Millisecond
			if now.Sub(lastMotion) > 600*time.Millisecond {
				next = 8 * time.Millisecond
			}
			if next != interval {
				t.Reset(next)
				interval = next
			}
			s.publishPoint(&out, control, point, now)
		}
	}
}
