//go:build windows && panellab

package main

import (
	"testing"
	"unsafe"
)

func TestDXGIOutputMatching(t *testing.T) {
	p := Panel{ID: "731", Left: -2360, Top: -40, Width: 2360, Height: 1640}
	good := dxgiOutputDesc{Monitor: 731, Attached: 1, Rotation: 1, Bounds: [4]int32{-2360, -40, 0, 1600}}
	other := good
	other.Monitor = 732
	for i, list := range [][]dxgiOutputDesc{{good}, {other, good}, {{}, other, good}} {
		if got, ok := matchDXGIOutput(p, list); !ok || got != i {
			t.Errorf("index %d, got %d valid=%v", i, got, ok)
		}
	}
	for name, list := range map[string][]dxgiOutputDesc{
		"none": nil, "same bounds only": {other}, "ambiguous": {good, good},
	} {
		if _, ok := matchDXGIOutput(p, list); ok {
			t.Errorf("accepted %s", name)
		}
	}
	for name, alter := range map[string]func(*dxgiOutputDesc){
		"unattached":     func(d *dxgiOutputDesc) { d.Attached = 0 },
		"rotation":       func(d *dxgiOutputDesc) { d.Rotation = 2 },
		"missing handle": func(d *dxgiOutputDesc) { d.Monitor = 0 },
		"left":           func(d *dxgiOutputDesc) { d.Bounds[0]++ },
		"top":            func(d *dxgiOutputDesc) { d.Bounds[1]++ },
		"width":          func(d *dxgiOutputDesc) { d.Bounds[2]++ },
		"height":         func(d *dxgiOutputDesc) { d.Bounds[3]++ },
	} {
		d := good
		alter(&d)
		if _, ok := matchDXGIOutput(p, []dxgiOutputDesc{d}); ok {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDXGIStructLayout(t *testing.T) {
	ptr := unsafe.Sizeof(uintptr(0))
	if unsafe.Sizeof(dxgiAdapterDesc{}) != 280+3*ptr || unsafe.Offsetof(dxgiAdapterDesc{}.VendorID) != 256 ||
		unsafe.Sizeof(dxgiOutputDesc{}) != 88+ptr || unsafe.Offsetof(dxgiOutputDesc{}.Monitor) != 88 {
		t.Fatal("structs do not match dxgi.h")
	}
}

// Enumerate only. No capture, display switching or user interaction.
func TestIntelOutputIndexLocal(t *testing.T) {
	found := false
	for _, p := range monitors() {
		i, ok := intelOutputIndex(p)
		vendor := uint32(0x8086)
		if !ok {
			// Some hybrid laptops report the integrated GPU in WMI but
			// expose the monitor under a different DXGI adapter.
			vendor = 0x10de
			i, ok = firstVendorOutputIndex(p, vendor)
		}
		if !ok {
			continue
		}
		found = true
		t.Logf("DXGI vendor %04x output %d: %dx%d primary=%v", vendor, i, p.Width, p.Height, p.Primary)
		moved := p
		moved.Left++
		if _, ok := firstVendorOutputIndex(moved, vendor); ok {
			t.Fatal("accepted changed monitor geometry")
		}
		p.Primary = !p.Primary
		if _, ok := firstVendorOutputIndex(p, vendor); ok {
			t.Fatal("accepted stale primary flag")
		}
	}
	if !found {
		t.Skip("no matching attached Intel or NVIDIA DXGI output on this system")
	}
}
