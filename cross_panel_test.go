package main

import (
	"context"
	"encoding/binary"
	"testing"
)

func TestCrossPanelGeometry(t *testing.T) {
	main := Panel{ID: "primary", Width: 1920, Height: 1080, Primary: true}
	side := Panel{ID: "tablet", Width: 2360, Height: 1640, PointWidth: 1180, PointHeight: 820, Left: 1920}
	pair := []Panel{side, main}
	if got := neighboringScreen(pair, main, side.ID); got == nil || *got != side {
		t.Fatal("HiDPI side missing")
	}
	w, h := logicalSize(side)
	if w != 1180 || h != 820 {
		t.Fatal("used retina pixels as desktop coordinates")
	}
	left := side
	left.Left = -1180
	if neighboringScreen([]Panel{main, left}, main, left.ID) == nil {
		t.Fatal("left extension missing")
	}
	for _, x := range []struct{ left, top int }{{-2360, 0}, {1919, 0}, {1921, 0}, {1920, 1080}, {1920, -820}} {
		bad := side
		bad.Left, bad.Top = x.left, x.top
		if neighboringScreen([]Panel{main, bad}, main, bad.ID) != nil {
			t.Fatalf("not adjacent %+v", bad)
		}
	}
	if neighboringScreen(pair, main, main.ID) != nil || neighboringScreen(pair, side, main.ID) != nil ||
		neighboringScreen(pair, main, "other") != nil || neighboringScreen(append(pair, side), main, side.ID) != nil {
		t.Fatal("ambiguous or incorrect desktop accepted")
	}
}

func TestDisplaySizeBounds(t *testing.T) {
	for _, s := range []displaySize{{2360, 1640}, {1640, 2360}, {2868, 1320}, {1320, 2868}, {2560, 1440}, {1920, 1080}} {
		if !s.valid() || preferredDisplaySize(&s) != s {
			t.Fatalf("valid mode refused %v", s)
		}
	}
	for _, s := range []displaySize{{0, 0}, {-4, 1080}, {2362, 1640}, {4096, 1080}, {3072, 1080}, {2400, 2400}} {
		if s.valid() || preferredDisplaySize(&s) != preferredDisplaySize(nil) {
			t.Fatalf("invalid mode accepted %v", s)
		}
	}
	for _, c := range []struct {
		p    Panel
		want int
	}{
		{Panel{Width: 1320, Height: 2868}, 2160},
		{Panel{Width: 1640, Height: 2360}, 1556},
		{Panel{Width: 1320, Height: 2868, Primary: true}, 1080},
		{Panel{Width: 2360, Height: 1640}, 1080},
		{Panel{Width: 944, Height: 656}, 656},
	} {
		if got := streamHeight(c.p, 1080); got != c.want {
			t.Errorf("bad stream bound %v: %d", c.p, got)
		}
	}
}

func TestCrossPanelWire(t *testing.T) {
	var events []Event
	s := &Session{ctx: context.Background(), opt: Request{InputVersion: 1}, control: func(e Event) { events = append(events, e) }}
	var b [moveSize]byte
	b[0] = sideMoveTag
	binary.BigEndian.PutUint32(b[1:], 2)
	binary.BigEndian.PutUint32(b[5:], 1)
	binary.BigEndian.PutUint16(b[9:], 32768)
	binary.BigEndian.PutUint16(b[11:], 65535)
	send := func(data []byte, ordered bool) { s.receiveChannel(data, func([]byte) {}, ordered) }
	send(b[:], false)
	send([]byte(`{"t":"button","side":true,"seq":1,"down":true}`), true)
	if len(events) != 0 || s.motion.future.Seq != 0 {
		t.Fatal("side must be negotiated before use")
	}
	s.cross = &Panel{ID: "tablet"}
	s.opt.View = true
	send(b[:], false)
	send([]byte(`{"t":"button","side":true,"seq":1,"down":true}`), true)
	s.opt.View = false
	send([]byte(`{"t":"move","side":true,"seq":1,"x":1.1}`), true)
	send([]byte(`{"t":"key","side":true,"seq":1,"code":"KeyX","down":true}`), true)
	send([]byte(`{"t":"button","side":true,"down":true}`), true)
	if len(events) != 0 {
		t.Fatal("view-only or malformed event entered the controller")
	}
	send(b[:], false)
	if len(events) != 0 {
		t.Fatal("motion overtook the button")
	}
	send([]byte(`{"t":"button","seq":1,"down":true,"x":1,"y":0.52}`), true)
	send([]byte(`{"t":"button","seq":3,"side":true,"down":false,"x":0.55,"y":0.7}`), true)
	send(b[:], true)
	if len(events) != 3 || !events[0].Down || events[0].Side || events[1].T != "move" ||
		!events[1].Side || events[1].X <= 0.5 || events[1].Y != 1 || !events[2].Side || events[2].Down {
		t.Fatalf("wrong cross-display drag sequence: %+v", events)
	}
}
