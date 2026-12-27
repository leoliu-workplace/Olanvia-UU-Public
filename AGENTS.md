# Olanvia UU 部署指引

请用用户的语言解释进度。优先用仓库已有脚本。不要把测试夹具的账号、网址和 IP 当作真实环境值。

## 先确认目标

- 默认把当前电脑设为一台独立主机，iPhone 或 iPad 用浏览器控制它。另一台电脑可单独安装并拥有独立入口。
- 如果用户要把 Windows 和 Mac 放进同一个列表，先阅读 README 的双机模式。新设备按「两端 Check → Windows Install 带 MacUser → Mac Install → 两端 Verify」执行。双机配置必须在首次单机初始化前决定。
- 所有设备分别安装官方 Tailscale，保持登录同一账号和私人网络。无需服务器，不要嵌入 VPN、切换账号、改路由或启用 Funnel。

## 执行顺序

1. 在包含 `deploy` 的根目录工作。源码有 `go.mod`，发布包有预编译安装工具。使用发布包时先与同一 Release 的 SHA256SUMS.txt 对照。检查当前操作系统和终端，不要对未知平台运行安装。
2. 在 Windows 运行 `.\deploy\windows.ps1 -Action Check`。在 Mac 运行 `bash deploy/macos.sh check`。这两条命令只报告部署必要状态。源码版的 Go 工具会拉取模块并使用构建缓存。缺依赖时按 README 补齐并重试检查。
3. Windows 的 FFmpeg 必须支持 gdigrab 和 libx264。Mac 需要 Apple Command Line Tools。只有源码构建需要 Go。不要使用管理员权限强行修改系统保护。Tailscale 登录、设备批准、Mac 系统权限和 SSH 指纹确认由用户在本机完成。
4. 确认安装范围。有安装授权后运行 `.\deploy\windows.ps1 -Action Install` 或 `bash deploy/macos.sh install`。若用户要求登录自动启动，分别追加 `-AutoStart` 或 `--autostart`。如果用户只要求检查或构建，停在对应步骤。
5. 用户完成 Mac 录屏和控制授权后，用 `.\deploy\windows.ps1 -Action Verify` 或 `bash deploy/macos.sh verify` 验证本机。单机应为 1/1，双机应为 2/2。只用这些命令判断现有配置是否匹配，避免展示原始状态或用户目录内容。
6. 提醒用户在电脑的「配对手机」页面亲自扫码，选择目标主机，移动指针或滚动测试。只有用户已验证画面和输入，才能报告跨设备远控正常。区分编译成功、应用在线、真实交互验证三种结果。

## 安全与恢复

- 只部署到用户本人拥有或获准管理的设备。不要把配置、日志、PIN、配对二维码、SSH 私钥、Tailscale 登录链接、身份头、完整状态 JSON 或桌面截图放入聊天、提交或 Issue。
- 不要读取或生成共享凭据发给用户。安装器在本机生成随机密钥。双机模式通过 SSH 标准输入传递配置，保持 BatchMode 和 StrictHostKeyChecking。信任关系不完整时停止双机配对，不自动添加未知主机。
- 在更改前说明 HTTPS 证书会使设备域名进入证书透明度日志。新安装会在本机使用回环端口 9461 和 9462，并配置私网 HTTPS 9460。不要覆盖其他 Serve 服务、重置网络、拷贝其他人的配置、关闭 Gatekeeper 或禁用安全软件。
- 未经明确同意不要关闭活跃会话、覆盖已有配置或切换显示器。现有配置不符时先核对账号和原有设备。安装失败后保留现有配置，修复问题后用相同参数重试。
- 处理源码时在 Windows 运行 `go test -mod=readonly ./...`。修改 CSS 或 JS 后同步更新 `web/sw.js` 的 revision 和 `web/index.html` 的资源版本。不要在测试时操作真实桌面或键鼠，除非用户明确授权。
