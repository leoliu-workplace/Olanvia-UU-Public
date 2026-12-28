package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"olanvia.local/remote/internal/profile"

	"github.com/skip2/go-qrcode"
)

//go:embed web/*
var assets embed.FS

const localURL = "http://127.0.0.1:9462"

type Machine = profile.Machine
type Config = profile.Config
type Panel struct {
	ID                           string
	Width, Height, Hz, Left, Top int
	Primary                      bool
	PointWidth                   int `json:",omitempty"`
	PointHeight                  int `json:",omitempty"`
}
type Display struct {
	AutoFit             bool `json:",omitempty"`
	Panels              []Panel
	Extendable, Managed bool
	Headless            bool   `json:",omitempty"`
	ManagedID           string `json:",omitempty"`
	Screen              bool   `json:"screen"`
	Input               bool   `json:"input"`
	Width               int    `json:"width"`
	Height              int    `json:"height"`
	Hz                  int    `json:"hz"`
}
type Device struct {
	Machine
	Display
	Online, Busy, Paused, Controlled bool
	Sessions                         int
	Encoder, Transport               string
	Ping                             int64
	Pending                          bool `json:",omitempty"`
}
type Request struct {
	Fit                                          *displaySize `json:",omitempty"`
	CrossPanel                                   string       `json:",omitempty"`
	Action, Target, SDP, Session, Transport, PIN string
	Panel                                        string
	ReconnectEpoch                               string `json:",omitempty"`
	Height, FPS, Rate                            int
	View                                         bool
	// Optional capabilities. An older receiver must still get an embedded pointer.
	LocalCursor, LowDelay bool
	PanelCursor           bool
	Timing, StableDetail  bool
	InputVersion          int
	Keyboard              int `json:",omitempty"`
	Adaptive              bool
	Confirmed             bool
}
type Reply struct {
	CrossPanel                  *Panel  `json:",omitempty"`
	Device                      *Device `json:",omitempty"`
	SDP, Session, Ticket, Error string  `json:",omitempty"`
	LocalCursor                 bool    `json:",omitempty"`
	PanelCursor                 bool    `json:",omitempty"`
	InputVersion                int     `json:",omitempty"`
	Keyboard                    int     `json:",omitempty"`
	ReconnectEpoch              string  `json:",omitempty"`
	Ended                       bool    `json:",omitempty"`
}

var cfg Config
var me Machine
var configDir, binDir string
var client = &http.Client{Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second}, Timeout: 9 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var state struct {
	sync.Mutex
	active                       map[string]*Session
	lastPrimaryEnd, lastExtraEnd time.Time
	reconnectEpoch               string
	paused                       bool
	pin, qr                      string
	until                        time.Time
	failed                       int
	block                        time.Time
	tokens                       map[string]int64
}

