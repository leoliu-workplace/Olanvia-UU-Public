package main

import (
	"encoding/binary"
	"math"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

var (
	enumAdapter = user32.NewProc("EnumDisplayDevicesW")
	listModes   = user32.NewProc("EnumDisplaySettingsExW")
	applyMode   = user32.NewProc("ChangeDisplaySettingsExW")
)

// Never pass an ID, device name, rotation, or mode from the network into a
// system call. Start with the newly attached non-primary VDD, check its
// adapter and actual bounds, and select a mode advertised by that adapter.
func virtualDevice(p Panel) ([32]uint16, bool) {
	var mi monitorInfo
	id, err := strconv.ParseUint(p.ID, 10, 64)
	if err != nil || id == 0 || p.Primary {
		return mi.Device, false
	}
	mi.Size = uint32(unsafe.Sizeof(mi))
	ok, _, _ := monitorInfoW.Call(uintptr(id), uintptr(unsafe.Pointer(&mi)))
	b := mi.Bounds
	if ok == 0 || mi.Flags&1 != 0 || mi.Device[0] == 0 ||
		int(b[0]) != p.Left || int(b[1]) != p.Top || int(b[2]-b[0]) != p.Width || int(b[3]-b[1]) != p.Height {
		return mi.Device, false
	}
	for i := 0; i < 128; i++ {
		var dev struct {
			Size        uint32
			Name        [32]uint16
			Description [128]uint16
			Flags       uint32
			ID, Key     [128]uint16
		}
		dev.Size = uint32(unsafe.Sizeof(dev))
		found, _, _ := enumAdapter.Call(0, uintptr(i), uintptr(unsafe.Pointer(&dev)), 0)
		if found == 0 {
			break
		}
		if syscall.UTF16ToString(dev.Name[:]) == syscall.UTF16ToString(mi.Device[:]) {
			return mi.Device, dev.Flags&5 == 1 && syscall.UTF16ToString(dev.Description[:]) == "Virtual Display Driver"
		}
	}
	return mi.Device, false
}

type virtualMode struct{ w, h, hz, rotation int }

func (m virtualMode) cost(size displaySize) float64 {
	// Ignore inverted desktops, low refresh rates and oversized modes.
	if m.rotation < 0 || m.rotation > 1 || m.hz != 60 || min(m.w, m.h) < 600 ||
		max(m.w, m.h) > 3072 || m.w*m.h > 4200000 || (m.w > m.h) != (size.Width > size.Height) {
		return math.Inf(1)
	}
	aspect := math.Abs(math.Log(float64(m.w*size.Height) / float64(m.h*size.Width)))
	pixels := math.Abs(math.Log(float64(m.w*m.h) / float64(size.Width*size.Height)))
	// Rounding a mode by 1-2 pixels should not favor a tiny desktop over a
	// matching full-size one. The actual video always uses contain scaling.
	return 100*max(0, aspect-.0015) + pixels
}

func bestVirtualMode(dev [32]uint16, size displaySize) (best virtualMode) {
	score := math.Inf(1)
	le := binary.LittleEndian
	for i := 0; i < 1024; i++ {
		var buf [220]byte
		le.PutUint16(buf[68:], uint16(len(buf)))
		ok, _, _ := listModes.Call(uintptr(unsafe.Pointer(&dev[0])), uintptr(i),
			uintptr(unsafe.Pointer(&buf[0])), 4) // EDS_ROTATEDMODE
		if ok == 0 {
			break
		}
		get := func(offset int) int { return int(le.Uint32(buf[offset:])) }
		if get(168) != 32 {
			continue
		}
		m := virtualMode{get(172), get(176), get(184), get(84)}
		if c := m.cost(size); c < score {
			best, score = m, c
			if c == 0 {
				break
			}
		}
	}
	return
}

// Check the requested mode first and apply for this session only. No
// registry writes, driver installation, primary changes or global resets.
func setVirtualMode(dev [32]uint16, main, side Panel, m virtualMode) bool {
	var buf [220]byte
	le := binary.LittleEndian
	le.PutUint16(buf[68:], uint16(len(buf)))
	set := func(offset, v int) { le.PutUint32(buf[offset:], uint32(v)) }
	set(72, 0x20|0x80|0x80000|0x100000|0x400000)
	left := main.Left + main.Width
	if side.Left < main.Left {
		left = main.Left - m.w
	}
	set(76, left)
	set(80, main.Top)
	set(84, m.rotation)
	set(172, m.w)
	set(176, m.h)
	set(184, m.hz)
	change := func(flags uintptr) bool {
		mode := buf
		result, _, _ := applyMode.Call(uintptr(unsafe.Pointer(&dev[0])), uintptr(unsafe.Pointer(&mode[0])), 0, flags, 0)
		return int32(result) == 0
	}
	if !change(2) {
		return false
	} // CDS_TEST
	cur := monitors()
	if len(cur) != 2 || cur[0] != main || cur[1] != side {
		return false
	}
	current, ok := virtualDevice(side)
	return ok && current == dev && change(4) // CDS_FULLSCREEN
}

func fitWindowsPanel(ps []Panel, size *displaySize) (Panel, bool) {
	main, extra := ps[0], ps[1]
	if size == nil {
		return extra, true
	} // Preserve existing setups for legacy viewers.
	if !size.valid() {
		return Panel{}, false
	}
	dev, ok := virtualDevice(extra)
	if !ok {
		return Panel{}, false
	}
	pick := bestVirtualMode(dev, *size)
	if pick.w == 0 || (extra.Width == pick.w && extra.Height == pick.h && extra.Hz == pick.hz) {
		return extra, true
	}
	changed := setVirtualMode(dev, main, extra, pick)
	for i := 0; i < 18; i++ {
		time.Sleep(65 * time.Millisecond)
		cur := monitors()
		if len(cur) != 2 || cur[0] != main {
			continue
		}
		side := cur[1]
		current, valid := virtualDevice(side)
		if !valid || current != dev {
			continue
		}
		if !changed && side == extra {
			return extra, true
		}
		if side.Width == pick.w && side.Height == pick.h && side.Hz == pick.hz &&
			neighboringScreen(cur, main, side.ID) != nil {
			return side, true
		}
	}
	return Panel{}, false
}
