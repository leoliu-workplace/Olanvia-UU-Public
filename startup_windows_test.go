//go:build windows && startlab

package main

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// Diagnostics only. No capture is authorized by this test. The local offer
// is never connected, and no remote IP or SDP is written to logs.
func TestWindowsStartLab(t *testing.T) {
	binDir = filepath.Join(os.Getenv("LOCALAPPDATA"), "Olanvia")
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range addresses {
		p, err := netip.ParsePrefix(v.String())
		if err == nil && tailIPv4.Contains(p.Addr()) {
			me = Machine{ID: "win", IP: p.Addr().String()}
			break
		}
	}
	if me.IP == "" {
		t.Skip("No Tailscale interface")
	}
	if platformICE(net.ParseIP(me.IP)) == nil {
		t.Skip("No eligible bound interface")
	}
	b, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err = b.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	if _, err = b.CreateDataChannel("control", nil); err != nil {
		t.Fatal(err)
	}
	offer, err := b.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	state.active = map[string]*Session{}
	state.paused = false
	for i := 0; i < 4; i++ {
		now := time.Now()
		panels := monitors()
		monitorsTime := time.Since(now)
		if len(panels) < 1 {
			t.Fatal("no display")
		}
		now = time.Now()
		d := probe()
		probeTime := time.Since(now)
		if !d.Screen {
			t.Skip("No capture configured")
		}
		now = time.Now()
		r := start(Request{Action: "start", Target: "win", Panel: panels[0].ID, Transport: "rtc",
			View: true, Height: 1080, FPS: 60, Adaptive: true, LowDelay: true, Rate: 12, SDP: offer.SDP})
		elapsed := time.Since(now)
		if r.Error != "" {
			t.Fatal(r.Error)
		}
		state.Lock()
		s := state.active[r.Session]
		state.Unlock()
		if s == nil || s.started.Load() {
			t.Fatal("unexpected stream")
		}
		if i == 0 {
			s.close()
		} else {
			defer s.close()
		}
		count := 0
		for _, line := range strings.Split(r.SDP, "\n") {
			if strings.HasPrefix(line, "a=candidate:") {
				f := strings.Fields(line)
				if len(f) < 8 || f[4] != me.IP || !strings.EqualFold(f[2], "udp") || f[7] != "host" {
					t.Fatal("unexpected candidate in answer")
				}
				count++
			}
		}
		if count == 0 || s.estimatedBPS() != 12_000_000 {
			t.Fatal("missing candidate or uninitialized bandwidth estimate")
		}
		t.Logf("monitors=%v probe=%v answer=%v", monitorsTime, probeTime, elapsed)
	}
	state.Lock()
	count := len(state.active)
	state.Unlock()
	if count != 3 {
		t.Fatal("expected three independent view-only negotiations")
	}
}