func configPath() string {
	if s := os.Getenv("OLANVIA_CONFIG"); s != "" {
		return s
	}
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "Olanvia")
}
func token(n int) string {
	v := make([]byte, n)
	if _, e := rand.Read(v); e != nil {
		panic(e)
	}
	return base64.RawURLEncoding.EncodeToString(v)
}
func digest(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }
func eq(a, b string) bool    { return a != "" && hmac.Equal([]byte(a), []byte(b)) }
func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func writeSetting(name string, data []byte) error {
	f, err := os.CreateTemp(configDir, ".setting-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(configDir, name))
}
func saveTokens() error {
	b, _ := json.Marshal(state.tokens)
	return writeSetting("devices.json", b)
}
func newPIN() {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	state.pin = fmt.Sprintf("%06d", n)
	state.qr = token(32)
	state.until = time.Now().Add(5 * time.Minute)
}
func allowed(r *http.Request, local bool) bool {
	if local {
		return true
	}
	c, err := r.Cookie("__Host-olanvia")
	if err != nil {
		return false
	}
	state.Lock()
	defer state.Unlock()
	return state.tokens[digest(c.Value)] > time.Now().Unix()
}
func pair(w http.ResponseWriter, p string) (bool, error) {
	state.Lock()
	defer state.Unlock()
	now := time.Now()
	if now.Before(state.block) || now.After(state.until) {
		return false, nil
	}
	if !eq(p, state.pin) && !eq(p, state.qr) {
		state.failed++
		if state.failed >= 5 {
			state.block = now.Add(time.Minute)
			state.failed = 0
			newPIN()
		}
		return false, nil
	}
	state.failed = 0
	t := token(32)
	if state.tokens == nil {
		state.tokens = make(map[string]int64)
	}
	for k, v := range state.tokens {
		if v <= now.Unix() {
			delete(state.tokens, k)
		}
	}
	state.tokens[digest(t)] = now.Add(30 * 24 * time.Hour).Unix()
	if err := saveTokens(); err != nil {
		delete(state.tokens, digest(t))
		return false, err
	}
	newPIN()
	http.SetCookie(w, &http.Cookie{Name: "__Host-olanvia", Value: t, Secure: true, HttpOnly: true, Path: "/", SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600})
	return true, nil
}
func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func imageDataURL(png []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}
func fail(w http.ResponseWriter, n int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(n)
	jsonOut(w, Reply{Error: msg})
}
func target(id string) (Machine, bool) {
	for _, m := range cfg.Machines {
		if id == m.ID {
			return m, true
		}
	}
	return Machine{}, false
}
func browserOrigin(s string) bool {
	if s == localURL {
		return true
	}
	for _, m := range cfg.Machines {
		if s == "https://"+m.Host {
			return true
		}
	}
	return false
}
func localDevice() Device {
	d := Device{Machine: me, Display: probe(), Online: true}
	state.Lock()
	defer state.Unlock()
	d.Paused = state.paused
	d.Sessions = len(state.active)
	d.Busy = len(state.active) >= 3
	for _, a := range state.active {
		d.Controlled = d.Controlled || !a.opt.View
		d.Encoder = a.getEncoder()
		d.Transport = a.opt.Transport
	}
	return d
}
func dispatch(q Request) Reply {
	switch q.Action {
	case "status":
		d := localDevice()
		return Reply{Device: &d}
	case "start":
		return start(q)
	case "extend", "unextend":
		state.Lock()
		locked := state.paused
		state.Unlock()
		if locked {
			return Reply{Error: "被控端已暂停"}
		}
		if q.Action == "extend" && q.Fit != nil && !q.Fit.valid() {
			return Reply{Error: "请重新选择扩展屏比例"}
		}
		if err := extension(q.Action == "extend", q.Fit); err != nil {
			return Reply{Error: err.Error()}
		}
		d := localDevice()
		return Reply{Device: &d}
	case "stop":
		state.Lock()
		s := state.active[q.Session]
		state.Unlock()
		if s != nil && eq(s.id, q.Session) {
			s.close()
		}
		return Reply{}
	}
	return Reply{Error: "无效操作"}
}
func call(ctx context.Context, q Request) Reply {
	m, ok := target(q.Target)
	if !ok {
		return Reply{Error: "未知设备"}
	}
	if q.Target == cfg.Self {
		return dispatch(q)
	}
	b, _ := json.Marshal(q)
	r, err := http.NewRequestWithContext(ctx, "POST", "https://"+m.Host+"/rpc", bytes.NewReader(b))
	if err != nil {
		return Reply{Error: "地址有误"}
	}
	r.Header.Set("X-Olanvia-Peer", cfg.Secret)
	r.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(r)
	if err != nil {
		log.Printf("peer %s: %v", m.ID, err)
		return Reply{Error: "设备暂时无法连接"}
	}
	defer resp.Body.Close()
	var a Reply
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&a) != nil {
		return Reply{Error: "设备身份校验失败"}
	}
	return a
}

// Return one complete list for all clients. A new client may also consume
// one early snapshot when only one host is slow. Both snapshots share the
// same authorization, status requests and deadline. Never cache privileges.
func list(ctx context.Context, machines []Machine, self string, status func(context.Context, Request) Reply, after time.Duration, early func([]Device)) []Device {
	type result struct {
		index  int
		device Device
	}
	ds := make([]Device, len(machines))
	ready := make(chan result, len(ds))
	for index, m := range machines {
		ds[index] = Device{Machine: m, Pending: true}
		go func() {
			d := Device{Machine: m}
			ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			before := time.Now()
			a := status(ctx, Request{Action: "status", Target: m.ID})
			if a.Device != nil {
				d = *a.Device
				d.Machine, d.Pending = m, false
				if m.ID != self {
					d.Ping = time.Since(before).Milliseconds()
				}
			}
			ready <- result{index, d}
		}()
	}
	var timer <-chan time.Time
	if early != nil && len(ds) > 1 {
		t := time.NewTimer(after)
		defer t.Stop()
		timer = t.C
	}
	usable := false
	for pending := len(ds); pending > 0; {
		select {
		case <-ctx.Done():
			return nil
		case <-timer:
			timer = nil
		case r := <-ready:
			ds[r.index] = r.device
			usable = usable || r.device.Online
			pending--
		}
		if early != nil && timer == nil && pending > 0 && usable {
			early(append([]Device(nil), ds...))
			early = nil
		}
	}
	return ds
}

