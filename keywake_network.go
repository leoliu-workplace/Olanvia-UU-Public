package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
)

type boardNode struct {
	HostName                      string
	UserID                        uint64
	Online, Expired, InNetworkMap bool
	TailscaleIPs                  []netip.Addr
}

// A remote address can only come from the installed Tailscale client's
// live map. This lookup is a routing hint. mTLS verifies the actual board.
func pairedBoardIP(raw []byte, fqdn string) (netip.Addr, bool) {
	var s struct {
		BackendState string
		Self         boardNode
		Peer         map[string]boardNode
	}
	var candidate netip.Addr
	if !wakeName.MatchString(fqdn) || len(raw) > maxPathStatus || json.Unmarshal(raw, &s) != nil ||
		s.BackendState != "Running" || s.Self.UserID == 0 || s.Self.Expired || !s.Self.Online {
		return candidate, false
	}
	for _, entry := range s.Peer {
		if !strings.EqualFold(entry.HostName, strings.TrimSuffix(fqdn, ".local")) {
			continue
		}
		if entry.UserID != s.Self.UserID || !entry.InNetworkMap || entry.Expired || !entry.Online || candidate.IsValid() {
			return netip.Addr{}, false
		}
		for _, addr := range entry.TailscaleIPs {
			if !tailIPv4.Contains(addr) {
				continue
			}
			if candidate.IsValid() {
				return netip.Addr{}, false
			}
			candidate = addr
		}
		if !candidate.IsValid() {
			return netip.Addr{}, false
		}
	}
	for _, self := range s.Self.TailscaleIPs {
		if self == candidate {
			return netip.Addr{}, false
		}
	}
	return candidate, candidate.IsValid()
}

func tailnetBoard(ctx context.Context, name string) (netip.Addr, bool) {
	ctx, cancel := context.WithTimeout(ctx, 1600*time.Millisecond)
	defer cancel()
	cmd := pathStatusCommand(ctx)
	if cmd == nil || len(cmd.Args) < 2 || cmd.Args[len(cmd.Args)-1] != "--active" {
		return netip.Addr{}, false
	}
	// A newly booted node may not have exchanged traffic with this client.
	cmd.Args = cmd.Args[:len(cmd.Args)-1]
	var out pathOutput
	cmd.Stdout = &out
	defer func() { clear(out.data) }()
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return netip.Addr{}, false
	}
	return pairedBoardIP(out.data, name)
}

var loginURL = regexp.MustCompile("^https://login[.]tailscale[.]com/a/[A-Za-z0-9_-]{4,200}$")

type networkReply struct {
	State  string
	QR     string `json:",omitempty"`
	Reason string `json:",omitempty"`
}

func networkPublic(r boardResponse) networkReply {
	switch r.State {
	case "connected", "starting", "expired":
		return networkReply{State: r.State}
	case "unpaired", "unavailable":
		// A paired board may report a bounded reason to the local enrollment
		// dialog. Never propagate its raw diagnostics, identifiers or URLs.
		out := networkReply{State: r.State}
		switch r.Reason {
		case "memory", "fragmented", "psram", "storage", "context", "tasks", "runtime", "address", "save", "tls":
			out.Reason = r.Reason
		}
		return out
	case "login":
		if loginURL.MatchString(r.LoginURL) {
			png, err := qrcode.Encode(r.LoginURL, qrcode.Medium, 320)
			if err == nil {
				return networkReply{State: "login", QR: imageDataURL(png)}
			}
		}
		return networkReply{State: "unavailable", Reason: "address"}
	}
	return networkReply{State: "unavailable"}
}

// Verify the paired board through its tailnet address only. The check never
// confirms a challenge and never forwards the board's private response.
func checkBoardTunnel(ctx context.Context, board *boardConn) networkReply {
	r, err := board.request(ctx, "", "")
	if err != nil {
		return networkReply{State: "noTunnel"}
	}
	switch wakePublic(r, false).State {
	case "ready", "active", "waiting", "usb", "caps", "disabled", "setup", "cooldown", "storage", "busy":
		return networkReply{State: "verified"}
	}
	return networkReply{State: "unavailable"}
}

func boardNetwork(ctx context.Context, q Request) networkReply {
	if me.ID != "win" || q.Target != "mac" || (q.Action != "bootNetwork" && q.Action != "bootJoin" && q.Action != "bootCheck") ||
		(q.Action == "bootJoin") != q.Confirmed || q.PIN != "" {
		return networkReply{State: "unavailable"}
	}
	if !keyWakeGate.TryLock() {
		return networkReply{State: "busy"}
	}
	defer keyWakeGate.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	board, why := connectKeyWake(ctx, q.Action)
	if board == nil {
		return networkReply{State: why}
	}
	defer board.client.CloseIdleConnections()
	if q.Action == "bootCheck" {
		return checkBoardTunnel(ctx, board)
	}
	path, method := "/v1/network", http.MethodGet
	if q.Action == "bootJoin" {
		path, method = "/v1/join", http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, board.base+path, nil)
	if err != nil {
		return networkReply{State: "unavailable"}
	}
	r, err := board.exchange(req)
	if err != nil {
		return networkReply{State: "unreachable"}
	}
	return networkPublic(r)
}
