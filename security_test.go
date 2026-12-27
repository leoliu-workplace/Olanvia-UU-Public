package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAccessBoundary(t *testing.T) {
	configDir = t.TempDir()
	me = Machine{ID: "win", Host: "win.test.ts.net:9460"}
	cfg = Config{Self: "win", Login: "owner@example.test", Secret: token(32), Machines: []Machine{me, {ID: "mac", Host: "mac.test.ts.net:9460"}}}
	state.active = map[string]*Session{}
	state.tokens = map[string]int64{}
	state.paused = false
	state.block = time.Time{}
	state.failed = 0
	newPIN()
	req := func(local bool, action, host, login, origin, pin string, c *http.Cookie) *httptest.ResponseRecorder {
		b, _ := json.Marshal(Request{Action: action, PIN: pin})
		r := httptest.NewRequest("POST", "http://"+host+"/api", strings.NewReader(string(b)))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Tailscale-User-Login", login)
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		handler(local).ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, n int) {
		t.Helper()
		if w.Code != n {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	host := me.Host
	origin := "https://" + host
	check(req(false, "list", host, "", origin, "", nil), 403)
	check(req(false, "list", host, cfg.Login, origin, "", nil), 401)
	check(req(false, "pair", host, cfg.Login, "https://evil.invalid", state.pin, nil), 403)
	check(req(true, "pairing", "evil.invalid", cfg.Login, localURL, "", nil), 403)
	check(req(true, "pairing", "127.0.0.1:9462", "", localURL, "", nil), 200)
	pin := state.pin
	w := req(false, "pair", host, cfg.Login, origin, pin, nil)
	check(w, 200)
	c := w.Result().Cookies()[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("insecure cookie")
	}
	check(req(false, "pair", host, cfg.Login, origin, pin, nil), 403)
	check(req(false, "pairing", host, cfg.Login, origin, "", c), 403)
	check(req(false, "pause", host, cfg.Login, origin, "", c), 403)
	check(req(false, "logout", host, cfg.Login, origin, "", c), 200)
	check(req(false, "list", host, cfg.Login, origin, "", c), 401)
	for i := 0; i < 5; i++ {
		check(req(false, "pair", host, cfg.Login, origin, "not-a-pin", nil), 403)
	}
	check(req(false, "pair", host, cfg.Login, origin, state.pin, nil), 403)
}
func TestViewOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sent := 0
	s := &Session{ctx: ctx, cancel: cancel, opt: Request{View: true}, control: func(e Event) { sent++ }}
	s.push(Event{T: "button", Down: true})
	s.push(Event{T: "key", Code: "MetaLeft", Down: true})
	s.push(Event{T: "text", Text: "hi"})
	if sent != 0 {
		t.Fatal("viewer can inject input")
	}
	s.opt.View = false
	for _, b := range []string{"{\"t\":\"button\",\"b\":5}", "{\"t\":\"move\",\"x\":2}", "{\"t\":\"unknown\"}"} {
		s.receive([]byte(b), nil)
	}
	if sent != 0 {
		t.Fatal("invalid input accepted")
	}
	s.receive([]byte("{\"t\":\"move\",\"x\":0.2,\"y\":0.5}"), nil)
	if sent != 1 {
		t.Fatal("valid input rejected")
	}
}
func TestRejectInvalidProfile(t *testing.T) {
	if start(Request{Transport: "ws", Height: 4320, FPS: 300, Rate: 800}).Error == "" {
		t.Fatal("out-of-range settings allowed")
	}
}
