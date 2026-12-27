package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// All desktop messages stay inside this window process. There is no HTTP API
// for hiding, resizing or closing windows. The tray lives in another process.
const desktopClass = "OlanviaUU.Desktop.Window.2"

var botUsername = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{1,28}[bB][oO][tT]$`)

// These resources belong to the Windows shell. They never enter the PWA,
// remote HTTP service, browser tabs or the Mac's WKWebView.
//
//go:embed desktop/shell.css
var desktopCSS string

//go:embed desktop/shell.js
var desktopJS string

func desktopInitScript() string {
	styles, _ := json.Marshal(desktopCSS)
	return "if(window===top && location.href==='" + localURL + "/'){document.addEventListener('DOMContentLoaded',()=>{const style=document.createElement('style');style.textContent=" + string(styles) + ";document.head.appendChild(style);" + desktopJS + "\n},{once:true})}"
}

const (
	wmClose         = 0x0010
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmFocus         = 0x0007
	wmMove          = 0x0003
	wmGetMinMaxInfo = 0x0024
	wmNCCalcSize    = 0x0083
	wmDpiChanged    = 0x02e0
	wmDesktop       = 0x8001
	wmFinish        = 0x8002
	wmFull          = 0x8003
	wmShowDesktop   = 0x8004
)

var (
	uDef        = user32.NewProc("DefWindowProcW")
	uShow       = user32.NewProc("ShowWindow")
	uPost       = user32.NewProc("PostMessageW")
	uSetPos     = user32.NewProc("SetWindowPos")
	uZoom       = user32.NewProc("IsZoomed")
	uIconic     = user32.NewProc("IsIconic")
	uGetDpi     = user32.NewProc("GetDpiForWindow")
	uForeground = user32.NewProc("SetForegroundWindow")
	uDestroy    = user32.NewProc("DestroyWindow")
	uDwmAttr    = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

type windowPoint struct{ X, Y int32 }
type windowRect struct{ L, T, R, B int32 }
type desktopMonitor struct {
	Size          uint32
	Monitor, Work windowRect
	Flags         uint32
}
type desktopMessage struct {
	Hwnd           uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          windowPoint
	Private        uint32
}
type windowClassEx struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
	SmallIcon                          uintptr
}

func winString(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
func findDesktopWindow() uintptr {
	h, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(winString(desktopClass))), 0)
	return h
}
func activateDesktopWindow() bool {
	h := findDesktopWindow()
	if h == 0 {
		return false
	}
	uPost.Call(h, wmShowDesktop, 0, 0)
	uForeground.Call(h)
	return true
}
func closeDesktopWindow() {
	if h := findDesktopWindow(); h != 0 {
		uPost.Call(h, wmClose, 0, 0)
	}
}
func monitorOf(hwnd uintptr) desktopMonitor {
	h, _, _ := user32.NewProc("MonitorFromWindow").Call(hwnd, 2)
	var m desktopMonitor
	m.Size = uint32(unsafe.Sizeof(m))
	user32.NewProc("GetMonitorInfoW").Call(h, uintptr(unsafe.Pointer(&m)))
	return m
}
func dpiOf(hwnd uintptr) int32 {
	d, _, _ := uGetDpi.Call(hwnd)
	if d == 0 {
		return 96
	}
	return int32(d)
}
func moveDesktop(hwnd uintptr, r windowRect) {
	uSetPos.Call(hwnd, 0, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x0034)
}

type desktopWindow struct {
	window                            uintptr
	web                               *edge.Chromium
	ready, closing, full, restoreZoom bool
	saved                             windowRect
}

func (d *desktopWindow) fullscreen(enter bool) {
	if enter == d.full {
		return
	}
	h := d.window
	if enter {
		zoom, _, _ := uZoom.Call(h)
		d.restoreZoom = zoom != 0
		if d.restoreZoom {
			uShow.Call(h, 9)
		}
		user32.NewProc("GetWindowRect").Call(h, uintptr(unsafe.Pointer(&d.saved)))
		d.full = true
		moveDesktop(h, monitorOf(h).Monitor)
	} else {
		d.full = false
		moveDesktop(h, d.saved)
		if d.restoreZoom {
			uShow.Call(h, 3)
		}
	}
}
func (d *desktopWindow) onSize(hwnd, kind uintptr) {
	if !d.ready {
		return
	}
	if kind == 1 {
		_ = d.web.Hide()
		return
	}
	_ = d.web.Show()
	d.web.Resize()
	if kind == 2 {
		d.web.Eval("document.documentElement.classList.add('win-maximized')")
	} else {
		d.web.Eval("document.documentElement.classList.remove('win-maximized')")
	}
}

// Only accept a small set of actions from the local, top-level UI. Never
// interpret a browser message as an arbitrary native window message or URL.
var desktopCommands = map[string]uintptr{
	"close": 1, "minimize": 2, "zoom": 3, "move": 4,
	"size-w": 10, "size-e": 11, "size-n": 12, "size-nw": 13, "size-ne": 14,
	"size-s": 15, "size-sw": 16, "size-se": 17,
}

func (d *desktopWindow) handleAction(a uintptr) {
	h := d.window
	if d.closing {
		return
	}
	switch a {
	case 1:
		uPost.Call(h, wmClose, 0, 0)
	case 2:
		uShow.Call(h, 6)
	case 3:
		if d.full {
			return
		}
		zoom, _, _ := uZoom.Call(h)
		if zoom != 0 {
			uShow.Call(h, 9)
		} else {
			uShow.Call(h, 3)
		}
	case 4, 10, 11, 12, 13, 14, 15, 16, 17:
		if d.full {
			return
		}
		down, _, _ := user32.NewProc("GetAsyncKeyState").Call(1)
		if down&0x8000 == 0 {
			return
		}
		if a == 4 {
			a = 2
		}
		var pt windowPoint
		user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
		user32.NewProc("ReleaseCapture").Call()
		pos := uint32(uint16(pt.X)) | uint32(uint16(pt.Y))<<16
		user32.NewProc("SendMessageW").Call(h, 0x00a1, a, uintptr(pos))
	}
}

func (d *desktopWindow) wndProc(hwnd uintptr, msg uint32, wp uintptr, lp unsafe.Pointer) uintptr {
	switch msg {
	case wmNCCalcSize:
		return 0
	case wmGetMinMaxInfo:
		// The popup has no Windows caption. Maximize to the monitor's work
		// area rather than hiding the taskbar or clipping on scaled monitors.
		m := monitorOf(hwnd)
		if m.Work.R <= m.Work.L {
			break
		}
		p := (*[5]windowPoint)(lp)
		p[1] = windowPoint{m.Work.R - m.Work.L, m.Work.B - m.Work.T}
		p[2] = windowPoint{m.Work.L - m.Monitor.L, m.Work.T - m.Monitor.T}
		dpi := dpiOf(hwnd)
		p[3] = windowPoint{min(420*dpi/96, p[1].X), min(490*dpi/96, p[1].Y)}
		return 0
	case wmDpiChanged:
		if d.full {
			moveDesktop(hwnd, monitorOf(hwnd).Monitor)
		} else {
			moveDesktop(hwnd, *(*windowRect)(lp))
		}
		if d.ready {
			d.web.Resize()
		}
		return 0
	case wmSize:
		d.onSize(hwnd, wp)
		return 0
	case wmMove:
		if d.ready {
			_ = d.web.NotifyParentWindowPositionChanged()
		}
	case wmFocus:
		if d.ready {
			d.web.Focus()
		}
	case wmShowDesktop:
		if icon, _, _ := uIconic.Call(hwnd); icon != 0 {
			uShow.Call(hwnd, 9)
		}
		if d.ready && !d.closing {
			_ = d.web.Show()
			d.web.Resize()
		}
		uForeground.Call(hwnd)
		return 0
	case wmDesktop:
		d.handleAction(wp)
		return 0
	case wmFull:
		d.fullscreen(wp != 0)
		return 0
	case wmClose:
		if d.closing {
			return 0
		}
		d.closing = true
		uShow.Call(hwnd, 0)
		if d.ready {
			d.web.Eval("Promise.resolve(typeof disconnect==='function'?disconnect():null).finally(()=>window.chrome.webview.postMessage('closed'))")
			time.AfterFunc(800*time.Millisecond, func() { uPost.Call(hwnd, wmFinish, 0, 0) })
		} else {
			uPost.Call(hwnd, wmFinish, 0, 0)
		}
		return 0
	case wmFinish:
		if d.closing {
			uDestroy.Call(hwnd)
		}
		return 0
	case wmDestroy:
		if d.ready {
			d.web.ShuttingDown()
			d.ready = false
		}
		user32.NewProc("PostQuitMessage").Call(0)
		return 0
	}
	r, _, _ := uDef.Call(hwnd, uintptr(msg), wp, uintptr(lp))
	return r
}

func runDesktopWindow() (ok bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer func() {
		if v := recover(); v != nil {
			log.Printf("desktop window unavailable: %v", v)
			ok = false
		}
	}()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, syscall.Errno(1)) {
		log.Printf("desktop COM: %v", err)
		return false
	}
	defer windows.CoUninitialize()
	if _, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString(""); err != nil {
		log.Printf("desktop runtime: %v", err)
		return false
	}
	lock, err := windows.CreateMutex(nil, false, winString("Local\\OlanviaUU.Desktop.2"))
	if lock != 0 {
		defer windows.CloseHandle(lock)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		for i := 0; i < 40; i++ {
			if activateDesktopWindow() {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return false
	}
	d := &desktopWindow{web: edge.NewChromium()}
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	arrow, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	icon, _, _ := user32.NewProc("LoadImageW").Call(instance, 1, 1, 0, 0, 0x8040)
	class := windowClassEx{Instance: instance, Name: winString(desktopClass), Proc: windows.NewCallback(d.wndProc), Cursor: arrow, Icon: icon, SmallIcon: icon, Background: 6}
	class.Size = uint32(unsafe.Sizeof(class))
	if atom, _, e := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		log.Printf("desktop class: %v", e)
		return false
	}
	// WS_POPUP | WS_THICKFRAME | WS_MINIMIZEBOX | WS_MAXIMIZEBOX |
	// WS_SYSMENU | WS_CLIPCHILDREN. Non-client layout is handled above.
	h, _, e := user32.NewProc("CreateWindowExW").Call(0x40000, uintptr(unsafe.Pointer(class.Name)), uintptr(unsafe.Pointer(winString("Olanvia UU"))), 0x820f0000, 0, 0, 960, 670, 0, 0, instance, 0)
	if h == 0 {
		log.Printf("desktop window: %v", e)
		return false
	}
	d.window = h
	work := monitorOf(h).Work
	dpi := dpiOf(h)
	w := min(1180*dpi/96, work.R-work.L-32)
	height := min(790*dpi/96, work.B-work.T-32)
	x, y := work.L+(work.R-work.L-w)/2, work.T+(work.B-work.T-height)/2
	moveDesktop(h, windowRect{x, y, x + w, y + height})
	corner := uint32(2)
	uDwmAttr.Call(h, 33, uintptr(unsafe.Pointer(&corner)), 4)
	// Give the frameless window the standard Windows 11 shadow and rounded corners.
	margins := [4]int32{1, 1, 1, 1}
	windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmExtendFrameIntoClientArea").Call(h, uintptr(unsafe.Pointer(&margins)))
	web := d.web
	web.DataPath = filepath.Join(configDir, "DesktopView")
	web.SetErrorCallback(func(e error) {
		if e != nil {
			log.Printf("desktop view: %v", e)
		}
	})
	web.MessageCallback = func(m string, _ *edge.ICoreWebView2, args *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		src, err := args.GetSource()
		if err != nil || src != localURL+"/" {
			return
		}
		if name, ok := strings.CutPrefix(m, "keywake:"); ok {
			if botUsername.MatchString(name) {
				_ = windows.ShellExecute(0, winString("open"), winString("https://t.me/"+name), nil, nil, 1)
			}
			return
		}
		if m == "closed" && d.closing {
			uPost.Call(h, wmFinish, 0, 0)
			return
		}
		if a, ok := desktopCommands[m]; ok {
			uPost.Call(h, wmDesktop, a, 0)
		}
	}
	web.ContainsFullScreenElementChangedCallback = func(sender *edge.ICoreWebView2, _ *edge.ICoreWebView2ContainsFullScreenElementChangedEventArgs) {
		src, err := sender.GetSource()
		if err != nil || src != localURL+"/" {
			return
		}
		full, err := sender.GetContainsFullScreenElement()
		if err != nil {
			return
		}
		var enter uintptr
		if full {
			enter = 1
		}
		uPost.Call(h, wmFull, enter, 0)
	}
	var initialized atomic.Bool
	timeout := time.AfterFunc(12*time.Second, func() {
		if !initialized.Load() {
			uPost.Call(h, wmClose, 0, 0)
		}
	})
	if !web.Embed(h) || web.GetController() == nil {
		return false
	}
	initialized.Store(true)
	timeout.Stop()
	if c := web.GetController().GetICoreWebView2Controller3(); c != nil {
		_ = c.PutShouldDetectMonitorScaleChanges(true)
	}
	if s, err := web.GetSettings(); err == nil {
		_ = s.PutIsStatusBarEnabled(false)
		_ = s.PutAreDevToolsEnabled(false)
		_ = s.PutAreDefaultContextMenusEnabled(false)
		_ = s.PutIsZoomControlEnabled(false)
		_ = s.PutAreBrowserAcceleratorKeysEnabled(false)
	}
	_ = web.AllowExternalDrag(false)
	_ = web.PutIsSwipeNavigationEnabled(false)
	_ = web.PutIsPasswordAutosaveEnabled(false)
	_ = web.PutIsGeneralAutofillEnabled(false)
	web.Init(desktopInitScript())
	d.ready = true
	web.Resize()
	web.Navigate(localURL + "/")
	uShow.Call(h, 5)
	// WM_SIZE can fire before Embed completes, while the parent is hidden.
	// Make the controller visible explicitly on the first show as well.
	_ = web.Show()
	web.Resize()
	uForeground.Call(h)
	web.Focus()
	var msg desktopMessage
	get := user32.NewProc("GetMessageW")
	translate := user32.NewProc("TranslateMessage")
	dispatch := user32.NewProc("DispatchMessageW")
	for {
		n, _, _ := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(n) <= 0 {
			break
		}
		translate.Call(uintptr(unsafe.Pointer(&msg)))
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
	runtime.KeepAlive(d)
	return true
}
