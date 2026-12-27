package main

import (
	"encoding/binary"
	"errors"
	"log"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

type monitorInfo struct {
	Size         uint32
	Bounds, Work [4]int32
	Flags        uint32
	Device       [32]uint16
}

var enumLock sync.Mutex
var panels []Panel
var monitorInfoW = user32.NewProc("GetMonitorInfoW")
var modesW = user32.NewProc("EnumDisplaySettingsW")
var eachMonitor = syscall.NewCallback(func(hdc, dc, rect, arg uintptr) uintptr {
	var mi monitorInfo
	mi.Size = uint32(unsafe.Sizeof(mi))
	if ok, _, _ := monitorInfoW.Call(hdc, uintptr(unsafe.Pointer(&mi))); ok == 0 {
		return 1
	}
	b := mi.Bounds
	p := Panel{ID: strconv.FormatUint(uint64(hdc), 10), Width: int(b[2] - b[0]), Height: int(b[3] - b[1]), Left: int(b[0]), Top: int(b[1]), Primary: mi.Flags&1 != 0}
	var mode [220]byte
	binary.LittleEndian.PutUint16(mode[68:], 220)
	if ok, _, _ := modesW.Call(uintptr(unsafe.Pointer(&mi.Device[0])), 0xffffffff, uintptr(unsafe.Pointer(&mode[0]))); ok != 0 {
		p.Hz = int(binary.LittleEndian.Uint32(mode[184:]))
	}
	panels = append(panels, p)
	return 1
})

func monitors() []Panel {
	enumLock.Lock()
	defer enumLock.Unlock()
	panels = nil
	user32.NewProc("EnumDisplayMonitors").Call(0, 0, eachMonitor, 0)
	sort.SliceStable(panels, func(i, j int) bool { return panels[i].Primary && !panels[j].Primary })
	return panels
}

var managedPanel atomic.Pointer[Panel]

func ownedPanelID(d Display) string { return d.ManagedID }

var extensionGeneration atomic.Uint64

func probe() Display {
	ps := monitors()
	d := Display{Screen: ffmpeg() != "" && len(ps) > 0, Input: true, Panels: ps, Extendable: managedDisplayAvailable()}
	d.AutoFit = d.Extendable
	if p := managedPanel.Load(); p != nil {
		d.Managed, d.ManagedID = true, p.ID
	}
	if len(ps) > 0 {
		d.Width = ps[0].Width
		d.Height = ps[0].Height
		d.Hz = ps[0].Hz
	}
	return d
}
func extension(on bool, size *displaySize) error {
	return changeExtension(on, 0, size)
}

// The device node and desktop topology settle independently. Keep ownership
// until both agree. A late completion must not close a new generation.
func detached(previous string, current []Panel) bool {
	if len(current) == 0 || !current[0].Primary {
		return false
	}
	for _, b := range current {
		if !b.Primary && previous == b.ID {
			return false
		}
	}
	return true
}

// Called only with the exclusive layout lock held.
func finishDetach(owner uint64) bool {
	p := managedPanel.Load()
	if extensionGeneration.Load() != owner || p == nil {
		return true
	}
	if !deviceDisabled() || !detached(p.ID, monitors()) {
		return false
	}
	managedPanel.Store(nil)
	extensionGeneration.Add(1)
	log.Print("extension closed")
	return true
}
func watchDetach(owner uint64) {
	for n := 0; n < 24; n++ {
		time.Sleep(500 * time.Millisecond)
		if !panelUse.TryLock() {
			continue
		}
		done := finishDetach(owner)
		panelUse.Unlock()
		if done {
			return
		}
	}
}
func changeExtension(on bool, owner uint64, size *displaySize) error {
	if !panelUse.TryLock() {
		return errors.New("正在切换屏幕，请稍后重试")
	}
	defer panelUse.Unlock()
	if owner != 0 && extensionGeneration.Load() != owner {
		return nil
	}
	d := probe()
	if !d.Extendable {
		return errors.New("没有检测到已配置的虚拟显示驱动")
	}
	if !on {
		if managedPanel.Load() == nil {
			return errors.New("仅可关闭本应用开启的扩展屏")
		}
		state.Lock()
		for _, s := range state.active {
			if !s.panel.Primary || s.cross != nil {
				state.Unlock()
				return errors.New("扩展屏正在使用，请先断开该屏幕")
			}
		}
		state.Unlock()
		generation := extensionGeneration.Load()
		if finishDetach(generation) {
			return nil
		}
		if vddTask("Disable") != nil {
			return errors.New("未能关闭虚拟显示器")
		}
		limit := time.Now().Add(6800 * time.Millisecond)
		for time.Now().Before(limit) {
			time.Sleep(125 * time.Millisecond)
			if finishDetach(generation) {
				return nil
			}
		}
		go watchDetach(generation)
		return errors.New("系统还在关闭扩展屏，完成后设备状态会自动更新")
	}
	if len(d.Panels) != 1 || !d.Panels[0].Primary || !deviceDisabled() {
		return errors.New("已有多屏或驱动状态不确定，请直接选择已连接屏幕")
	}
	if vddTask("Enable") != nil {
		return errors.New("无法启动已安装的虚拟显示驱动")
	}
	for i := 0; i < 35; i++ {
		time.Sleep(160 * time.Millisecond)
		ps := monitors()
		if len(ps) == 2 && ps[0].Primary && ps[0].Width == d.Width && ps[0].Height == d.Height && !ps[1].Primary && ps[1].Width > 0 && (ps[1].Left != 0 || ps[1].Top != 0) {
			extra, ok := fitWindowsPanel(ps, size)
			if !ok {
				break
			}
			managedPanel.Store(&extra)
			log.Print("extension ready")
			go closeIdleExtension(extensionGeneration.Add(1))
			return nil
		}
	}
	_ = vddTask("Disable")
	return errors.New("未发现独立的扩展桌面，已请求回退。请在 Windows 显示设置中确认扩展模式。")
}
func closeIdleExtension(owner uint64) {
	idle := time.Now()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if managedPanel.Load() == nil || extensionGeneration.Load() != owner {
			return
		}
		state.Lock()
		for _, s := range state.active {
			if !s.panel.Primary || s.cross != nil {
				idle = time.Now()
			}
		}
		state.Unlock()
		if time.Since(idle) > 2*time.Minute {
			// A new stream may have registered while this timer was
			// checking. Recheck under the layout lock and retry if busy.
			if changeExtension(false, owner, nil) == nil {
				return
			}
			idle = time.Now()
		}
	}
}
