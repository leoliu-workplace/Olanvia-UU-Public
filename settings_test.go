package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDevicePairingPersistence(t *testing.T) {
	oldDir := configDir
	oldTokens, oldPIN, oldQR, oldUntil, oldBlock, oldBad := state.tokens, state.pin, state.qr, state.until, state.block, state.failed
	defer func() {
		configDir = oldDir
		state.tokens, state.pin, state.qr, state.until, state.block, state.failed = oldTokens, oldPIN, oldQR, oldUntil, oldBlock, oldBad
	}()
	base := t.TempDir()
	configDir = filepath.Join(base, "non-existent")
	state.tokens = nil
	state.block = time.Time{}
	newPIN()
	previous := state.pin
	rec := httptest.NewRecorder()
	if ok, err := pair(rec, previous); ok || err == nil || len(state.tokens) != 0 || len(rec.Result().Cookies()) != 0 {
		t.Fatal("broken storage must not grant a browser token")
	}
	if state.pin != previous {
		t.Fatal("failed write consumed pairing code")
	}
	configDir = base
	second := httptest.NewRecorder()
	if ok, err := pair(second, previous); !ok || err != nil {
		t.Fatal("cannot retry pairing")
	}
	if len(second.Result().Cookies()) != 1 || len(state.tokens) != 1 {
		t.Fatal("incorrect pairing count")
	}
	if _, err := os.Stat(filepath.Join(base, "devices.json")); err != nil {
		t.Fatal(err)
	}
	if err := writeSetting("paused", []byte("true")); err != nil {
		t.Fatal(err)
	}
	if err := writeSetting("paused", []byte("false")); err != nil {
		t.Fatal(err)
	}
	if value, err := os.ReadFile(filepath.Join(base, "paused")); err != nil || string(value) != "false" {
		t.Fatal("stale access switch")
	}
	if leftovers, _ := filepath.Glob(filepath.Join(base, ".setting-*")); len(leftovers) > 0 {
		t.Fatal("temporary file left behind")
	}
}
