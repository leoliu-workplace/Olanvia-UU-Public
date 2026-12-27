// The installer reads only the current profile. It has no login, logout,
// Funnel, route, DNS, ACL or account-switching operations.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"olanvia.local/remote/internal/profile"
)

const (
	proxy     = "http://127.0.0.1:9461"
	appOrigin = "http://127.0.0.1:9462"
)

type node struct {
	ID, HostName, DNSName, OS     string
	UserID, AltSharerUserID       uint64
	Online, Expired, InNetworkMap bool
	KeyExpiry                     *time.Time
	Tags, TailscaleIPs            []string
}
type snapshot struct {
	BackendState   string
	Self           node
	Peer           map[string]node
	CurrentTailnet struct {
		MagicDNSEnabled bool
		MagicDNSSuffix  string
	}
	CertDomains []string
	User        map[string]struct{ LoginName string }
}
type serveConfig struct {
	TCP map[string]struct {
		HTTPS, HTTP bool
		TCPForward  string
	}
	Web map[string]struct {
		Handlers map[string]struct {
			Proxy      string
			Path, Text string
		}
	}
	AllowFunnel map[string]bool
	Foreground  map[string]json.RawMessage
}
type plan struct {
	login  string
	self   profile.Machine
	paired *profile.Machine
	served bool
}

func cli(args ...string) ([]byte, error) {
	path := "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
	if runtime.GOOS == "windows" {
		root := os.Getenv("ProgramFiles")
		if !filepath.IsAbs(root) {
			return nil, errors.New("找不到 Program Files")
		}
		path = filepath.Join(root, "Tailscale", "tailscale.exe")
	}
	if f, err := os.Stat(path); err != nil || !f.Mode().IsRegular() {
		return nil, errors.New("请先安装并运行官方 Tailscale 客户端。下载 https://tailscale.com/download")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	if runtime.GOOS == "darwin" {
		cmd.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1")
	}
	raw, e := cmd.Output()
	if e != nil || len(raw) > 16<<20 {
		return nil, errors.New("Tailscale 命令失败。检查本机客户端、登录状态及 Serve 权限")
	}
	return raw, nil
}

func machine(n node, uid uint64, expectedOS string) (profile.Machine, error) {
	var m profile.Machine
	if n.ID == "" || uid == 0 || n.UserID != uid || n.Expired || n.AltSharerUserID != 0 || len(n.Tags) > 0 ||
		(n.KeyExpiry != nil && !n.KeyExpiry.After(time.Now())) {
		return m, errors.New("需要同一账号拥有、未过期、未打标签的个人设备")
	}
	switch {
	case expectedOS == "windows" && strings.EqualFold(n.OS, "windows"):
		m.ID = "win"
		m.OS = "Windows"
	case expectedOS == "darwin" && (strings.EqualFold(n.OS, "macOS") || strings.EqualFold(n.OS, "darwin")):
		m.ID = "mac"
		m.OS = "macOS"
	default:
		return m, errors.New("设备系统与安装包不符")
	}
	for _, addr := range n.TailscaleIPs {
		if profile.IsTailIP(addr) {
			m.IP = addr
			break
		}
	}
	if m.IP == "" {
		return m, errors.New("没有找到 Tailscale IPv4 地址")
	}
	m.Name = strings.TrimSpace(n.HostName)
	if m.Name == "" {
		m.Name = m.OS
	}
	m.Host = strings.TrimSuffix(strings.ToLower(n.DNSName), ".") + ":9460"
	return m, nil
}

func checkServe(raw []byte, host string) (bool, error) {
	var cfg serveConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return false, errors.New("无法读取 Tailscale Serve 配置")
	}
	conflict := errors.New("9460 已被其他服务占用或允许公网访问。已保留原配置，请由网络管理员检查")
	for name, on := range cfg.AllowFunnel {
		if on && strings.HasSuffix(name, ":9460") {
			return false, conflict
		}
	}
	for _, sub := range cfg.Foreground {
		active, err := checkServe(sub, host)
		if err != nil || active {
			return false, conflict
		}
	}
	tcp, taken := cfg.TCP["9460"]
	for name := range cfg.Web {
		if strings.HasSuffix(name, ":9460") && (!taken || !strings.EqualFold(name, host)) {
			return false, conflict
		}
	}
	if !taken {
		return false, nil
	}
	routes := cfg.Web[host].Handlers
	route := routes["/"]
	if !tcp.HTTPS || tcp.HTTP || tcp.TCPForward != "" || len(routes) != 1 || route.Proxy != proxy || route.Text != "" || route.Path != "" {
		return false, conflict
	}
	return true, nil
}

