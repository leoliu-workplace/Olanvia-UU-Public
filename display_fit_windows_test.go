package main

import (
	"math"
	"reflect"
	"testing"
)

func TestVirtualModeQuality(t *testing.T) {
	for _, s := range []displaySize{{1912, 880}, {880, 1912}} {
		if !s.valid() || (virtualMode{s.Width, s.Height, 60, 0}).cost(s) != 0 {
			t.Fatal("smaller phone mode unavailable")
		}
	}
	if (displaySize{1908, 880}).valid() {
		t.Fatal("unadvertised small mode")
	}
	for _, s := range []displaySize{{2360, 1640}, {1640, 2360}, {2868, 1320}, {1320, 2868}} {
		m := virtualMode{s.Width, s.Height, 60, 0}
		if s.Height > s.Width {
			m.rotation = 1
		}
		if m.cost(s) != 0 {
			t.Fatalf("exact match not preferred: %v", s)
		}
		for _, bad := range []virtualMode{{s.Height, s.Width, 60, 0}, {s.Width, s.Height, 24, 0}, {s.Width, s.Height, 60, 2}, {99999, 800, 60, 0}} {
			if !math.IsInf(bad.cost(s), 1) {
				t.Errorf("ineligible mode: %v", bad)
			}
		}
	}
	monitor := displaySize{2356, 1640}
	if (virtualMode{2360, 1640, 60, 0}).cost(monitor) >= (virtualMode{1180, 820, 60, 0}).cost(monitor) {
		t.Fatal("retina resolution downranked")
	}
	phone := displaySize{2740, 1260}
	if (virtualMode{1912, 880, 60, 0}).cost(phone) >= (virtualMode{1920, 1080, 60, 0}).cost(phone) {
		t.Fatal("mismatched aspect won")
	}
}

func TestWindowsCrossPanelDrag(t *testing.T) {
	var points [][2]int
	var buttons []uint32
	side := Panel{Width: 1640, Height: 2360, Left: 1920}
	input := windowsController(Panel{Width: 1920, Height: 1080, Primary: true},
		func(x, y int) { points = append(points, [2]int{x, y}) },
		func(b uint32, _ int32) { buttons = append(buttons, b) },
		func(uint16, uint16, uint32) { t.Fatal("unexpected key") },
		func([]keyboardInput) int { t.Fatal("unexpected text"); return 0 }, &side)
	input(Event{T: "button", Down: true, X: 1, Y: 1})
	input(Event{T: "move", Side: true, X: 0, Y: 0})
	input(Event{T: "move", Side: true, X: 1, Y: 1})
	input(Event{T: "release"})
	input(Event{T: "button", Side: true, Down: false, X: 0.1, Y: 0.1})
	if !reflect.DeepEqual(points, [][2]int{{1919, 1079}, {1920, 0}, {3559, 2359}}) ||
		!reflect.DeepEqual(buttons, []uint32{2, 4}) {
		t.Fatalf("cross drag changed point during cleanup: %v %v", points, buttons)
	}
}
