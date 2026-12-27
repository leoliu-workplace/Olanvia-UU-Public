package main

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	unknownPath   = "unknown"
	maxPathStatus = 512 << 10
)

var (
	tailIPv4 = netip.MustParsePrefix("100.64.0.0/10")
	tailIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

type tailPair struct{ local, remote netip.Addr }

// The selected remote endpoint is supplied by ICE after authentication,
// never by the browser's signalling payload or a caller-provided CLI argument.
func selectedTailPair(pc *webrtc.PeerConnection) (tailPair, bool) {
	if pc == nil || pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
		return tailPair{}, false
	}
	sctp := pc.SCTP()
	if sctp == nil || sctp.Transport() == nil || sctp.Transport().ICETransport() == nil {
		return tailPair{}, false
	}
	pair, err := sctp.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil ||
		pair.Local.Protocol != webrtc.ICEProtocolUDP || pair.Remote.Protocol != webrtc.ICEProtocolUDP ||
		pair.Local.Typ == webrtc.ICECandidateTypeRelay || pair.Remote.Typ == webrtc.ICECandidateTypeRelay {
		return tailPair{}, false
	}
	return parseTailPair(pair.Local.Address, pair.Remote.Address)
}

func parseTailPair(local, remote string) (tailPair, bool) {
	a, _ := netip.ParseAddr(local)
	b, _ := netip.ParseAddr(remote)
	a, b = a.Unmap(), b.Unmap()
	if a == b || !((tailIPv4.Contains(a) && tailIPv4.Contains(b)) || (tailIPv6.Contains(a) && tailIPv6.Contains(b))) {
		return tailPair{}, false
	}
	return tailPair{a, b}, true
}

// Decode only the fields needed for one decision. Never log process output,
// identity, addresses or errors, which can include private network information.
type pathPeer struct {
	TailscaleIPs                                       []netip.Addr
	UserID                                             uint64
	Online, Active, InNetworkMap, InMagicSock, Expired bool
	LastWrite                                          time.Time
	CurAddr, PeerRelay                                 *string
	Relay                                              string
}

func pathFromStatus(data []byte, pair tailPair, now time.Time) string {
	var status struct {
		BackendState string
		Self         pathPeer
		Peer         map[string]pathPeer
	}
	if len(data) > maxPathStatus || json.Unmarshal(data, &status) != nil || status.BackendState != "Running" ||
		status.Self.UserID == 0 || !status.Self.Online || status.Self.Expired ||
		!slices.Contains(status.Self.TailscaleIPs, pair.local) || slices.Contains(status.Self.TailscaleIPs, pair.remote) {
		return unknownPath
	}
	var match pathPeer
	found := false
	for _, peer := range status.Peer {
		if !slices.Contains(peer.TailscaleIPs, pair.remote) {
			continue
		}
		if found || peer.UserID != status.Self.UserID {
			return unknownPath
		}
		match, found = peer, true
	}
	// Active alone may include stale writes for minutes. A live session has
	// ongoing traffic even when the captured desktop is completely static.
	age := now.Sub(match.LastWrite)
	if !found || !match.Active || !match.Online || match.Expired || !match.InNetworkMap || !match.InMagicSock ||
		age < 0 || age > 30*time.Second || match.CurAddr == nil || match.PeerRelay == nil {
		return unknownPath
	}
	// Mirror tailscale's status.go precedence, except ambiguous or malformed
	// fields always fail closed. Relay alone is only the home DERP region.
	direct, relay := *match.CurAddr, *match.PeerRelay
	if direct != "" && relay != "" {
		return unknownPath
	}
	if direct == "" && relay == "" {
		if strings.TrimSpace(match.Relay) != "" {
			return "derp"
		}
		return unknownPath
	}
	if relay != "" {
		ep, vni, ok := strings.Cut(relay, ":vni:")
		if !ok {
			return unknownPath
		}
		if _, err := strconv.ParseUint(vni, 10, 24); err != nil {
			return unknownPath
		}
		direct = ep
	}
	ap, err := netip.ParseAddrPort(direct)
	ip := ap.Addr().Unmap()
	if err != nil || ap.Port() == 0 || !ip.IsGlobalUnicast() || ip.Zone() != "" {
		return unknownPath
	}
	if relay != "" {
		return "peer-relay"
	}
	// A private outer endpoint does not establish that two devices share a LAN.
	if tailIPv4.Contains(ip) || tailIPv6.Contains(ip) {
		return unknownPath
	}
	if ip.IsPrivate() {
		return "direct-private"
	}
	return "direct-public"
}

type pathOutput struct{ data []byte }

func (w *pathOutput) Write(b []byte) (int, error) {
	if len(b) > maxPathStatus-len(w.data) {
		return 0, io.ErrShortBuffer
	}
	w.data = append(w.data, b...)
	return len(b), nil
}

func pathStatusCommand(ctx context.Context) *exec.Cmd {
	const mac = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
	var path string
	switch runtime.GOOS {
	case "windows":
		root := os.Getenv("ProgramFiles")
		if !filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 {
			return nil
		}
		path = filepath.Join(root, "Tailscale", "tailscale.exe")
	case "darwin":
		path = mac
	default:
		return nil
	}
	cmd := exec.CommandContext(ctx, path, "status", "--json", "--active")
	cmd.WaitDelay = 250 * time.Millisecond
	if runtime.GOOS == "windows" {
		// SysProcAttr.CreationFlags exists only in Windows builds. Never start
		// a console if the platform does not expose CREATE_NO_WINDOW.
		cmd.SysProcAttr = new(syscall.SysProcAttr)
		flags := reflect.ValueOf(cmd.SysProcAttr).Elem().FieldByName("CreationFlags")
		if !flags.CanSet() || flags.Kind() != reflect.Uint32 {
			return nil
		}
		flags.SetUint(0x08000000)
	} else {
		// The macOS GUI and CLI share an executable.
		cmd.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1")
	}
	return cmd
}

func queryNetworkPath(ctx context.Context, pair tailPair) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := pathStatusCommand(ctx)
	if cmd == nil {
		return unknownPath
	}
	var out pathOutput
	cmd.Stdout = &out
	defer func() { clear(out.data) }()
	if cmd.Run() != nil || ctx.Err() != nil {
		return unknownPath
	}
	return pathFromStatus(out.data, pair, time.Now())
}

// Run off the media path, once per authenticated WebRTC session. Defer the
// first read until after startup and revalidate the selected pair after I/O.
func watchNetworkPath(ctx context.Context, pc *webrtc.PeerConnection, publish func(string)) {
	if pc == nil || publish == nil {
		return
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		switch pc.ConnectionState() {
		case webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateFailed:
			return
		}
		path := unknownPath
		if pair, ok := selectedTailPair(pc); ok {
			path = queryNetworkPath(ctx, pair)
			if current, ok := selectedTailPair(pc); !ok || current != pair {
				path = unknownPath
			}
		}
		if ctx.Err() != nil {
			return
		}
		if path != last {
			publish(path)
			last = path
		}
		timer.Reset(12 * time.Second)
	}
}