func discover(raw, serve []byte, platform, macIP string, link bool) (plan, error) {
	var s snapshot
	var p plan
	if json.Unmarshal(raw, &s) != nil || s.BackendState != "Running" {
		return p, errors.New("请在 Tailscale 登录并连接，再重新检查")
	}
	me, err := machine(s.Self, s.Self.UserID, platform)
	if err != nil {
		return p, err
	}
	p.self = me
	p.login = s.User[strconv.FormatUint(s.Self.UserID, 10)].LoginName
	if p.login == "" {
		return p, errors.New("无法读取当前 Tailscale 账号身份")
	}
	dns := strings.TrimSuffix(me.Host, ":9460")
	suffix := strings.ToLower(strings.TrimSuffix(s.CurrentTailnet.MagicDNSSuffix, "."))
	if !s.CurrentTailnet.MagicDNSEnabled || suffix == "" || !strings.HasSuffix(dns, "."+suffix) || !slices.Contains(s.CertDomains, dns) {
		return p, errors.New("请在 Tailscale 管理页确认 MagicDNS 和 HTTPS 证书已启用。证书域名会进入公开透明度日志。不会自动改管理设置")
	}
	if link {
		if platform != "windows" || macIP != "" && !profile.IsTailIP(macIP) {
			return p, errors.New("双机初始化请在 Windows 发起，指定 Mac 的 Tailscale IPv4")
		}
		for _, peer := range s.Peer {
			if !peer.InNetworkMap || !peer.Online || peer.ID == s.Self.ID {
				continue
			}
			m, e := machine(peer, s.Self.UserID, "darwin")
			if e != nil || macIP != "" && m.IP != macIP {
				continue
			}
			if p.paired != nil {
				return p, errors.New("同一账号有多台在线 Mac，请用 -MacIP 指定目标")
			}
			p.paired = &m
		}
		if p.paired == nil {
			return p, errors.New("未找到该账号下在线且匹配的 Mac")
		}
	}
	if !p.config(strings.Repeat("x", 32)).ValidFor(platform) {
		return p, errors.New("无法校验受信任的 Tailscale 主机名或地址")
	}
	p.served, err = checkServe(serve, me.Host)
	return p, err
}

func (p plan) config(secret string) profile.Config {
	c := profile.Config{Standard: true, Self: p.self.ID, Login: p.login, Secret: secret, Machines: []profile.Machine{p.self}}
	if p.paired != nil {
		c.Machines = append(c.Machines, *p.paired)
	}
	return c
}

func inspect(macIP string, link bool) (plan, error) {
	raw, err := cli("status", "--json")
	if err != nil {
		return plan{}, err
	}
	defer clear(raw)
	serve, err := cli("serve", "status", "--json")
	if err != nil {
		return plan{}, err
	}
	defer clear(serve)
	return discover(raw, serve, runtime.GOOS, macIP, link)
}

func enableServe(p plan) error {
	if p.served {
		return nil
	}
	// Recheck immediately before writing. Never reset a port, use Funnel or
	// overwrite another service. The target is the local application only.
	before, err := inspect("", false)
	if err != nil {
		return err
	}
	if before.self != p.self || before.login != p.login {
		return errors.New("Tailscale 身份变化，已取消")
	}
	if before.served {
		return nil
	}
	if _, err = cli("serve", "--bg", "--https=9460", "--yes", proxy); err != nil {
		return err
	}
	after, err := inspect("", false)
	if err != nil || after.self != p.self || after.login != p.login || !after.served {
		return errors.New("未能确认本机 9460 私有入口")
	}
	return nil
}
