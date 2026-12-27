// Local installer. Stdout and errors are safe to paste into an AI session:
// no JSON from Tailscale, host names, addresses, credentials or SSH output.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"olanvia.local/remote/internal/profile"
)

var macUserPattern = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$")

func readLocal(path string, p plan, platform string) (*profile.Config, error) {
	f, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil || !f.Mode().IsRegular() || f.Size() > 64<<10 {
		return nil, errors.New("配置文件异常，已停止")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("无法读取现有配置")
	}
	defer clear(b)
	var c profile.Config
	mismatch := errors.New("已有配置与本机或当前账号不一致，未覆盖。请先核对原账号和主机配置")
	if json.Unmarshal(b, &c) != nil || !c.ValidFor(platform) || c.Login != p.login {
		return nil, mismatch
	}
	var local, other profile.Machine
	for _, m := range c.Machines {
		if m.ID == c.Self {
			local = m
		} else {
			other = m
		}
	}
	if local.Host != p.self.Host || local.IP != p.self.IP {
		return nil, mismatch
	}
	if p.paired != nil && (other.Host != p.paired.Host || other.IP != p.paired.IP || !c.Standard) {
		return nil, errors.New("双机初始化仅适用于未配置的机器或原配对。现有单机或其他配对不会被覆盖")
	}
	return &c, nil
}

func storeNew(path string, c profile.Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("无法创建应用配置目录")
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("配置目录必须是本地普通目录")
	}
	f, err := os.CreateTemp(dir, ".setup-*")
	if err != nil {
		return errors.New("无法写入配置目录")
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(c); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.New("配置保存失败")
	}
	// The temp file is complete before it becomes visible. Link never replaces
	// an existing configuration, even if another installer won the race.
	if os.Link(f.Name(), path) != nil {
		return errors.New("配置文件已存在或文件系统不支持安全创建，未覆盖")
	}
	return nil
}

const importConfig = `set -eu
umask 077
d="$HOME/Library/Application Support/Olanvia"
test ! -L "$d"
mkdir -p "$d"
tmp="$(mktemp "$d/.setup-XXXXXX")"
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
test -s "$tmp"
out="$d/config.json"
if [ -e "$out" ]; then
  test -f "$out" && test ! -L "$out" && cmp -s "$tmp" "$out"
else
  ln "$tmp" "$out"
fi`

func sendPair(c profile.Config, user string) error {
	if !macUserPattern.MatchString(user) || c.Self != "win" || !c.Standard || len(c.Machines) != 2 || !c.ValidFor("windows") {
		return errors.New("需要有效的 Mac 本地短用户名和同账号下的 Windows 与 Mac")
	}
	var ip string
	for _, m := range c.Machines {
		if m.ID == "mac" {
			ip = m.IP
		}
	}
	c.Self = "mac"
	payload, e := json.Marshal(c)
	if e != nil {
		return errors.New("无法生成配对配置")
	}
	defer clear(payload)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=7", "--", user+"@"+ip, importConfig)
	cmd.Stdin = bytes.NewReader(append(payload, '\n'))
	if cmd.Run() != nil {
		return errors.New("Mac 配置未确认。请检查 SSH 密钥、已验证的主机指纹及是否已有其他配置，修复后用相同参数重试。不要关闭主机校验")
	}
	return nil
}

