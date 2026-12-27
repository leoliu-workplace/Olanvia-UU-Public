package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoardEnrollmentReasonFilter(t *testing.T) {
	for _, state := range []string{"unavailable", "unpaired"} {
		for _, reason := range []string{"memory", "fragmented", "psram", "storage", "context", "tasks", "runtime", "address", "save", "tls"} {
			out := networkPublic(boardResponse{State: state, Reason: reason, LoginURL: "private"})
			if out.State != state || out.Reason != reason || out.QR != "" {
				t.Fatal("unexpected local reason")
			}
		}
		if out := networkPublic(boardResponse{State: state, Reason: "private"}); out.Reason != "" {
			t.Fatal("unrecognized board details must stay local")
		}
	}
	for _, state := range []string{"connected", "starting", "expired", "unsolicited"} {
		if out := networkPublic(boardResponse{State: state, Reason: "memory"}); out.Reason != "" {
			t.Fatal("unexpected diagnostic in network reply")
		}
	}
}

func TestKeyWakeRoutes(t *testing.T) {
	for action, want := range map[string]boardRoute{
		"bootStatus": onlyTailnet, "bootCheck": onlyTailnet, "bootUnlock": onlyTailnet,
		"bootJoin": onlyHomeLAN, "bootNetwork": onlyHomeLAN,
		"": noBoardRoute, "boot": noBoardRoute, "unknown": noBoardRoute,
	} {
		if boardRouteFor(action) != want {
			t.Errorf("unexpected board route for %q", action)
		}
	}
	networks := []netip.Prefix{netip.MustParsePrefix("192.168.20.5/24"), netip.MustParsePrefix("10.22.0.5/20")}
	for _, v := range []struct {
		ip string
		ok bool
	}{
		{"192.168.20.90", true}, {"10.22.0.11", true}, {"10.22.15.255", false},
		{"192.168.20.0", false}, {"192.168.20.5", false}, {"192.168.20.255", false},
		{"100.100.100.100", false}, {"127.0.0.1", false}, {"192.168.21.1", false}, {"1.2.3.4", false},
		{"fe80::2", false}, {"::1", false}, {"169.254.169.254", false},
	} {
		if got := privateBoardAddress(netip.MustParseAddr(v.ip), networks); got != v.ok {
			t.Errorf("wrong address decision %s", v.ip)
		}
	}
	name := "olanvia-keywake-012345abcdef.local"
	peer := boardNode{HostName: strings.TrimSuffix(name, ".local"), UserID: 1, Online: true, InNetworkMap: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.8.8")}}
	self := peer
	self.TailscaleIPs = []netip.Addr{netip.MustParseAddr("100.64.0.10")}
	build := func(entries ...boardNode) []byte {
		nodes := map[int]boardNode{}
		for i, p := range entries {
			nodes[i] = p
		}
		b, _ := json.Marshal(map[string]any{"BackendState": "Running", "Self": self, "Peer": nodes})
		return b
	}
	if addr, ok := pairedBoardIP(build(peer), name); !ok || addr != peer.TailscaleIPs[0] {
		t.Fatal("no paired route")
	}
	if _, ok := pairedBoardIP(build(peer, peer), name); ok {
		t.Fatal("ambiguous board")
	}
	for _, edit := range []func(*boardNode){
		func(n *boardNode) { n.UserID++ }, func(n *boardNode) { n.Expired = true }, func(n *boardNode) { n.Online = false },
		func(n *boardNode) { n.InNetworkMap = false }, func(n *boardNode) { n.HostName = "unrelated" },
		func(n *boardNode) { n.TailscaleIPs = self.TailscaleIPs }, func(n *boardNode) { n.TailscaleIPs = []netip.Addr{netip.MustParseAddr("8.8.8.8")} },
	} {
		n := peer
		edit(&n)
		if _, ok := pairedBoardIP(build(n), name); ok {
			t.Fatal("accepted invalid tailnet entry")
		}
	}
}
func TestKeyWakeAuthenticatedAPI(t *testing.T) {
	oldConfig, oldMe := cfg, me
	oldTokens := state.tokens
	t.Cleanup(func() { cfg = oldConfig; me = oldMe; state.tokens = oldTokens })
	cfg = Config{Self: "win", Login: "test-owner", Secret: strings.Repeat("test", 8), Machines: []Machine{{ID: "win", Host: "windows.test"}, {ID: "mac", Host: "mac.test"}}}
	me = cfg.Machines[0]
	state.tokens = map[string]int64{digest("test-session"): time.Now().Add(time.Hour).Unix()}
	post := func(action string, owner, paired, origin bool, path string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(Request{Action: action, Target: "mac"})
		req := httptest.NewRequest("POST", "https://windows.test"+path, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		if owner {
			req.Header.Set("Tailscale-User-Login", cfg.Login)
		}
		if paired {
			req.AddCookie(&http.Cookie{Name: "__Host-olanvia", Value: "test-session"})
		}
		if origin {
			req.Header.Set("Origin", "https://windows.test")
		}
		rec := httptest.NewRecorder()
		handler(false).ServeHTTP(rec, req)
		return rec
	}
	for _, a := range []string{"bootStatus", "bootUnlock", "bootJoin", "bootNetwork", "bootCheck"} {
		for _, v := range []struct {
			o, p, r bool
			path    string
			want    int
		}{
			{false, true, true, "/api", 403}, {true, false, true, "/api", 401}, {true, true, false, "/api", 403}, {true, true, true, "/rpc", 403},
		} {
			if got := post(a, v.o, v.p, v.r, v.path).Code; got != v.want {
				t.Fatalf("%s wanted %d got %d", a, v.want, got)
			}
		}
		if dispatch(Request{Action: a, Target: "win"}).Error == "" {
			t.Fatal("forwarding allowed")
		}
	}
	for _, a := range []string{"bootJoin", "bootNetwork", "bootCheck"} {
		if post(a, true, true, true, "/api").Code != 403 {
			t.Fatal("nonlocal enrollment")
		}
	}
	if rec := post("bootUnlock", true, true, true, "/api"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "invalid") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing consent guard")
	}
	me = cfg.Machines[1]
	if bootWake(context.Background(), Request{Action: "bootStatus", Target: "mac"}, nil).State != "useWindows" {
		t.Fatal("self-target permitted")
	}
}
func TestKeyWakeProtocol(t *testing.T) {
	// This fake endpoint has no interface to a computer, keyboard or microcontroller.
	const challenge = "0123456789abcdef0123456789abcdef"
	var posts, redirect atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RawQuery != "" {
			t.Error("malformed check")
		}
		fmt.Fprint(w, "{\"State\":\"ready\",\"Challenge\":\""+challenge+"\"}")
	})
	mux.HandleFunc("/v1/confirm", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.RawQuery != "" || r.Header.Get("X-KeyWake-Challenge") != challenge ||
			r.Header.Get("Content-Type") != "application/octet-stream" || string(b) != "0000" {
			t.Error("unexpected simulated command")
		}
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, r *http.Request) { redirect.Add(1) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	b := &boardConn{base: srv.URL, client: srv.Client()}
	b.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx := context.Background()
	if proof := checkBoardTunnel(ctx, b); proof.State != "verified" || proof.QR != "" || posts.Load() != 0 {
		t.Fatal("read-only check sent a command or exposed board data")
	}
	r, err := b.request(ctx, "", "")
	if err != nil || wakePublic(r, false).State != "ready" {
		t.Fatal("status")
	}
	for _, bad := range []string{"123", "1234567", "12 34", "1a2b", "１２３４", "\n1234"} {
		if _, err = b.request(ctx, bad, challenge); err == nil {
			t.Fatal("malformed code was sent")
		}
	}
	if _, err = b.request(ctx, "0000", "stale"); err == nil {
		t.Fatal("invalid proof")
	}
	if _, err = b.request(ctx, "0000", challenge); err == nil || posts.Load() != 1 || redirect.Load() != 0 {
		t.Fatal("retried or redirected")
	}
	// Untrusted certificate must not cause a downgrade to plaintext.
	untrusted := &boardConn{base: srv.URL, client: &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}}
	if _, err = untrusted.request(ctx, "", ""); err == nil {
		t.Fatal("untrusted test board")
	}
	remain := 3
	tests := []struct {
		r    boardResponse
		ok   bool
		want string
	}{
		{boardResponse{State: "ready"}, false, "unknown"},
		{r, true, "unknown"},
		{boardResponse{State: "sent"}, false, "unknown"},
		{boardResponse{State: "sent"}, true, "sent"},
		{boardResponse{State: "wrong", Remaining: &remain}, true, "wrong"},
		{boardResponse{State: "wrong"}, true, "unknown"},
		{boardResponse{State: "unsolicited"}, true, "unknown"},
	}
	for _, v := range tests {
		result := wakePublic(v.r, v.ok)
		j, _ := json.Marshal(result)
		if result.State != v.want || strings.Contains(string(j), challenge) {
			t.Fatal("unfiltered response")
		}
	}
}
func TestKeyWakeLoginBounds(t *testing.T) {
	for _, bad := range []string{"http://login.tailscale.com/a/abcd", "https://login.tailscale.com.evil.test/a/abcdefg", "https://login.tailscale.com/a/aa?bad=aaa", "https://login.tailscale.com/a/../bad", "https://user@login.tailscale.com/a/abcd"} {
		if v := networkPublic(boardResponse{State: "login", LoginURL: bad}); v.QR != "" || v.State == "login" {
			t.Fatal("unsafe login URL")
		}
	}
	good := networkPublic(boardResponse{State: "login", LoginURL: "https://login.tailscale.com/a/example-unusable"})
	if !strings.HasPrefix(good.QR, "data:image/png;base64,") {
		t.Fatal("expected encoded local QR")
	}
}

// Joining the coordination service is not a substitute for the authenticated
// status reply. Never expose a proof or a login URL from this read-only path.
func TestKeyWakeTunnelProof(t *testing.T) {
	for _, tc := range []struct {
		reply string
		want  string
	}{
		{`{"State":"active"}`, "verified"},
		{`{"State":"ready","Challenge":"abababababababababababababababab"}`, "verified"},
		{`{"State":"ready"}`, "unavailable"},
		{`{"State":"connected"}`, "unavailable"},
		{`{"State":"sent"}`, "unavailable"},
		{`{"State":"login","LoginURL":"https://login.tailscale.com/a/only-a-fixture"}`, "unavailable"},
		{`not a reply`, "noTunnel"},
	} {
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/status" || r.ContentLength != 0 || r.Header.Get("X-KeyWake-Challenge") != "" {
				t.Error("unexpected method or credential in status request")
			}
			fmt.Fprint(w, tc.reply)
		}))
		b := &boardConn{client: srv.Client(), base: srv.URL}
		got := checkBoardTunnel(context.Background(), b)
		srv.Close()
		if got.State != tc.want || got.QR != "" || calls.Load() != 1 {
			t.Fatalf("check returned %v", got.State)
		}
	}
}
