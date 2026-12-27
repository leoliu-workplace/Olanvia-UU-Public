package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Only a Windows companion can reach the board while the Mac is at preboot.
// UI calls go through the authenticated Olanvia origin. There is no general
// URL, key input or peer-RPC forwarding facility here.
var (
	wakeName      = regexp.MustCompile(`^olanvia-keywake-[a-f0-9]{12}\.local$`)
	wakeCode      = regexp.MustCompile(`^[0-9]{4,6}$`)
	wakeChallenge = regexp.MustCompile(`^[a-f0-9]{32}$`)
	keyWakeGate   sync.Mutex
	nextWake      time.Time
)

type wakeReply struct {
	State     string
	Remaining *int `json:",omitempty"`
}
type boardResponse struct {
	State     string
	Reason    string
	Challenge string
	LoginURL  string
	Remaining *int
}

func privateBoardAddress(ip netip.Addr, locals []netip.Prefix) bool {
	ip = ip.Unmap()
	if !ip.Is4() || !ip.IsPrivate() || ip.IsLoopback() {
		return false
	}
	for _, network := range locals {
		if network.Addr().Is4() && network.Addr().IsPrivate() && network.Bits() >= 8 &&
			network.Bits() <= 30 && network.Contains(ip) && network.Addr() != ip && network.Masked().Addr() != ip {
			raw := ip.As4()
			mask := uint32(1)<<(32-network.Bits()) - 1
			if binary.BigEndian.Uint32(raw[:])&mask != mask {
				return true
			}
		}
	}
	return false
}
func boardEndpoint(ctx context.Context, name string, override string) (string, error) {
	if !wakeName.MatchString(name) {
		return "", errors.New("invalid board name")
	}
	var addresses []netip.Addr
	if override != "" {
		ip, err := netip.ParseAddr(override)
		if err != nil {
			return "", err
		}
		addresses = []netip.Addr{ip}
	} else {
		var err error
		addresses, err = net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
		if err != nil {
			return "", err
		}
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "", err
	}
	var locals []netip.Prefix
	for _, addr := range addrs {
		if p, err := netip.ParsePrefix(addr.String()); err == nil {
			locals = append(locals, p)
		}
	}
	for _, ip := range addresses {
		if privateBoardAddress(ip, locals) {
			return net.JoinHostPort(ip.Unmap().String(), "9480"), nil
		}
	}
	return "", errors.New("keywake requires a local network route")
}

type boardConn struct {
	client *http.Client
	base   string
}

type boardRoute uint8

const (
	noBoardRoute boardRoute = iota
	onlyHomeLAN
	onlyTailnet
)

// Enrollment runs from the local Windows companion on the home LAN. Never
// fall back to mDNS or a LAN override for the normal check or a PIN request.
func boardRouteFor(action string) boardRoute {
	switch action {
	case "bootNetwork", "bootJoin":
		return onlyHomeLAN
	case "bootCheck", "bootStatus", "bootUnlock":
		return onlyTailnet
	}
	return noBoardRoute
}

