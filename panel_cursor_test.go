package main

import (
	"testing"
	"time"
)

func TestCrossPanelPointerPrivacy(t *testing.T) {
	original, paused := state.active, state.paused
	defer func() { state.active, state.paused = original, paused }()
	main := Panel{ID: "a", Primary: true, Width: 1920, Height: 1080}
	side := Panel{ID: "b", Left: 1920, Width: 2360, Height: 1640, PointWidth: 1180, PointHeight: 820}
	driver := &Session{id: "control", opt: Request{InputVersion: 1}, panel: main, cross: &side}
	newPeer := func(p Panel) *Session {
		return &Session{panel: p, opt: Request{PanelCursor: true, View: true}, remoteCursor: make(chan panelPoint, 1)}
	}
	mirror, other, busy := newPeer(side), newPeer(main), newPeer(side)
	busy.opt.View = false
	state.paused = false
	state.active = map[string]*Session{driver.id: driver, "mirror": mirror, "other": other, "busy": busy}
	driver.mirrorCrossPoint(Event{T: "key", Code: "KeyA", Side: true})
	driver.mirrorCrossPoint(Event{T: "move", Side: true, X: 2})
	if len(mirror.remoteCursor) != 0 {
		t.Fatal("unexpected event")
	}
	for i := 0; i <= 1000; i++ {
		driver.mirrorCrossPoint(Event{T: "move", Side: true, X: float64(i) / 1000, Y: .5})
	}
	if len(mirror.remoteCursor) != 1 || <-mirror.remoteCursor != (panelPoint{x: 65535, y: 32768, shape: 1}) {
		t.Fatal("only the latest position may be sent")
	}
	driver.mirrorCrossPoint(Event{T: "move", X: .55, Y: .3})
	if len(mirror.remoteCursor) != 1 || <-mirror.remoteCursor != (panelPoint{}) {
		t.Fatal("a point on main must only hide the external cursor")
	}
	delete(state.active, driver.id)
	driver.mirrorCrossPoint(Event{T: "button", Side: true, X: .5, Y: .5})
	if len(mirror.remoteCursor)+len(other.remoteCursor)+len(busy.remoteCursor) != 0 {
		t.Fatal("invalid recipient or inactive sender")
	}
}

func TestCrossPanelNativeCorrection(t *testing.T) {
	now := time.Now()
	var p panelTracking
	next := panelPoint{11, 22, 1}
	p.forwarded(next, now)
	if p.point(now) != next {
		t.Fatal("missed local forwarding")
	}
	p.actual = panelPoint{10, 20, 1}
	if p.point(now.Add(10*time.Millisecond)) != next {
		t.Fatal("stale point echoed")
	}
	if p.point(now.Add(17*time.Millisecond)) != p.actual {
		t.Fatal("missed actual position")
	}
	p.forwarded(panelPoint{}, now.Add(30*time.Millisecond))
	if p.point(now.Add(34*time.Millisecond)).shape != 0 {
		t.Fatal("pointer did not leave side")
	}
}

func TestLostLastPanelSample(t *testing.T) {
	var p cursorPublisher
	now := time.Now()
	v := panelPoint{x: 4, y: 8, shape: 1}
	var sent int
	write := func(b []byte) bool { sent++; return true }
	for _, ms := range []int{0, 4, 8, 11, 12, 16, 24, 60, 80} {
		p.publish(now.Add(time.Duration(ms)*time.Millisecond), v, write)
		want := 1
		if ms >= 12 {
			want = 2
		}
		if sent != want {
			t.Fatalf("at %d ms got %d packets", ms, sent)
		}
	}
	if cursorRescue(480, 63*time.Millisecond) || cursorRescue(460, time.Second) || !cursorRescue(490, 64*time.Millisecond) || cursorBudget(true, 55, time.Second) {
		t.Fatal("rescue must only use a spare control channel")
	}
}
