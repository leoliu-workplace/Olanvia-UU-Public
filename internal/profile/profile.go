// Package profile defines the per-user configuration shared by the app and its installer.
package profile

import (
	"net/netip"
	"regexp"
	"strings"
)

type Machine struct{ ID, Name, OS, Host, IP string }
type Config struct {
	Self, Login, Secret string
	Machines            []Machine
	// Standard installs do not assume a specific companion board or display driver.
	Standard bool `json:",omitempty"`
}

var dnsName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?[.][a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?[.]ts[.]net:9460$`)
var tail = netip.MustParsePrefix("100.64.0.0/10")

func IsTailIP(s string) bool { ip, err := netip.ParseAddr(s); return err == nil && tail.Contains(ip) }

func (c Config) ValidFor(goos string) bool {
	id := map[string]string{"windows": "win", "darwin": "mac"}[goos]
	if id == "" || c.Self != id || len(c.Machines) < 1 || len(c.Machines) > 2 || len(c.Secret) < 32 || strings.TrimSpace(c.Login) == "" {
		return false
	}
	seen := map[string]bool{}
	hosts := map[string]bool{}
	ips := map[string]bool{}
	var suffix string
	for _, m := range c.Machines {
		if m.ID != "mac" && m.ID != "win" || seen[m.ID] || !dnsName.MatchString(m.Host) || hosts[m.Host] || ips[m.IP] || !IsTailIP(m.IP) {
			return false
		}
		_, domain, _ := strings.Cut(m.Host, ".")
		if suffix != "" && suffix != domain {
			return false
		}
		suffix = domain
		seen[m.ID], hosts[m.Host], ips[m.IP] = true, true, true
	}
	return seen[id]
}
