package main

import (
	"encoding/binary"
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

type panelPoint struct {
	x, y  uint16
	shape uint8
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
			if now.Sub(c.sent) < 32*time.Millisecond {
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

func (s *Session) followPanelCursor(control *webrtc.DataChannel) {
	sample := panelSampler(s.panel)
	var out cursorPublisher
	t := time.NewTicker(7 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			now := time.Now()
			out.publish(now, sample(), func(b []byte) bool {
				if s.ctx.Err() != nil {
					return false
				}
				dc := s.cursorLink.Load()
				ordered := dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen
				if ordered {
					dc = control
				}
				return dc.ReadyState() == webrtc.DataChannelStateOpen &&
					cursorBudget(ordered, dc.BufferedAmount(), now.Sub(out.sent)) && dc.Send(b) == nil
			})
		}
	}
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
