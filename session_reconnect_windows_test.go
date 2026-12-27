//go:build windows && !panellab && !linklab

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Exercise the real local handler and start/stop registration in the isolated
// test process. We never attach a socket, touch real sessions or start capture.
func TestLocalStopIsFinalAcrossTransports(t *testing.T) {
	oldBin, oldMe, oldCfg, oldDir := binDir, me, cfg, configDir
	state.Lock()
	oldActive, oldEpoch, oldPaused := state.active, state.reconnectEpoch, state.paused
	state.active, state.reconnectEpoch, state.paused = map[string]*Session{}, "", false
	state.Unlock()
	t.Cleanup(func() {
		stopAll()
		state.Lock()
		state.active, state.reconnectEpoch, state.paused = oldActive, oldEpoch, oldPaused
		state.Unlock()
		binDir, me, cfg, configDir = oldBin, oldMe, oldCfg, oldDir
	})
	binDir = filepath.Join(os.Getenv("LOCALAPPDATA"), "Olanvia")
	configDir = t.TempDir()
	if !probe().Screen {
		t.Skip("needs an attached Windows display and installed capture backend")
	}
	me = Machine{ID: "win", Host: "win.test"}
	cfg = Config{Self: "win", Machines: []Machine{me, {ID: "mac", Host: "mac.test"}}}
	h := handler(true)
	post := func(q Request) Reply {
		q.Target = "win"
		data, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, localURL+"/api", bytes.NewReader(data))
		req.Header.Set("Origin", localURL)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var reply Reply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("local response code %d", w.Code)
		}
		return reply
	}
	initial := Request{Action: "start", Transport: "ws", Height: 1080, FPS: 60, Rate: 12, View: true}
	first := post(initial)
	if first.Session == "" || first.ReconnectEpoch == "" || first.Ticket == "" {
		t.Fatal("registration failed")
	}
	post(Request{Action: "stop", Session: first.Session})
	resume := initial
	resume.ReconnectEpoch = first.ReconnectEpoch
	again := post(resume)
	if again.Session == "" || again.Ticket == first.Ticket || again.ReconnectEpoch != first.ReconnectEpoch {
		t.Fatal("transient recovery failed")
	}
	post(Request{Action: "kick"})
	for _, via := range []string{"ws", "rtc"} {
		resume.Transport = via
		r := post(resume)
		if !r.Ended || r.Session != "" || r.Ticket != "" || r.Error == "" {
			t.Fatalf("stale %s retry was not ended", via)
		}
	}
	fresh := post(initial)
	if fresh.Session == "" || fresh.ReconnectEpoch == first.ReconnectEpoch {
		t.Fatal("fresh connection rejected")
	}
	post(Request{Action: "pause"})
	post(Request{Action: "resume"})
	resume.ReconnectEpoch = fresh.ReconnectEpoch
	if !post(resume).Ended {
		t.Fatal("old session survived pause and resume")
	}
}
