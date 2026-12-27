package profile

import (
	"strings"
	"testing"
)

func TestHostBoundaries(t *testing.T) {
	a := Machine{ID: "win", IP: "100.64.0.1", Host: "pc.sample.ts.net:9460"}
	b := Machine{ID: "mac", IP: "100.64.0.2", Host: "mac.sample.ts.net:9460"}
	c := Config{Self: "win", Login: "user@example.test", Secret: strings.Repeat("a", 32), Machines: []Machine{a, b}}
	if !c.ValidFor("windows") || c.ValidFor("darwin") {
		t.Fatal("platform mismatch")
	}
	for _, host := range []string{"localhost:9460", "example.test", "mac.sample.ts.net:443", "mac.other.ts.net:9460", "bad'; script-src *.sample.ts.net:9460", a.Host} {
		c.Machines[1].Host = host
		if c.ValidFor("windows") {
			t.Error("accepted unsafe destination")
		}
	}
	c.Machines = []Machine{a, b}
	c.Machines[1].IP = a.IP
	if c.ValidFor("windows") {
		t.Error("duplicate endpoint")
	}
	c.Machines = []Machine{a}
	c.Machines[0].IP = "192.0.2.1"
	if c.ValidFor("windows") {
		t.Error("non-tail address")
	}
}
