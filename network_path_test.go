package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestParseTailPair(t *testing.T) {
	for _, c := range []struct {
		local, remote string
		ok            bool
	}{
		{"100.64.0.1", "100.64.0.2", true},
		{"::ffff:100.64.0.1", "100.64.0.2", true},
		{"fd7a:115c:a1e0::1", "fd7a:115c:a1e0::2", true},
		{"100.64.0.1", "100.64.0.1", false},
		{"100.64.0.1", "100.128.0.1", false},
		{"100.64.0.1", "100.64.0.2:41641", false},
		{"100.64.0.1", "device.local", false},
		{"100.64.0.1", "fd7a:115c:a1e0::2", false},
		{"192.168.0.1", "100.64.0.2", false},
		{"", "", false},
	} {
		if _, ok := parseTailPair(c.local, c.remote); ok != c.ok {
			t.Errorf("invalid pair decision for %q -> %q", c.local, c.remote)
		}
	}
}

func TestPathFromStatus(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	pair, _ := parseTailPair("100.64.0.1", "100.64.0.2")
	for _, tc := range []struct {
		name, want string
		change     func(map[string]any)
	}{
		{"home DERP and active private endpoint", "direct-private", nil},
		{"public endpoint", "direct-public", func(p map[string]any) { p["CurAddr"] = "203.0.113.42:41641" }},
		{"IPv6 private endpoint", "direct-private", func(p map[string]any) { p["CurAddr"] = "[fd00::5]:41641" }},
		{"IPv4-mapped private endpoint", "direct-private", func(p map[string]any) { p["CurAddr"] = "[::ffff:10.1.1.1]:41641" }},
		{"peer relay not home DERP", "peer-relay", func(p map[string]any) { p["CurAddr"] = ""; p["PeerRelay"] = "[fd00::5]:41641:vni:42" }},
		{"active DERP", "derp", func(p map[string]any) { p["CurAddr"] = "" }},
		{"no known route", unknownPath, func(p map[string]any) { p["CurAddr"] = ""; p["Relay"] = "" }},
		{"unconfirmed DERP", unknownPath, func(p map[string]any) { p["CurAddr"] = ""; delete(p, "PeerRelay") }},
		{"home DERP on inactive node", unknownPath, func(p map[string]any) { p["Active"] = false; p["CurAddr"] = "" }},
		{"two routes", unknownPath, func(p map[string]any) { p["PeerRelay"] = "10.0.0.1:41641:vni:1" }},
		{"bad relay", unknownPath, func(p map[string]any) { p["CurAddr"] = ""; p["PeerRelay"] = "bad" }},
		{"missing direct field", unknownPath, func(p map[string]any) { delete(p, "CurAddr") }},
		{"bad direct", unknownPath, func(p map[string]any) { p["CurAddr"] = "invalid:abc" }},
		{"zero port", unknownPath, func(p map[string]any) { p["CurAddr"] = "172.20.0.1:0" }},
		{"loopback", unknownPath, func(p map[string]any) { p["CurAddr"] = "127.0.0.1:41641" }},
		{"inner address", unknownPath, func(p map[string]any) { p["CurAddr"] = "100.64.0.2:41641" }},
		{"no last write", unknownPath, func(p map[string]any) { delete(p, "LastWrite") }},
		{"old traffic", unknownPath, func(p map[string]any) { p["LastWrite"] = now.Add(-31 * time.Second) }},
		{"inactive", unknownPath, func(p map[string]any) { p["Active"] = false }},
		{"offline", unknownPath, func(p map[string]any) { p["Online"] = false }},
		{"expired", unknownPath, func(p map[string]any) { p["Expired"] = true }},
		{"different owner", unknownPath, func(p map[string]any) { p["UserID"] = 2 }},
		{"absent from map", unknownPath, func(p map[string]any) { p["InNetworkMap"] = false }},
		{"not tracked", unknownPath, func(p map[string]any) { p["InMagicSock"] = false }},
		{"no substring or allowed route matching", unknownPath, func(p map[string]any) {
			p["TailscaleIPs"] = []string{"100.64.0.20"}
			p["AllowedIPs"] = []string{"100.64.0.2/32"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := map[string]any{"UserID": 1, "TailscaleIPs": []string{"fd7a:115c:a1e0::2", "100.64.0.2"}, "Online": true, "Active": true, "InNetworkMap": true, "InMagicSock": true, "CurAddr": "192.168.0.3:41641", "Relay": "test", "PeerRelay": "", "LastWrite": now}
			if tc.change != nil {
				tc.change(p)
			}
			peers := map[string]any{"target": p, "other": map[string]any{"TailscaleIPs": []string{"100.64.0.20"}, "Active": true}}
			self := map[string]any{"Online": true, "UserID": 1, "TailscaleIPs": []netip.Addr{pair.local}}
			status := map[string]any{"BackendState": "Running", "Self": self, "Peer": peers}
			check := func(want string) {
				t.Helper()
				b, err := json.Marshal(status)
				if err != nil {
					t.Fatal(err)
				}
				if got := pathFromStatus(b, pair, now); got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
			}
			check(tc.want)
			peers["duplicate"] = p
			check(unknownPath)
			delete(peers, "duplicate")
			status["BackendState"] = "Stopped"
			check(unknownPath)
			status["BackendState"] = "Running"
			self["TailscaleIPs"] = []string{"100.64.0.20"}
			check(unknownPath)
		})
	}
}

func TestPathStatusBounds(t *testing.T) {
	var output pathOutput
	if n, err := output.Write(make([]byte, maxPathStatus)); n != maxPathStatus || err != nil {
		t.Fatal("failed in-bounds output")
	}
	if n, err := output.Write([]byte{1}); n != 0 || err == nil || len(output.data) != maxPathStatus {
		t.Fatal("accepted oversized output")
	}
	for _, data := range [][]byte{nil, []byte("not json"), make([]byte, maxPathStatus+1)} {
		if pathFromStatus(data, tailPair{}, time.Now()) != unknownPath {
			t.Fatal("invalid status yielded a path")
		}
	}
}

func TestNetworkPathCommandAndCancellation(t *testing.T) {
	// The tests only inspect command construction. They never start the CLI.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := pathStatusCommand(ctx)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if cmd == nil || !filepath.IsAbs(cmd.Path) || !slices.Equal(cmd.Args[1:], []string{"status", "--json", "--active"}) || cmd.WaitDelay == 0 {
			t.Fatal("unexpected diagnostic command")
		}
		if runtime.GOOS == "windows" {
			if !strings.HasSuffix(strings.ToLower(cmd.Path), `\tailscale\tailscale.exe`) ||
				reflect.ValueOf(cmd.SysProcAttr).Elem().FieldByName("CreationFlags").Uint()&0x08000000 == 0 {
				t.Fatal("Windows CLI must never open a console")
			}
		} else if !slices.Contains(cmd.Env, "TAILSCALE_BE_CLI=1") {
			t.Fatal("macOS CLI mode missing")
		}
	}
	if _, ok := selectedTailPair(nil); ok {
		t.Fatal("missing PC accepted")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchNetworkPath(ctx, new(webrtc.PeerConnection), func(string) { t.Error("published result after cancellation") })
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop on cancellation")
	}
}
