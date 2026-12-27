package main

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestPanelPointerBoundsAndVisibility(t *testing.T) {
	p := Panel{ID: "144", Left: -2360, Top: -144, Width: 2360, Height: 1640}
	c := desktopCursorInfo{flags: 1, handle: 42, x: -2360, y: -144}
	shapes := map[uintptr]byte{42: 8}
	if v := pointInPanel(p, c, shapes); v != (panelPoint{0, 0, 8}) {
		t.Fatal(v)
	}
	c.x, c.y, c.handle = -1, 1495, 43
	if v := pointInPanel(p, c, shapes); v != (panelPoint{65535, 65535, 1}) {
		t.Fatal(v)
	}
	for _, xy := range [][2]int32{{-2361, 0}, {0, 0}, {-17, -145}, {-17, 1496}} {
		c.x, c.y = xy[0], xy[1]
		if v := pointInPanel(p, c, shapes); v != (panelPoint{}) {
			t.Fatal("outside panel", v)
		}
	}
	c.x, c.y = -1300, 8
	for _, flags := range []uint32{0, 2, 3} {
		c.flags = flags
		if pointInPanel(p, c, shapes) != (panelPoint{}) {
			t.Fatal("hidden", flags)
		}
	}
	p.Primary = true
	c.flags = 1
	if pointInPanel(p, c, shapes) != (panelPoint{}) {
		t.Fatal("primary")
	}
}

func TestPanelPointerLatestOnly(t *testing.T) {
	var c cursorPublisher
	var wire [][]byte
	now := time.Now()
	send := func(ms int, p panelPoint, congested bool) {
		c.publish(now.Add(time.Duration(ms)*time.Millisecond), p, func(b []byte) bool {
			if congested {
				return false
			}
			wire = append(wire, append([]byte{}, b...))
			return true
		})
	}
	hide := panelPoint{}
	a, b := panelPoint{42, 450, 2}, panelPoint{321, 17000, 5}
	send(0, hide, false)
	send(1, a, false)
	for ms := 2; ms < 40; ms++ {
		send(ms, panelPoint{uint16(ms), 100, 4}, true)
	}
	send(40, b, false)
	send(60, b, false)
	send(72, b, false)
	send(500, b, false)
	send(600, b, false)
	send(601, hide, false)
	send(650, hide, false)
	send(1800, hide, false)
	if len(wire) != 6 {
		t.Fatalf("got %d packets", len(wire))
	}
	for i, v := range []panelPoint{a, b, b, b, hide, hide} {
		p := wire[i]
		if len(p) != 10 || p[0] != 0x50 || p[1] != v.shape || binary.BigEndian.Uint32(p[2:]) != uint32(i+1) ||
			binary.BigEndian.Uint16(p[6:]) != v.x || binary.BigEndian.Uint16(p[8:]) != v.y {
			t.Fatal(i, p)
		}
	}
}

func TestPanelPointerNegotiation(t *testing.T) {
	p := Panel{ID: "123", Width: 2360, Height: 1640}
	q := Request{Panel: "123", PanelCursor: true, View: true, Transport: "rtc", LowDelay: true}
	for i := 0; i < 5; i++ {
		x, y := q, p
		switch i {
		case 0:
			x.Transport = "ws"
		case 1:
			x.LowDelay = false
		case 2:
			x.PanelCursor = false
		case 3:
			y.Primary = true
		case 4:
			x.Panel = "1234"
		}
		if allowPanelCursor(x, y) {
			t.Fatal(i)
		}
	}
}

func TestCursorFlightBudget(t *testing.T) {
	for _, c := range []struct {
		ordered bool
		pending uint64
		ms      int
		want    bool
	}{
		{false, 10, 7, true}, {false, 80, 7, false}, {false, 80, 14, true},
		{false, 250, 14, false}, {false, 250, 28, true}, {false, 480, 200, false},
		{true, 0, 14, false}, {true, 10, 29, true}, {true, 40, 100, false},
	} {
		if cursorBudget(c.ordered, c.pending, time.Duration(c.ms)*time.Millisecond) != c.want {
			t.Fatal(c)
		}
	}
}
