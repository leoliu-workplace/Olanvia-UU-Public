# Olanvia UU

用 iPhone、iPad 或另一台电脑访问自己的 Windows 和 Mac。桌面端提供屏幕采集、键鼠控制和手机配对，浏览器优先使用 WebRTC，在 UDP 不可用时可切换到 WebSocket。所有远程入口都走 Tailscale 私有网络。

**[下载最新版和 SHA256SUMS](https://github.com/leoliu-workplace/Olanvia-UU-Public/releases/latest)** · [Windows 版 Tailscale](https://tailscale.com/download/windows) · [Mac 版 Tailscale](https://tailscale.com/download/mac) · [iPhone 与 iPad 版 Tailscale](https://tailscale.com/download/ios)

**0.4.6** 优先显示已经就绪的设备，改进 Windows 在带宽骤降后的画面恢复、Mac 编码数据读取和扩展屏指针同步。更新后请彻底关闭旧网页或主屏幕窗口，重新打开后可在「偏好设置」底部核对版本。

## 交给 AI 部署

在要被控制的电脑上解压对应的发布包，或克隆本仓库。用能操作本机终端的 AI 打开该目录，发送下面这段话。

> 请阅读 AGENTS.md 和 README.md，按当前系统部署 Olanvia UU。先执行只读检查。默认只配置这一台电脑，保留现有文件和其他 Tailscale 服务。请告诉我需要亲自完成的登录或系统授权。安装后执行 Verify，用不含个人信息的结果说明哪些步骤已经通过。不要读取、输出或上传密钥、账号、设备地址、配对码或二维码。

如果要在同一界面切换 Windows 和 Mac，**在第一次安装前**告诉 AI 选择下方的双机模式。每台电脑独立安装也可以使用，分别保存各自的网页入口即可。

![Olanvia UU 双机界面，使用模拟设备](docs/preview.png)

## 准备工作

1. 给所有设备安装官方 Tailscale，用同一账号连入同一个私人网络。每台电脑只需要一个官方客户端。手机使用浏览器时也要保持 Tailscale 已连接。
2. 在 [Tailscale DNS 设置](https://login.tailscale.com/admin/dns)确认 MagicDNS 和 HTTPS 证书已启用。证书主机名会进入[公开的证书透明度日志](https://tailscale.com/docs/how-to/set-up-https-certificates)，可以先给设备取不含真实姓名的中性名称。
3. 对照发布页的 `SHA256SUMS.txt` 核验压缩包。Windows 使用 `Get-FileHash -Algorithm SHA256 .\文件名.zip`，Mac 使用 `shasum -a 256 文件名.zip`。解压所有文件，进入包含 `deploy` 的目录。程序没有商业代码签名或 Apple 公证，请仅运行自己信任的源码或软件包，不要关闭系统安全保护。

| 系统 | 推荐起点 | 另外需要 |
| --- | --- | --- |
| Windows x64 | Windows x64 发布包，含主程序与可选 Intel 采集组件 | [FFmpeg](https://ffmpeg.org/download.html) 可在终端运行，含 gdigrab、libx264。[WebView2](https://developer.microsoft.com/microsoft-edge/webview2/) 用于原生窗口 |
| Apple Silicon Mac | macOS arm64 构建套件，含已编译的 Go 核心和安装工具 | Apple Command Line Tools 或 Xcode。在终端用 `xcode-select --install` 安装。首次会在本机编译 Swift 外壳和 Objective-C 扩展屏组件，并临时签名 |
| 从源码构建 | 本仓完整源码 | 额外安装 [Go 1.27.5 或更高版本](https://go.dev/dl/)。Windows 可选原生采集构建还需 PowerShell 7、Visual Studio C++ 桌面工具和 Windows SDK |

## 单机安装

在目标电脑的普通用户桌面内执行，保留终端显示的检查结果。Check 不写入应用配置或更改 Tailscale。Install 会创建本机配置、安装程序、启动应用，并为它配置 [Tailscale Serve](https://tailscale.com/docs/features/tailscale-serve) 的私有 HTTPS 9460 入口。不要给这个端口启用 Funnel。

### Windows

在 PowerShell 中逐条执行。若尚未安装 FFmpeg，可用 `winget install --id Gyan.FFmpeg -e` 安装后重开终端。

```powershell
.\deploy\windows.ps1 -Action Check
.\deploy\windows.ps1 -Action Install -AutoStart
.\deploy\windows.ps1 -Action Verify
```

从开始菜单或系统托盘打开 Olanvia UU。去掉 `-AutoStart` 可跳过添加登录启动项。从源码安装时如已准备好 C++ 工具链，可在 Install 后追加 `-NativeCapture`。首次下载 oneVPL 头文件时还需 Git。

### macOS

```bash
bash deploy/macos.sh check
bash deploy/macos.sh install --autostart
```

打开 **系统设置 → 隐私与安全**，允许 Olanvia UU 使用「录屏与系统录音」和「设备控制和数据访问」（部分系统称「辅助功能」）。如有提示，请退出并重新打开应用，再执行验证。

```bash
bash deploy/macos.sh verify
```

去掉 `--autostart` 可跳过添加登录启动项。应用安装在 `~/Applications/Olanvia UU.app`。本机构建使用临时签名，更新后系统可能要求重新授权。登录启动在下次登录桌面时生效，无法替代开机首次解锁。

## 双机模式（可选）

适合一台 Windows 和一台 Mac，需要同一个 Tailscale 账号、两端在线、Mac 已开启远程登录，且 Windows 已通过 OpenSSH 密钥登录过该 Mac 的 Tailscale IPv4 地址并核实主机指纹。没有现成 SSH 信任时，可直接采用两个单机入口，不必启用 SSH。

1. **两台都先执行 Check，不执行 Install。** 已有单机配置不会被覆盖。此流程用于两台尚未初始化的设备。
2. 在 Windows PowerShell 把占位文字换成自己的 Mac 本地短用户名，执行下面两条命令。存在多台候选 Mac 时，两条命令均需追加 `-MacIP '目标的 Tailscale IPv4'`。

```powershell
.\deploy\windows.ps1 -Action Check -MacUser 'Mac短用户名'
.\deploy\windows.ps1 -Action Install -AutoStart -MacUser 'Mac短用户名'
```

3. 安装器只选择同账号下未共享、未打标签、未过期且在线的 Mac。它在 Windows 本机生成随机密钥，通过校验过主机指纹的 SSH 标准输入传送 Mac 配置。不要把配置内容贴进 AI 对话。
4. 在 Mac 执行上面的 Install 和权限步骤。完成后在**两台电脑**分别执行 Verify，预期显示在线主机 2/2。SSH 中断后请保留已有配置，检查连接并使用相同参数重试。

## 扫码和体验检查

- 在电脑端点「配对手机」，用 iPhone 或 iPad 的系统相机扫码，在 Safari 或 Chrome 打开。也可从「连接与安全」查看入口并输入 6 位码。配对码有效 5 分钟且仅能使用一次。
- 手机或平板可通过 Safari 分享菜单「添加到主屏幕」。切换浏览器或主屏幕应用可能需要重新配对。配对按入口和浏览器保存 30 天。
- 先用「智能均衡」1080p60、「优先低延迟」和「稳定清晰度」。滚动一个普通窗口测试，点帧率查看实际路径与往返延迟。蜂窝网络可先选 720p60。直连效果取决于设备、网络及编码能力。
- **用平板显示 Mac 扩展屏**　把设备转到想用的方向，在「我的设备」点 Mac 卡片的「创建扩展屏」。保留「自动 · 当前设备」，点「创建扩展屏 · 仅显示」。工具栏会收起，点右下角即可展开。若要在平板上操作桌面，改选「创建并触控扩展屏」。
- **从另一台电脑跨屏拖动**　平板先选「仅显示」，电脑再连接 Mac 的「主屏幕」，点击远控工具栏「跨屏」。从主屏右侧移入副屏，向左移回，按 Esc 退出。浏览器不支持锁定指针时可在两屏间切换映射。若平板已占用控制权，先断开，在「管理屏幕」里选「扩展屏 1 · 仅显示」。只有一个设备能同时控制键鼠。
- **尺寸和画质**　自动模式按接收设备的屏幕比例、方向和像素比选择临时桌面，上限为 420 万像素、最长边 3072。也可预先指定 iPad、iPhone 或常见显示器比例。主机本地创建时默认按 11 英寸 iPad 横屏。已有副屏不会因工具栏变化、弹出键盘或旋转而重建。要换方向，请先断开连接、关闭旧副屏，再按新方向创建。视频始终等比显示，实际清晰度和帧率还受画质设置、网络和设备性能影响。
- **手机和平板键盘**　先点一下远端画面里的输入框，确认光标位置，再点「键盘」直接打字。长句可点「整段输入」，输入或粘贴后点「写入电脑」。此操作不会额外按回车。白色「收起键盘」只返回画面，蓝色「回车」和面板上的 Esc 发给电脑。点「电脑键盘」可使用字母、数字和符号，再点「输入法」切回系统键盘。窄屏下按钮缩写为「收起」和「电脑」。
- **输入确认**　新版 Windows 主机可显示「Windows 已接收」，表示系统已接收按键。若看不到文字，请核对远端焦点、输入框是否可编辑以及应用权限。未收到确认时先核对屏幕内容，避免重复输入。macOS 和旧版主机沿用原有输入方式。若从主屏幕打开仍是旧界面，请从多任务中关闭旧窗口再打开，核对「偏好设置」底部的版本。
- **组合键与剪贴板**　点「常用」里的修饰键，再按一个键或点击画面。长按退格或方向键可连发。「快捷」自动使用 Mac 的 ⌘ 或 Windows 的 Ctrl，复制和粘贴操作远端剪贴板。左右滑动按键栏可查看其余导航键和 F 键。
- **指针和延迟**　开启「本地指针」后，手机、电脑和跨屏控制跟随被控系统显示默认箭头，Mac 黑色白边，Windows 白色黑边。低延迟 WebRTC 模式可在扩展屏上独立同步指针。需要显示应用自定义光标时请关闭「本地指针」并重连。性能面板会在有足够样本时显示采集、编码和播放耗时。网络往返时间不包含整个视频链路。
- 无外接显示器时，支持 macOS 自带的 1920 × 1080、60 Hz 备用桌面。创建会重载主屏，先断开已有连接。创建后可同时接收主屏和扩展屏。断开这台 Mac 的全部连接后可在「管理屏幕」里关闭，或等待约两分钟自动关闭。有外接主屏时只需断开扩展屏。切换时屏幕可能闪烁，窗口可能重新排列。
- 此功能为实验性功能，使用 macOS 未公开的显示接口，不安装第三方驱动。若系统不兼容、主机版本过旧、没有录屏权限或已有多块屏幕，请先更新 Mac 端并检查权限，或直接选择系统已识别的屏幕。Windows 标准包不安装虚拟显示驱动，请先在系统里配置扩展桌面。
- 每台主机最多三条并发会话，只有一条操控键鼠。使用公开版不需要专用解锁硬件。电脑需要已登录桌面，不能远控 Windows 安全桌面或未解锁的 FileVault。

## 常见问题

| 提示 | 建议 |
| --- | --- |
| Tailscale 未就绪 | 用官方客户端登录并连接，检查选中的私人网络。登录本身不会自动把新电脑添加到旧配置中 |
| 端口冲突 | 9461 和 9462 是本地回环端口。更新前结束会话并退出托盘或菜单栏应用。9460 被其他服务占用时，安装器会停止，不要运行 `tailscale serve reset` |
| 单机正常，双机不同步 | 检查账号、主机名、SSH 指纹和 Tailscale 访问规则。检查两台电脑是否都启动了应用。地址、账号变化后需要核对原配置 |
| 画面黑屏或只能看 | Windows 检查 FFmpeg 和已连接显示器。Mac 重新检查屏幕录制及控制权限 |
| 希望停止访问 | 偏好设置里暂停远程访问、撤销手机配对，或从托盘、菜单栏退出。确认端口确实属于本应用后，可在本机运行 `tailscale serve --https=9460 off` |

**配置隐私**　Windows 配置位于 `%APPDATA%\Olanvia`，Mac 配置位于 `~/Library/Application Support/Olanvia`。不要分享这两个目录、二维码、私钥或包含桌面画面的诊断材料。仅在自己信任的个人桌面上部署，同一台机器的本地进程在应用信任边界内。

## 开发验证

Windows 源码目录执行 `go test -mod=readonly ./...` 和 `.\deploy\windows.ps1 -Action Build`。Mac 执行 `bash deploy/macos.sh build`。这两种 Build 都只生成本地构建产物。公开发布包保留适用的第三方许可说明。Tailscale、FFmpeg 和显示器驱动均由用户单独安装。

浏览器回归测试使用模拟数据，不需要连接真实主机。安装 Node.js 后执行以下命令。

```sh
npm install --prefix .tools --no-save playwright@1.66.1
node .tools/node_modules/playwright/cli.js install chromium webkit
node tests/community.cjs
node tests/device-first.cjs
node tests/display-fit.cjs
node tests/cross-pointer.cjs
node tests/pointer.cjs
node tests/pointer-queue.cjs
node tests/remote-input.cjs
node tests/stream-health.cjs
node tests/pwa-offline.cjs
node tests/network-overlap.cjs
node tests/timing.cjs
```

如果本机的 Chromium 或 Edge 支持 WebCodecs H.264 编解码，可以再运行 `node tests/ws-playout.cjs`。该测试仅使用生成的几何图形，检查正常播放、解码队列积压和恢复后的最新画面。
