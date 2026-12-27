package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

func displayBin() string { return filepath.Join(binDir, "OlanviaDisplay") }

var macDisplayAvailable = sync.OnceValue(func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return exec.CommandContext(ctx, displayBin(), "--check").Run() == nil
})

// Ownership is tied to a specific child, never inferred from a resolution,
// an order in the display list, or a reusable CoreGraphics ID.
type macExtension struct {
	size        displaySize
	id, primary string
	headless    bool
	created     time.Time
	cmd         *exec.Cmd
	in          io.WriteCloser
	done        chan struct{}
}

var macDisplay atomic.Pointer[macExtension]

func ownedPanelID(d Display) string { return d.ManagedID }

func (m *macExtension) stop() {
	_ = m.in.Close()
	select {
	case <-m.done:
	case <-time.After(900 * time.Millisecond):
		_ = m.cmd.Process.Kill()
		<-m.done
	}
}

func (m *macExtension) forget() {
	if macDisplay.CompareAndSwap(m, nil) {
		probeLock.Lock()
		lastProbe = time.Time{}
		probeLock.Unlock()
	}
}

func (m *macExtension) matches(initial Panel, now Display) bool {
	if len(now.Panels) != 2 || !now.Screen || m.id == "" || m.primary == "" || m.id == m.primary {
		return false
	}
	if !m.headless && m.primary != initial.ID {
		return false
	}
	main, extra := now.Panels[0], now.Panels[1]
	if !main.Primary {
		main, extra = extra, main
	}
	initial.ID = m.primary
	size := preferredDisplaySize(&m.size)
	return main == initial && !extra.Primary && extra.ID == m.id &&
		extra.Width == size.Width && extra.Height == size.Height && extra.Hz == 60 &&
		extra.Left > main.Left && extra.Top == main.Top
}

func (m *macExtension) restored(d Display) bool {
	if len(d.Panels) == 0 {
		return false
	}
	main := false
	for _, p := range d.Panels {
		if p.ID == m.id || (m.headless && p.ID == m.primary) {
			return false
		}
		main = main || (p.Primary && p.Width > 0 && p.Height > 0)
	}
	return main
}

func (m *macExtension) waitForRemoval() bool {
	until := time.Now().Add(1800 * time.Millisecond)
	for time.Now().Before(until) {
		if m.restored(macScreens(true)) {
			return true
		}
		time.Sleep(80 * time.Millisecond)
	}
	return false
}

func startMacDisplay(before Display, size displaySize) error {
	main := before.Panels[0]
	mode := "physical"
	if before.Headless {
		mode = "fallback"
	}
	cmd := exec.Command(displayBin(), "--create", main.ID, mode, strconv.Itoa(size.Width), strconv.Itoa(size.Height))
	in, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("无法准备 Mac 扩展屏")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return errors.New("无法读取 Mac 扩展屏状态")
	}
	if err = cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return errors.New("无法启动扩展屏组件，请更新 Mac 端应用")
	}
	m := &macExtension{cmd: cmd, in: in, done: make(chan struct{}), headless: before.Headless, size: size}
	type result struct{ ID, Primary string }
	ready := make(chan result, 1)
	go func() {
		var message result
		if json.NewDecoder(io.LimitReader(out, 256)).Decode(&message) != nil {
			message = result{}
		}
		ready <- message
		_ = cmd.Wait()
		close(m.done)
	}()
	// Refuse a transient, mirrored or unrelated screen even if it appeared at
	// the same time. The owning process and a fresh native probe must agree.
	select {
	case msg := <-ready:
		m.id, m.primary = msg.ID, msg.Primary
	case <-time.After(5200 * time.Millisecond):
	}
	if m.id != "" && m.matches(main, macScreens(true)) {
		state.Lock()
		paused := state.paused
		state.Unlock()
		select {
		case <-m.done:
		default:
			if !paused {
				m.created = time.Now()
				macDisplay.Store(m)
				go m.monitor()
				return nil
			}
		}
	}
	m.stop()
	if !m.waitForRemoval() {
		return errors.New("已停止创建，Mac 正在恢复显示器，请稍后刷新")
	}
	return errors.New("Mac 未能建立独立桌面，已退出临时扩展屏。请检查显示器排列或更新 Mac 端")
}

// Called while holding state.Lock. The replacement primary must remain
// alive even if the iPad has disconnected but another viewer is on Main.
func (m *macExtension) inUse() bool {
	for _, s := range state.active {
		if m.headless || s.panel.ID == m.id || (s.cross != nil && s.cross.ID == m.id) {
			return true
		}
	}
	return false
}

func (m *macExtension) idle(now time.Time) bool {
	limit := now.Add(-2 * time.Minute)
	return !m.inUse() && !m.created.After(limit) && !state.lastExtraEnd.After(limit) &&
		(!m.headless || !state.lastPrimaryEnd.After(limit))
}

func (m *macExtension) monitor() {
	defer m.forget()
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.done:
			return
		case now := <-t.C:
			state.Lock()
			idle := m.idle(now)
			state.Unlock()
			if idle {
				_ = changeMacDisplay(false, m, nil)
			}
		}
	}
}

func extension(on bool, size *displaySize) error { return changeMacDisplay(on, nil, size) }

func changeMacDisplay(on bool, timerOwner *macExtension, size *displaySize) error {
	if !panelUse.TryLock() {
		return errors.New("正在切换屏幕，请稍后重试")
	}
	defer panelUse.Unlock()
	m := macDisplay.Load()
	if timerOwner != nil && m != timerOwner {
		return nil
	}
	if !on {
		if m == nil {
			return errors.New("仅可关闭本应用创建的扩展屏")
		}
		state.Lock()
		used := m.inUse()
		keep := timerOwner != nil && !m.idle(time.Now())
		state.Unlock()
		if keep {
			return nil
		}
		if used {
			if m.headless {
				return errors.New("这台 Mac 没有外接显示器，请先断开主屏和扩展屏的所有连接")
			}
			return errors.New("扩展屏正在使用，请先断开该屏幕")
		}
		m.stop()
		m.forget()
		if !m.waitForRemoval() {
			return errors.New("Mac 正在恢复显示器，请稍后刷新")
		}
		return nil
	}
	if m != nil {
		return errors.New("扩展屏已创建，请刷新后选择该屏幕")
	}
	d := macScreens(true)
	if !macDisplayAvailable() || !d.Screen {
		return errors.New("请更新 Mac 端并允许屏幕录制")
	}
	if len(d.Panels) != 1 || !d.Panels[0].Primary || d.Panels[0].ID == "" {
		return errors.New("屏幕布局已变化，请刷新后选择现有屏幕")
	}
	state.Lock()
	occupied := len(state.active) > 0
	paused := state.paused
	state.Unlock()
	if paused {
		return errors.New("远程访问已暂停")
	}
	if d.Headless {
		if occupied {
			return errors.New("这台 Mac 没有外接显示器，请先断开主屏，再创建扩展屏。创建后可同时连接两块屏幕")
		}
		if d.Width != 1920 || d.Height != 1080 || d.Hz != 60 {
			return errors.New("当前无外接显示器，仅支持 1920 × 1080、60 Hz 主屏")
		}
	}
	return startMacDisplay(d, preferredDisplaySize(size))
}
