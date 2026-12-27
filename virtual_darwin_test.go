package main

import (
	"testing"
	"time"
)

func TestMacVirtualTopology(t *testing.T) {
	before := Panel{ID: "base", Primary: true, Width: 1920, Height: 1080, Hz: 60}
	extra := Panel{ID: "side", Left: 1920, Width: 2360, Height: 1640, Hz: 60}
	m := macExtension{id: extra.ID, primary: before.ID}
	d := Display{Screen: true, Panels: []Panel{extra, before}}
	if !m.matches(before, d) {
		t.Fatal("valid independent desktop rejected")
	}
	d.Panels[1].ID = "stand-in"
	m.primary = "stand-in"
	if m.matches(before, d) {
		t.Fatal("accepted replacement of an attached monitor")
	}
	m.headless = true
	if !m.matches(before, d) {
		t.Fatal("headless desktop with preserved mode rejected")
	}
	for _, modify := range []func(*Display){
		func(d *Display) { d.Screen = false },
		func(d *Display) { d.Panels[0].ID = "unrelated" },
		func(d *Display) { d.Panels[0].Left = 0 },
		func(d *Display) { d.Panels[0].Primary = true },
		func(d *Display) { d.Panels[0].Height = 820 },
		func(d *Display) { d.Panels[1].Width = 960 },
		func(d *Display) { d.Panels[1].ID = "replacement" },
		func(d *Display) { d.Panels = append(d.Panels, before) },
	} {
		changed := d
		changed.Panels = append([]Panel(nil), d.Panels...)
		modify(&changed)
		if m.matches(before, changed) {
			t.Fatalf("accepted changed desktop: %+v", changed)
		}
	}
	if m.restored(d) || m.restored(Display{}) || m.restored(Display{Panels: d.Panels[1:]}) {
		t.Fatal("reported restored before both temporary displays detached")
	}
	before.ID = "new-fallback"
	if !m.restored(Display{Headless: true, Panels: []Panel{before}}) {
		t.Fatal("system fallback should have a new ID")
	}
}

func TestMacVirtualLifecycle(t *testing.T) {
	state.Lock()
	defer state.Unlock()
	prior, primary, extra := state.active, state.lastPrimaryEnd, state.lastExtraEnd
	defer func() { state.active, state.lastPrimaryEnd, state.lastExtraEnd = prior, primary, extra }()
	state.active = map[string]*Session{}
	state.lastPrimaryEnd, state.lastExtraEnd = time.Time{}, time.Time{}
	now := time.Now()
	m := &macExtension{id: "side", primary: "main", created: now}
	if m.idle(now.Add(119*time.Second)) || !m.idle(now.Add(121*time.Second)) {
		t.Fatal("idle grace period")
	}
	now = now.Add(5 * time.Minute)
	state.active["watch"] = &Session{panel: Panel{ID: "side"}, opt: Request{View: true}}
	if m.idle(now) || !m.inUse() {
		t.Fatal("read-only session must keep secondary alive")
	}
	delete(state.active, "watch")
	state.lastExtraEnd = now
	if m.idle(now) {
		t.Fatal("a short session must reset the full grace period")
	}
	now = now.Add(3 * time.Minute)
	state.active["primary"] = &Session{panel: Panel{ID: "main", Primary: true}}
	if !m.idle(now) {
		t.Fatal("attached primary may remain in use")
	}
	m.headless = true
	if m.idle(now) || !m.inUse() {
		t.Fatal("never release a replacement primary in use")
	}
	delete(state.active, "primary")
	state.lastPrimaryEnd = now
	if m.idle(now) || !m.idle(now.Add(121*time.Second)) {
		t.Fatal("primary grace period")
	}
}

func TestMacVirtualStaleTimer(t *testing.T) {
	stale, current := &macExtension{id: "same"}, &macExtension{id: "same"}
	if !macDisplay.CompareAndSwap(nil, current) {
		t.Fatal("pre-existing display")
	}
	defer macDisplay.CompareAndSwap(current, nil)
	if err := changeMacDisplay(false, stale, nil); err != nil {
		t.Fatal(err)
	}
	stale.forget()
	if macDisplay.Load() != current {
		t.Fatal("stale cleanup affected newer owner")
	}
}
