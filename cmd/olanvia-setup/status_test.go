package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (snapshot, serveConfig) {
	t.Helper()
	var s snapshot
	const suffix = "sample.ts.net"
	s.BackendState = "Running"
	s.CurrentTailnet.MagicDNSEnabled = true
	s.CurrentTailnet.MagicDNSSuffix = suffix
	s.Self = node{ID: "n1", UserID: 7, OS: "windows", HostName: "PC", DNSName: "pc." + suffix + ".", TailscaleIPs: []string{"fd7a:115c:a1e0::1", "100.64.0.1"}}
	s.User = map[string]struct{ LoginName string }{"7": {"person@example.test"}}
	s.Peer = map[string]node{"p": {ID: "n2", UserID: 7, Online: true, InNetworkMap: true, OS: "macOS", HostName: "Workstation", DNSName: "desktop." + suffix + ".", TailscaleIPs: []string{"100.64.0.2"}}}
	s.CertDomains = []string{"pc." + suffix}
	return s, serveConfig{}
}
func encode(v any) []byte { b, _ := json.Marshal(v); return b }
func TestDiscovery(t *testing.T) {
	s, _ := fixture(t)
	for _, tc := range []struct {
		mode, platform, ip string
		pair               bool
	}{
		{"single", "windows", "", false}, {"auto", "windows", "", true}, {"specific", "windows", "100.64.0.2", true}, {"single-mac", "darwin", "", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			copy := s
			if tc.platform == "darwin" {
				copy.Self = s.Peer["p"]
				copy.Peer = nil
				copy.CertDomains = []string{"desktop.sample.ts.net"}
			}
			p, e := discover(encode(copy), []byte("null"), tc.platform, tc.ip, tc.pair)
			if e != nil || p.served || (p.paired != nil) != tc.pair || !p.config(strings.Repeat("a", 32)).ValidFor(tc.platform) {
				t.Fatal(e)
			}
			if tc.pair && p.paired.IP != "100.64.0.2" {
				t.Fatal("unexpected peer")
			}
		})
	}
}
func TestUntrustedOrAmbiguousPeers(t *testing.T) {
	yesterday := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name   string
		change func(*node)
	}{
		{"other owner", func(n *node) { n.UserID++ }}, {"shared device", func(n *node) { n.AltSharerUserID = 9 }},
		{"tagged", func(n *node) { n.Tags = []string{"tag:lab"} }}, {"offline", func(n *node) { n.Online = false }},
		{"expired", func(n *node) { n.KeyExpiry = &yesterday }}, {"expired flag", func(n *node) { n.Expired = true }},
		{"removed", func(n *node) { n.InNetworkMap = false }}, {"same host", func(n *node) { n.ID = "n1" }},
		{"foreign domain", func(n *node) { n.DNSName = "mac.other.ts.net." }}, {"LAN", func(n *node) { n.TailscaleIPs = []string{"192.0.2.1"} }},
		{"unsupported", func(n *node) { n.OS = "Linux" }}, {"bad label", func(n *node) { n.DNSName = "mac; x.sample.ts.net." }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, sc := fixture(t)
			n := s.Peer["p"]
			tc.change(&n)
			s.Peer["p"] = n
			if _, err := discover(encode(s), encode(sc), "windows", "", true); err == nil {
				t.Fatal("unexpected peer accepted")
			}
		})
	}
	s, _ := fixture(t)
	n := s.Peer["p"]
	n.ID = "n3"
	n.TailscaleIPs = []string{"100.64.0.3"}
	n.DNSName = "extra.sample.ts.net."
	s.Peer["q"] = n
	if _, e := discover(encode(s), []byte("{}"), "windows", "", true); e == nil {
		t.Fatal("must not choose an arbitrary Mac")
	}
	if p, e := discover(encode(s), []byte("{}"), "windows", "100.64.0.3", true); e != nil || p.paired.IP != "100.64.0.3" {
		t.Fatal(e)
	}
	for _, bad := range []string{"-oProxyCommand=bad", "someone@somewhere", "user name", "test;echo", "../name", "x\nbad", ""} {
		if macUserPattern.MatchString(bad) {
			t.Fatal("invalid short name")
		}
	}
}
func TestRejectFailedPrerequisites(t *testing.T) {
	for _, change := range []func(*snapshot){
		func(s *snapshot) { s.BackendState = "Stopped" }, func(s *snapshot) { s.CurrentTailnet.MagicDNSEnabled = false },
		func(s *snapshot) { s.CertDomains = nil }, func(s *snapshot) { s.Self.UserID = 0 }, func(s *snapshot) { s.User = nil },
		func(s *snapshot) { s.Self.DNSName = "invalid." }, func(s *snapshot) { s.CurrentTailnet.MagicDNSSuffix = "another.ts.net" },
	} {
		s, _ := fixture(t)
		change(&s)
		if _, e := discover(encode(s), []byte("{}"), "windows", "", false); e == nil {
			t.Error("missing prerequisite accepted")
		}
	}
}
func TestServePortOwnership(t *testing.T) {
	const host = "pc.sample.ts.net:9460"
	const normal = `{"TCP":{"9460":{"HTTPS":true}},"Web":{"pc.sample.ts.net:9460":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:9461"}}}}}`
	if v, e := checkServe([]byte(normal), host); e != nil || !v {
		t.Fatal(e)
	}
	if v, e := checkServe([]byte(`{"TCP":{"443":{"HTTPS":true}},"AllowFunnel":{"pc.sample.ts.net:443":true}}`), host); e != nil || v {
		t.Fatal(e)
	}
	for _, data := range []string{
		"{", strings.Replace(normal, "9461", "1234", 1), strings.Replace(normal, "pc.sample", "other.sample", 1),
		strings.Replace(normal, "HTTPS", "HTTP", 1), strings.Replace(normal, `"Handlers":{`, `"Handlers":{"/other":{"Text":"test"},`, 1),
		`{"TCP":{"9460":{"TCPForward":"localhost:22"}}}`,
		`{"AllowFunnel":{"pc.sample.ts.net:9460":true}}`,
		`{"Foreground":{"x":` + normal + "}}",
	} {
		if _, e := checkServe([]byte(data), host); e == nil {
			t.Error("unsafe port accepted")
		}
	}
}
func TestConfigNoClobber(t *testing.T) {
	s, _ := fixture(t)
	p, e := discover(encode(s), []byte("{}"), "windows", "", false)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "profile", "config.json")
	a := p.config(strings.Repeat("x", 32))
	if err := storeNew(path, a); err != nil {
		t.Fatal(err)
	}
	if storeNew(path, p.config(strings.Repeat("y", 32))) == nil {
		t.Fatal("overwrote existing config")
	}
	c, e := readLocal(path, p, "windows")
	if e != nil || c.Secret != a.Secret || !c.Standard {
		t.Fatal("setup should reuse the existing configuration")
	}
	before, _ := os.ReadFile(path)
	p.login = "other@example.test"
	if _, e = readLocal(path, p, "windows"); e == nil {
		t.Fatal("accepted switched account")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("config changed")
	}
}