func connectKeyWake(ctx context.Context, action string) (*boardConn, string) {
	route := boardRouteFor(action)
	if route == noBoardRoute {
		return nil, "invalid"
	}
	dir := filepath.Join(configDir, "KeyWake")
	board, err := os.ReadFile(filepath.Join(dir, "device.pem"))
	if err != nil {
		return nil, "notConfigured"
	}
	config, err := boardTLS(dir, board)
	if err != nil {
		return nil, "identity"
	}
	name := config.ServerName
	var addr string
	switch route {
	case onlyTailnet:
		if ip, ok := tailnetBoard(ctx, name); ok {
			addr = net.JoinHostPort(ip.String(), "9480")
		} else {
			return nil, "notVisible"
		}
	case onlyHomeLAN:
		override, _ := os.ReadFile(filepath.Join(dir, "address.txt"))
		addr, err = boardEndpoint(ctx, name, strings.TrimSpace(string(override)))
		if err != nil {
			return nil, "unreachable"
		}
	}
	tr := &http.Transport{
		Proxy: nil, DisableCompression: true, MaxConnsPerHost: 1, MaxIdleConnsPerHost: 1,
		TLSClientConfig:     config,
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 4 * time.Second,
		MaxResponseHeaderBytes: 4096,
	}
	c := &http.Client{Transport: tr, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &boardConn{client: c, base: "https://" + addr}, ""
}

func boardTLS(dir string, board []byte) (*tls.Config, error) {
	roots := x509.NewCertPool()
	issuer, err := os.ReadFile(filepath.Join(dir, "issuer.pem"))
	if err != nil || !roots.AppendCertsFromPEM(issuer) {
		return nil, errors.New("no board issuer")
	}
	leaf, rest := pem.Decode(board)
	if leaf == nil || leaf.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("invalid board identity")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "name.txt"))
	name := strings.TrimSpace(string(raw))
	if err != nil || !wakeName.MatchString(name) {
		return nil, errors.New("invalid board identity")
	}
	cert, err := x509.ParseCertificate(leaf.Bytes)
	if err != nil {
		return nil, err
	}
	if _, err = cert.Verify(x509.VerifyOptions{DNSName: name, Roots: roots}); err != nil {
		return nil, err
	}
	id, err := wakeIdentity(dir)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: name,
		Certificates: []tls.Certificate{id}, VerifyConnection: func(c tls.ConnectionState) error {
			if len(c.PeerCertificates) < 1 || !bytes.Equal(c.PeerCertificates[0].Raw, cert.Raw) {
				return errors.New("wrong board identity")
			}
			return nil
		}}, nil
}
func (b *boardConn) request(ctx context.Context, pin, challenge string) (boardResponse, error) {
	var result boardResponse
	method, path := http.MethodGet, "/v1/status"
	var payload io.Reader
	if pin != "" {
		if !wakeCode.MatchString(pin) || !wakeChallenge.MatchString(challenge) {
			return result, errors.New("invalid authorization")
		}
		method, path = http.MethodPost, "/v1/confirm"
		data := []byte(pin)
		defer clear(data)
		payload = bytes.NewReader(data)
	}
	r, err := http.NewRequestWithContext(ctx, method, b.base+path, payload)
	if err != nil {
		return result, err
	}
	if pin != "" {
		// Never put secrets in a URL and never replay a submission on a
		// redirect, reconnect or ambiguous transport error.
		r.GetBody = nil
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-KeyWake-Challenge", challenge)
	}
	return b.exchange(r)
}
func (b *boardConn) exchange(r *http.Request) (boardResponse, error) {
	var result boardResponse
	res, err := b.client.Do(r)
	if err != nil {
		return result, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return result, errors.New("board response rejected")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 512))
	if err != nil || len(body) >= 512 || json.Unmarshal(body, &result) != nil {
		return boardResponse{}, errors.New("invalid board response")
	}
	return result, nil
}
func wakePublic(r boardResponse, confirmed bool) wakeReply {
	switch r.State {
	case "usb", "caps", "active", "cooldown", "busy", "disabled", "storage", "expired", "waiting", "wiped", "setup":
		return wakeReply{State: r.State}
	case "ready":
		if !confirmed && wakeChallenge.MatchString(r.Challenge) {
			return wakeReply{State: "ready"}
		}
	case "sent":
		if confirmed {
			return wakeReply{State: "sent"}
		}
	case "wrong":
		if confirmed && r.Remaining != nil && *r.Remaining >= 0 && *r.Remaining <= 4 {
			return wakeReply{State: "wrong", Remaining: r.Remaining}
		}
	}
	return wakeReply{State: "unknown"}
}

func bootWake(ctx context.Context, q Request, authorized func() bool) wakeReply {
	confirm := q.Action == "bootUnlock"
	if q.Target != "mac" || me.ID != "win" {
		return wakeReply{State: "useWindows"}
	}
	if (confirm && (!q.Confirmed || !wakeCode.MatchString(q.PIN))) ||
		(!confirm && (q.Action != "bootStatus" || q.Confirmed || q.PIN != "")) {
		return wakeReply{State: "invalid"}
	}
	if !keyWakeGate.TryLock() {
		return wakeReply{State: "busy"}
	}
	defer keyWakeGate.Unlock()
	state.Lock()
	paused := state.paused
	state.Unlock()
	if paused {
		return wakeReply{State: "paused"}
	}
	if time.Now().Before(nextWake) {
		return wakeReply{State: "cooldown"}
	}
	ctx, cancel := context.WithTimeout(ctx, 8500*time.Millisecond)
	defer cancel()
	// Do not equate an unavailable remote service with a locked computer.
	// The board also checks the fresh USB telemetry and physical keyboard.
	probeCtx, end := context.WithTimeout(ctx, 1700*time.Millisecond)
	result := call(probeCtx, Request{Action: "status", Target: "mac"})
	end()
	if result.Device != nil && result.Device.Online {
		return wakeReply{State: "online"}
	}
	board, why := connectKeyWake(ctx, q.Action)
	if board == nil {
		return wakeReply{State: why}
	}
	defer board.client.CloseIdleConnections()
	ready, err := board.request(ctx, "", "")
	if err != nil {
		return wakeReply{State: "unreachable"}
	}
	status := wakePublic(ready, false)
	if !confirm || status.State != "ready" {
		return status
	}
	state.Lock()
	paused = state.paused
	state.Unlock()
	if paused || ctx.Err() != nil || authorized == nil || !authorized() {
		return wakeReply{State: "expired"}
	}
	nextWake = time.Now().Add(10 * time.Second)
	reply, err := board.request(ctx, q.PIN, ready.Challenge)
	if err != nil {
		return wakeReply{State: "unknown"}
	}
	return wakePublic(reply, true)
}
