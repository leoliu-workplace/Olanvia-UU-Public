package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleHostBoundary(t *testing.T) {
	oldConfig, oldMachine, oldDir := cfg, me, configDir
	defer func() { cfg, me, configDir = oldConfig, oldMachine, oldDir }()
	configDir = t.TempDir()
	me = Machine{ID: "win", Host: "pc.sample.ts.net:9460", Name: "PC", IP: "100.64.0.1", OS: "Windows"}
	cfg = Config{Self: "win", Login: "person@example.test", Standard: true, Secret: token(32), Machines: []Machine{me}}
	if !cfg.ValidFor("windows") || cfg.ValidFor("darwin") {
		t.Fatal("unexpected single-host validation")
	}
	post := func(local bool, path, action string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(Request{Action: action, Target: "win"})
		origin := "https://" + me.Host
		if local {
			origin = localURL
		}
		r := httptest.NewRequest("POST", origin+path, strings.NewReader(string(b)))
		r.Header.Set("Origin", origin)
		r.Header.Set("Tailscale-User-Login", cfg.Login)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Olanvia-Peer", cfg.Secret)
		w := httptest.NewRecorder()
		handler(local).ServeHTTP(w, r)
		return w
	}
	w := post(true, "/api", "list")
	var result struct {
		Self    string
		Devices []Device
		KeyWake bool
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Devices) != 1 || result.Self != "win" || result.KeyWake {
		t.Fatal("bad single-host response")
	}
	if strings.Count(w.Header().Get("Content-Security-Policy"), "wss://") != 1 {
		t.Fatal("unexpected websocket destination")
	}
	if post(false, "/rpc", "status").Code != 403 || post(false, "/api", "list").Code != 401 || post(true, "/api", "bootStatus").Code != 403 {
		t.Fatal("unexpected authority")
	}
	if post(true, "/api", "pairing").Code != 200 {
		t.Fatal("pairing must be available on the local desktop")
	}
}

func TestFastAndSlowDevices(t *testing.T) {
	machines := []Machine{{ID: "mac"}, {ID: "win"}}
	for _, slow := range []int{0, 1} {
		var calls atomic.Int32
		unlocked := make(chan struct{})
		var preview []Device
		get := func(ctx context.Context, q Request) Reply {
			calls.Add(1)
			if q.Target == machines[slow].ID {
				select {
				case <-unlocked:
				case <-ctx.Done():
					return Reply{}
				}
				return Reply{}
			}
			return Reply{Device: &Device{Online: true, Pending: true, Machine: Machine{ID: "unexpected"}}}
		}
		ctx, stop := context.WithTimeout(context.Background(), time.Second)
		final := list(ctx, machines, "win", get, time.Millisecond, func(ds []Device) {
			preview = ds
			close(unlocked)
		})
		stop()
		if len(preview) != 2 || !preview[slow].Pending || preview[slow].Online || !preview[1-slow].Online || preview[1-slow].Pending || preview[1-slow].ID != machines[1-slow].ID {
			t.Fatal("partial list incorrect or overwritten")
		}
		if len(final) != 2 || final[slow].Pending || final[slow].Online || !final[1-slow].Online || calls.Load() != 2 {
			t.Fatal("duplicate request, wrong order or stale state")
		}
	}
	fast := func(context.Context, Request) Reply { return Reply{Device: &Device{Online: true}} }
	shouldNotStream := func([]Device) { t.Fatal("unexpected partial result") }
	if len(list(context.Background(), machines, "win", fast, time.Second, shouldNotStream)) != 2 {
		t.Fatal("dual-host list incomplete")
	}
	if len(list(context.Background(), machines[:1], "mac", fast, 0, shouldNotStream)) != 1 {
		t.Fatal("single-host list incomplete")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := list(ctx, machines, "win", func(ctx context.Context, _ Request) Reply { <-ctx.Done(); return Reply{} }, 0, shouldNotStream); len(got) > 0 && got[0].Online {
		t.Fatal("canceled probe returned online")
	}
}
