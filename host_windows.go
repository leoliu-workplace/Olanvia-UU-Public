package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/energye/systray"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var sendInput = user32.NewProc("SendInput")
var metrics = user32.NewProc("GetSystemMetrics")
var cursor = user32.NewProc("SetCursorPos")
var vk = map[string]uint16{
	"Backspace": 8, "Tab": 9, "Enter": 13, "ShiftLeft": 160, "ShiftRight": 161, "ControlLeft": 162, "ControlRight": 163,
	"AltLeft": 164, "AltRight": 165, "MetaLeft": 91, "MetaRight": 92, "Escape": 27, "CapsLock": 20, "Space": 32, "PageUp": 33,
	"PageDown": 34, "End": 35, "Home": 36, "ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40, "Insert": 45, "Delete": 46,
	"Semicolon": 186, "Equal": 187, "Comma": 188, "Minus": 189, "Period": 190, "Slash": 191, "Backquote": 192,
	"BracketLeft": 219, "Backslash": 220, "BracketRight": 221, "Quote": 222,
}

func init() {
	for i := 0; i < 26; i++ {
		vk[fmt.Sprintf("Key%c", 'A'+i)] = uint16('A' + i)
	}
	for i := 0; i < 10; i++ {
		vk["Digit"+strconv.Itoa(i)] = uint16('0' + i)
	}
	for i := 1; i <= 12; i++ {
		vk["F"+strconv.Itoa(i)] = uint16(111 + i)
	}
	user32.NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3))
}
func silent(c *exec.Cmd) *exec.Cmd { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}; return c }
func showWindow() {
	if activateDesktopWindow() {
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--window" {
		if runDesktopWindow() {
			return
		}
	} else if exe, err := os.Executable(); err == nil {
		// Keep the WebView's UI thread, crash recovery and lifetime independent
		// of the tray's long-lived capture and networking process.
		if err := exec.Command(exe, "--window").Start(); err == nil {
			return
		}
	}
	showBrowser()
}
func showBrowser() {
	for _, f := range []string{os.Getenv("ProgramFiles(x86)") + "/Microsoft/Edge/Application/msedge.exe", os.Getenv("ProgramFiles") + "/Google/Chrome/Application/chrome.exe"} {
		if _, e := os.Stat(f); e == nil {
			_ = exec.Command(f, "--app="+localURL, "--window-size=1150,810", "--no-first-run", "--user-data-dir="+filepath.Join(configDir, "WebView")).Start()
			return
		}
	}
	_ = silent(exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", localURL)).Start()
}
func desktop() {
	systray.Run(func() {
		icon, _ := assets.ReadFile("web/app.ico")
		systray.SetIcon(icon)
		systray.SetTooltip("Olanvia UU")
		systray.SetOnClick(func(_ systray.IMenu) { showWindow() })
		systray.SetOnRClick(func(m systray.IMenu) { m.ShowMenu() })
		systray.CreateMenu()
		systray.AddMenuItem("打开 Olanvia UU", "").Click(showWindow)
		systray.AddMenuItem("断开当前被控连接", "").Click(stopAll)
		systray.AddSeparator()
		systray.AddMenuItem("退出并停止远程", "").Click(func() { closeDesktopWindow(); systray.Quit() })
		if len(os.Args) == 1 {
			showWindow()
		}
	}, stopAll)
}
func ffmpeg() string {
	p := filepath.Join(binDir, "ffmpeg.exe")
	if _, e := os.Stat(p); e == nil {
		return p
	}
	p, _ = exec.LookPath("ffmpeg.exe")
	return p
}

type keyboardInput struct {
	Type, Pad   uint32
	VK, Scan    uint16
	Flags, Time uint32
	Extra       uintptr
	Padding     [8]byte
}
type mouseInput struct {
	Type, Pad   uint32
	X, Y        int32
	Data        int32
	Flags, Time uint32
	Extra       uintptr
}

func key(k, scan uint16, flags uint32) {
	i := keyboardInput{Type: 1, VK: k, Scan: scan, Flags: flags}
	sendInput.Call(1, uintptr(unsafe.Pointer(&i)), unsafe.Sizeof(i))
}
func mouse(flags uint32, data int32) {
	m := mouseInput{Data: data, Flags: flags}
	sendInput.Call(1, uintptr(unsafe.Pointer(&m)), unsafe.Sizeof(m))
}
func controller(ctx context.Context, d Panel, side *Panel) func(Event) {
	move := func(x, y int) { cursor.Call(uintptr(x), uintptr(y)) }
	write := func(batch []keyboardInput) int {
		// A long text must stop between bursts if the session was ended.
		// Still allow repair of a partially submitted key pair.
		if ctx.Err() != nil && batch[0].Flags&2 == 0 {
			return 0
		}
		n, _, _ := sendInput.Call(uintptr(len(batch)), uintptr(unsafe.Pointer(&batch[0])), unsafe.Sizeof(batch[0]))
		return int(n)
	}
	return windowsController(d, move, mouse, key, write, side)
}

// One controller has exactly one ordered input worker. Reuse its scratch
// for taps and Unicode, clearing each batch immediately after submission.
// No other controller or user session can observe this storage.
type windowsInputBatch [64]keyboardInput

// Keep a Unicode scalar and all of its key-up events in one submission.
// Bound each burst, stop on partial insertion, and never replay text.
func (buf *windowsInputBatch) sendUnicodeText(text string, write func([]keyboardInput) int) bool {
	n := 0
	flush := func() bool {
		if n == 0 {
			return true
		}
		inserted := write(buf[:n])
		if inserted > 0 && inserted < n && inserted%2 == 1 {
			write(buf[inserted : inserted+1]) // release the partial pair only
		}
		ok := inserted == n
		clear(buf[:n])
		n = 0
		return ok
	}
	appendUnit := func(ch uint16) {
		buf[n] = keyboardInput{Type: 1, Scan: ch, Flags: 4}
		buf[n+1] = keyboardInput{Type: 1, Scan: ch, Flags: 6}
		n += 2
	}
	for _, ch := range text {
		if ch > 0xffff {
			if n+4 > len(buf) && !flush() {
				return false
			}
			a, b := utf16.EncodeRune(ch)
			appendUnit(uint16(a))
			appendUnit(uint16(b))
		} else {
			if n+2 > len(buf) && !flush() {
				return false
			}
			appendUnit(uint16(ch))
		}
	}
	return text != "" && flush()
}

func keyFlags(k uint16) uint32 {
	if k >= 33 && k <= 46 || k == 163 || k == 165 || k == 91 || k == 92 {
		return 1
	}
	return 0
}

// A toolbar tap and all of its modifiers travel in a single ordered message
// and a single Windows submission. Do not release a separately held key.
func (buf *windowsInputBatch) windowsTap(e Event, held map[uint16]uint32, write func([]keyboardInput) int) bool {
	k := vk[e.Code]
	if k == 0 || e.Modifiers > 15 || k == 91 || k == 92 || k >= 160 && k <= 165 {
		return false
	}
	if _, ok := held[k]; ok {
		return false
	}
	n := 0
	press := func(v uint16) {
		buf[n] = keyboardInput{Type: 1, VK: v, Flags: keyFlags(v)}
		n++
	}
	for i, mod := range [...]uint16{162, 160, 164, 91} {
		if _, down := held[mod]; !down && e.Modifiers&(1<<i) != 0 {
			press(mod)
		}
	}
	press(k)
	for i := 0; i < n; i++ {
		buf[n+i] = buf[n-i-1]
		buf[n+i].Flags |= 2
	}
	accepted := write(buf[:2*n])
	if accepted > 0 && accepted < 2*n {
		// A partial insertion needs the matching releases, never a replay
		// of the command or a release for a key that did not go down.
		write(buf[max(accepted, 2*n-accepted) : 2*n])
	}
	clear(buf[:2*n])
	return accepted == 2*n
}

func windowsController(d Panel, move func(int, int), mouse func(uint32, int32), key func(uint16, uint16, uint32), write func([]keyboardInput) int, side ...*Panel) func(Event) {
	var batch windowsInputBatch
	keys := map[uint16]uint32{}
	buttons := map[int]bool{}
	down := []uint32{2, 32, 8}
	return func(e Event) {
		switch e.T {
		case "button", "move":
			if e.T == "button" && !e.Down && !buttons[e.B] {
				return
			}
			target := d
			if e.Side {
				if len(side) != 1 || side[0] == nil {
					return
				}
				target = *side[0]
			}
			move(target.Left+int(e.X*float64(target.Width-1)+0.5), target.Top+int(e.Y*float64(target.Height-1)+0.5))
			if e.T == "button" {
				if e.Down {
					buttons[e.B] = true
					mouse(down[e.B], 0)
				} else {
					delete(buttons, e.B)
					mouse(down[e.B]*2, 0)
				}
			}
		case "wheel":
			if e.DY != 0 {
				mouse(0x800, int32(-e.DY))
			}
			if e.DX != 0 {
				mouse(0x1000, int32(e.DX))
			}
		case "text":
			e.confirm(batch.sendUnicodeText(e.Text, write))
		case "tap":
			e.confirm(batch.windowsTap(e, keys, write))
		case "key":
			k := vk[e.Code]
			if k == 0 {
				return
			}
			flags := keyFlags(k)
			if !e.Down {
				if _, held := keys[k]; !held {
					return
				}
				delete(keys, k)
				flags |= 2
			} else {
				keys[k] = flags
			}
			key(k, 0, flags)
		case "release":
			for k, f := range keys {
				key(k, 0, f|2)
			}
			clear(keys)
			for b := range buttons {
				mouse(down[b]*2, 0)
			}
			clear(buttons)
		}
	}
}