func deviceList(w http.ResponseWriter, r *http.Request, local bool) {
	body := func(ds []Device) map[string]any {
		return map[string]any{"Self": me.ID, "Local": local, "Devices": ds, "URL": "https://" + me.Host, "KeyWake": len(cfg.Machines) == 2 && !cfg.Standard}
	}
	var early func([]Device)
	streamed := false
	if f, ok := w.(http.Flusher); ok && r.Header.Get("Accept") == "application/x-ndjson, application/json" {
		early = func(ds []Device) {
			streamed = true
			w.Header().Set("Content-Type", "application/x-ndjson")
			if json.NewEncoder(w).Encode(body(ds)) == nil {
				f.Flush()
			}
		}
	}
	ds := list(r.Context(), cfg.Machines, me.ID, call, 80*time.Millisecond, early)
	if r.Context().Err() != nil {
		return
	}
	if streamed {
		_ = json.NewEncoder(w).Encode(body(ds))
		return
	}
	jsonOut(w, body(ds))
}
func handler(local bool) http.Handler {
	root, _ := fs.Sub(assets, "web")
	files := http.FileServer(http.FS(root))
	var hosts strings.Builder
	for _, m := range cfg.Machines {
		hosts.WriteString(" wss://" + m.Host)
	}
	csp := "default-src 'self'; connect-src 'self'" + hosts.String() + " ws://127.0.0.1:9462; img-src 'self' data:; style-src 'self' 'unsafe-inline'; media-src 'self' blob:; frame-ancestors 'none'; object-src 'none'; base-uri 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", csp)
		if local {
			if r.Host != "127.0.0.1:9462" || r.Header.Get("X-Forwarded-For") != "" {
				http.Error(w, "local only", 403)
				return
			}
		} else if !eq(r.Header.Get("Tailscale-User-Login"), cfg.Login) || r.Host != me.Host {
			http.Error(w, "仅限已配置的 Tailscale 账户", 403)
			return
		}
		if r.URL.Path == "/stream" {
			if !browserOrigin(r.Header.Get("Origin")) {
				fail(w, 403, "来源不匹配")
				return
			}
			socket(w, r)
			return
		}
		if r.URL.Path != "/api" && r.URL.Path != "/rpc" {
			if r.Method != "GET" && r.Method != "HEAD" {
				w.WriteHeader(405)
				return
			}
			files.ServeHTTP(w, r)
			return
		}
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			fail(w, 405, "需要 JSON POST")
			return
		}
		var q Request
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 192<<10)).Decode(&q) != nil {
			fail(w, 400, "请求格式有误")
			return
		}
		if r.URL.Path == "/rpc" {
			if local || len(cfg.Machines) != 2 || q.Target != me.ID || !eq(r.Header.Get("X-Olanvia-Peer"), cfg.Secret) {
				fail(w, 403, "对端身份不符")
				return
			}
			jsonOut(w, dispatch(q))
			return
		}
		expected := "https://" + me.Host
		if local {
			expected = localURL
		}
		if r.Header.Get("Origin") != expected {
			fail(w, 403, "来源不匹配")
			return
		}
		if q.Action == "pair" && !local {
			ok, err := pair(w, q.PIN)
			if err != nil {
				fail(w, 500, "无法保存配对，请检查主机可用空间及权限。")
				return
			}
			if !ok {
				fail(w, 403, "配对码无效或已过期。连续输错 5 次请等待 1 分钟。")
				return
			}
			jsonOut(w, Reply{})
			return
		}
		if !allowed(r, local) {
			fail(w, 401, "请先配对这台设备")
			return
		}
		if (cfg.Standard || len(cfg.Machines) != 2) && strings.HasPrefix(q.Action, "boot") {
			fail(w, 403, "此安装未配置开机解锁硬件")
			return
		}
		switch q.Action {
		case "timing":
			if !local {
				fail(w, 403, "仅能在本机查看实时性能")
				return
			}
			jsonOut(w, liveTimings())
		case "bootNetwork", "bootJoin", "bootCheck":
			if !local {
				fail(w, 403, "仅能在 Windows 本机配对 KeyWake")
				return
			}
			jsonOut(w, boardNetwork(r.Context(), q))
		case "bootStatus", "bootUnlock":
			jsonOut(w, bootWake(r.Context(), q, func() bool { return allowed(r, local) }))
		case "list":
			deviceList(w, r, local)
		case "start", "stop", "extend", "unextend":
			q.PIN = ""
			q.Confirmed = false
			jsonOut(w, call(r.Context(), q))
		case "logout":
			if c, e := r.Cookie("__Host-olanvia"); e == nil {
				state.Lock()
				delete(state.tokens, digest(c.Value))
				err := saveTokens()
				state.Unlock()
				http.SetCookie(w, &http.Cookie{Name: "__Host-olanvia", Value: "", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
				if err != nil {
					fail(w, 500, "已退出本机，但主机未能保存撤销记录。请在主机检查存储后重新撤销配对。")
					return
				}
			}
			jsonOut(w, Reply{})
		default:
			if !local {
				fail(w, 403, "请在电脑端进行操作")
				return
			}
			state.Lock()
			switch q.Action {
			case "pairing":
				if time.Now().After(state.until) {
					newPIN()
				}
				link := "https://" + me.Host + "/#pair=" + state.qr
				png, _ := qrcode.Encode(link, qrcode.Medium, 320)
				jsonOut(w, map[string]any{"PIN": state.pin, "Expires": state.until.Unix(), "QR": imageDataURL(png)})
			case "pause", "resume":
				paused := q.Action == "pause"
				if err := writeSetting("paused", []byte(fmt.Sprint(paused))); err != nil {
					if paused {
						state.paused = true
					}
					fail(w, 500, "无法保存访问设置，请检查本机磁盘及权限。")
					break
				}
				state.paused = paused
				jsonOut(w, Reply{})
			case "revoke":
				state.tokens = map[string]int64{}
				err := saveTokens()
				newPIN()
				if err != nil {
					fail(w, 500, "已暂时撤销连接，但未能保存。请在重启前检查存储并重新撤销。")
					break
				}
				jsonOut(w, Reply{})
			case "kick":
				jsonOut(w, Reply{})
			default:
				fail(w, 400, "未知操作")
			}
			state.Unlock()
			if q.Action == "kick" || q.Action == "pause" || q.Action == "revoke" {
				stopAll()
			}
		}
	})
}
func serve(ln net.Listener, local bool) {
	server := http.Server{Handler: handler(local), ReadHeaderTimeout: 9 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 75 * time.Second, MaxHeaderBytes: 32 << 10}
	if e := server.Serve(ln); !errors.Is(e, http.ErrServerClosed) {
		log.Fatal(e)
	}
}
func main() {
	configDir = configPath()
	exe, _ := os.Executable()
	binDir = filepath.Dir(exe)
	must(os.MkdirAll(configDir, 0700))
	if f, e := os.OpenFile(filepath.Join(configDir, "remote.log"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600); e == nil {
		log.SetOutput(f)
	}
	if runtime.GOOS == "windows" && len(os.Args) == 2 && os.Args[1] == "--window" {
		showWindow()
		return
	}
	b, e := os.ReadFile(filepath.Join(configDir, "config.json"))
	must(e)
	must(json.Unmarshal(b, &cfg))
	var ok bool
	me, ok = target(cfg.Self)
	if !ok || !cfg.ValidFor(runtime.GOOS) {
		log.Fatal("invalid host configuration")
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:9462")
	if e != nil {
		if runtime.GOOS == "windows" {
			showWindow()
		}
		return
	}
	backend, e := net.Listen("tcp4", "127.0.0.1:9461")
	must(e)
	state.active = make(map[string]*Session)
	state.tokens = map[string]int64{}
	if t, e := os.ReadFile(filepath.Join(configDir, "devices.json")); e == nil {
		if json.Unmarshal(t, &state.tokens) != nil || state.tokens == nil {
			state.tokens = map[string]int64{}
		}
	}
	p, _ := os.ReadFile(filepath.Join(configDir, "paused"))
	state.paused = string(p) == "true"
	log.Printf("Olanvia started %s", me.ID)
	go serve(backend, false)
	go serve(ln, true)
	desktop()
}