func health(p plan, count int) error {
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest("POST", appOrigin+"/api", strings.NewReader("{\"Action\":\"list\"}"))
	req.Header.Set("Origin", appOrigin)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("本机应用尚未启动。打开 Olanvia UU 后重试 Verify")
	}
	defer resp.Body.Close()
	var r struct {
		Local     bool
		Self, URL string
		Devices   []struct {
			ID                            string
			Online, Paused, Screen, Input bool
		}
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&r) != nil ||
		!r.Local || r.Self != p.self.ID || r.URL != "https://"+p.self.Host || len(r.Devices) != count {
		return errors.New("本机应用和预期配置不一致")
	}
	ready, online := false, 0
	for _, m := range r.Devices {
		if m.Online {
			online++
		}
		if m.ID != r.Self {
			continue
		}
		if m.Paused {
			return errors.New("应用已暂停远程访问，请由本机用户恢复")
		}
		if !m.Screen {
			return errors.New("检查已连接的显示器、Mac 屏幕录制权限或 Windows FFmpeg")
		}
		if !m.Input {
			return errors.New("Mac 仅能观看。请用户在隐私与安全中允许设备控制和数据访问（辅助功能）并重开应用")
		}
		ready = m.Online
	}
	if !ready || !p.served {
		return errors.New("本机或 HTTPS 入口未就绪")
	}
	fmt.Printf("本机应用、采集、输入和 Serve 配置正常，在线主机 %d/%d。\n", online, count)
	if online != count {
		return errors.New("对端未就绪，请在另一台电脑完成安装，再重新验证")
	}
	fmt.Println("跨设备画面与触控请由用户扫码验证。不要把二维码、入口地址或配对码发送给 AI。")
	return nil
}

func run(action, macIP, macUser string) error {
	if action != "check" && action != "init" && action != "serve" && action != "verify" {
		return errors.New("支持 check / init / serve / verify")
	}
	if (macIP != "" && macUser == "") || (macUser != "" && !macUserPattern.MatchString(macUser)) {
		return errors.New("双机部署请提供 Mac 短用户名，多个候选时再加 MacIP")
	}
	p, err := inspect(macIP, macUser != "")
	if err != nil {
		return err
	}
	dir, e := os.UserConfigDir()
	if e != nil || dir == "" || os.Getenv("OLANVIA_CONFIG") != "" {
		return errors.New("安装器仅使用当前用户的默认配置目录，请检查 OLANVIA_CONFIG")
	}
	path := filepath.Join(dir, "Olanvia", "config.json")
	c, e := readLocal(path, p, runtime.GOOS)
	if e != nil {
		return e
	}
	if action == "check" {
		fmt.Println("通过：Tailscale 已连接，已核对账号、主机名、MagicDNS、HTTPS 资格和 9460 端口。")
		if c == nil {
			fmt.Println("未初始化，现有文件未改动。")
		} else {
			fmt.Printf("已有 %d 台主机配置，安装时保留。\n", len(c.Machines))
		}
		if p.paired != nil {
			fmt.Println("已找到唯一匹配的在线 Mac。SSH 仅在明确执行双机安装时使用。")
		}
		return nil
	}
	if action == "init" {
		if c == nil {
			var key [32]byte
			if _, err = rand.Read(key[:]); err != nil {
				return errors.New("无法生成安全随机密钥")
			}
			generated := p.config(base64.StdEncoding.EncodeToString(key[:]))
			clear(key[:])
			if err = storeNew(path, generated); err != nil {
				return err
			}
			c = &generated
		}
		if macUser != "" {
			if err = sendPair(*c, macUser); err != nil {
				return err
			}
		}
		fmt.Printf("本机配置就绪，共 %d 台主机。未输出任何凭据。\n", len(c.Machines))
		return nil
	}
	if c == nil {
		return errors.New("尚未初始化，请先执行安装步骤")
	}
	if action == "verify" {
		return health(p, len(c.Machines))
	}
	if err = enableServe(p); err != nil {
		return err
	}
	fmt.Println("Tailscale Serve 私有入口已就绪。")
	return nil
}

func main() {
	action := flag.String("action", "check", "check | init | serve | verify")
	macIP := flag.String("mac-ip", "", "optional: Tailscale IPv4 of the chosen Mac")
	macUser := flag.String("mac-user", "", "optional: link to this local account on a trusted Mac via SSH")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "参数无效")
		os.Exit(2)
	}
	if err := run(*action, *macIP, *macUser); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
