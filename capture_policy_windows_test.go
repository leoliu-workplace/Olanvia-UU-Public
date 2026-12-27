//go:build windows && !timinglab

package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDetachWaitsForDisplayState(t *testing.T) {
	main := Panel{ID: "main", Primary: true}
	vdd := Panel{ID: "vdd"}
	before := []Panel{main, vdd}
	if detached(vdd.ID, nil) || detached(vdd.ID, before) || detached(vdd.ID, []Panel{vdd}) {
		t.Fatal("display layout still changing")
	}
	if !detached(vdd.ID, []Panel{main}) || !detached(vdd.ID, []Panel{main, {ID: "external"}}) {
		t.Fatal("closed virtual panel still counted")
	}
}

func TestSelectedMonitorAndFrameRate(t *testing.T) {
	p := Panel{ID: "31", Width: 2360, Height: 1640, Hz: 60, Left: -2360}
	if !sameOutput(p, []Panel{{ID: "30", Primary: true}, p}) {
		t.Fatal("selected display was rejected")
	}
	for _, change := range []func(*Panel){
		func(d *Panel) { d.ID = "32" }, func(d *Panel) { d.Primary = true },
		func(d *Panel) { d.Top++ }, func(d *Panel) { d.Left++ },
		func(d *Panel) { d.Width++ }, func(d *Panel) { d.Height++ },
	} {
		other := p
		change(&other)
		if sameOutput(p, []Panel{other}) {
			t.Fatal("old display geometry or identity accepted")
		}
	}
	src := graphicsInput(p, 1554, 1080, 60, "0")
	if !strings.Contains(src, "hmonitor=31:capture_cursor=0:max_framerate=120") || strings.Contains(src, "select=") {
		t.Fatal(src)
	}
	p.Hz = 120
	if !strings.Contains(graphicsInput(p, 1554, 1080, 60, "1"), "select=") {
		t.Fatal("120 Hz source needs a 60 fps limiter")
	}
}

func TestHardwareTakeoverTime(t *testing.T) {
	var c streamSwitch
	if c.mapTime(false, ^uint32(0)-20, 0) != 0 || c.mapTime(false, 1104, 12500*time.Microsecond) != 1125 {
		t.Fatal("bad preview clock across wrap")
	}
	if c.mapTime(true, 3000000000, 22500*time.Microsecond) != 2025 ||
		c.mapTime(true, 3000001500, 39*time.Millisecond) != 3525 {
		t.Fatal("hardware RTP epoch was not rebased")
	}
	if c.mapTime(false, 7, 39*time.Millisecond) != 3526 {
		t.Fatal("repeated timestamp on immediate fallback")
	}
}

func TestAnnexBIDR(t *testing.T) {
	for _, frame := range [][]byte{{0, 0, 1, 0x65}, {0, 0, 0, 1, 0x67, 2, 0, 0, 0, 1, 0x25}} {
		if !isIDR(frame) {
			t.Fatalf("IDR missed %x", frame)
		}
	}
	for _, frame := range [][]byte{nil, {0, 0, 1}, {0, 0, 1, 0x61}, {0, 0, 3, 1, 0x65}, {0, 0, 1, 0x67}} {
		if isIDR(frame) {
			t.Fatalf("false IDR %x", frame)
		}
	}
}

func TestQuickSyncRatePolicy(t *testing.T) {
	get := func(args []string, key string) string {
		i := slices.Index(args, key)
		if i < 0 || i+1 >= len(args) {
			return ""
		}
		return args[i+1]
	}
	for _, tc := range []struct {
		name        string
		fast        bool
		target      string
		constrained bool
	}{
		{secondaryWGC, true, "6000k", true}, {"Intel QSV", false, "12000k", false},
		{"x264 · CPU", true, "12000k", false}, {"NVIDIA NVENC", true, "12000k", false},
	} {
		args := buildFF(winEncoder{name: tc.name}, 60, 12, tc.fast)
		if get(args, "-b:v") != tc.target || get(args, "-maxrate") != "12M" ||
			(get(args, "-low_delay_brc") == "1") != tc.constrained || get(args, "-bf") != "0" ||
			tc.fast && !strings.Contains(get(args, "-force_key_frames"), "prev_forced_t") {
			t.Fatal(args)
		}
	}
}
