'use strict'
// The browser only talks to its paired Olanvia origin. The board proof,
// companion private key and Mac login secret never cross this boundary.
const wakeUI = (() => {
  const messages = {
    checking: ['正在检查连接', '正在确认 Mac 和 KeyWake 的状态。'],
    ready: ['KeyWake 已就绪', '请确认 Mac 停在首次登录密码框，键盘选用 ABC 或美式。'],
    sending: ['正在验证', '请稍候，提交后不会自动重试。'],
    sent: ['已发送按键', '尚未确认登录。正在等待 Mac 上的 Olanvia 上线。'],
    pending: ['暂未检测到 Mac 上线', '请查看 Mac 的登录状态。先前的操作可能已生效，请勿重复提交。'],
    online: ['Mac 服务已在线', '当前可直接连接，无需发送开机解锁指令。'],
    active: ['已检测到 Mac 桌面', '为避免把密码输入其他窗口，已停止开机解锁。请检查 Mac 上的 Olanvia 和 Tailscale。'],
    paused: ['Windows 已暂停访问', '请先在 Windows 端恢复远程访问。'],
    useWindows: ['需要从 Windows 进入', 'Mac 首次登录前无法提供网页。请从已配对的 Windows 入口打开，或使用下方的 Telegram 备用方式。'],
    notConfigured: ['尚未连接 KeyWake', '需要先为 KeyWake 安装配套固件，并与 Windows 配对。原有触屏和 Telegram 仍可使用。'],
    notVisible: ['Tailscale 暂未找到 KeyWake', '请确认板子已供电并授权加入同一账户。可在 Windows 本机检查 Tailscale 连接。未向板子发送 PIN。'],
    unreachable: ['无法连接 KeyWake', '请确认 KeyWake 已供电并加入同一 Tailscale 网络。首次配对时，Windows 和 KeyWake 需要连接同一个局域网。'],
    identity: ['无法验证设备身份', '请检查 Windows 与 KeyWake 的设备配对和系统时间。'],
    waiting: ['等待设备启动', '等待 USB 键盘连接稳定、时钟同步后再检查。'],
    usb: ['USB 键盘不可用', '请检查 KeyWake 与 Mac 的 USB 连接及唤醒状态。若刚刚提交过，请先在 Mac 上确认结果。'],
    caps: ['大写锁定已开启', '请先关闭 Mac 的 Caps Lock，再检查状态。'],
    busy: ['设备正忙', '请等待当前操作完成，避免重复提交。'],
    disabled: ['未启用 PIN 解锁', '请在 KeyWake 本机设置中检查 PIN 模式。'],
    setup: ['KeyWake 处于设置模式', '完成本机设置后再试。'],
    cooldown: ['正在冷却', '请至少等待 10 秒，并确认上次操作结果。'],
    storage: ['无法确认板上配置', '请在 KeyWake 上检查 PIN 存储状态。'],
    expired: ['确认已过期', '请重新检查设备状态，再确认 Mac 的登录画面。'],
    invalid: ['需要重新确认', '请输入 4 至 6 位 KeyWake PIN，并确认登录画面。'],
    wrong: ['PIN 不正确', '触屏、Telegram 和 Olanvia 共用错误次数。'],
    wiped: ['PIN 解锁已停用', '连续输错已达上限。请在 KeyWake 本机重新配置。'],
    unknown: ['无法确认操作结果', '请求可能已经送达。请先检查 Mac 登录状态，避免重复发送。'],
    offline: ['Windows 入口暂不可用', '请检查电脑电源、Olanvia 和 Tailscale。也可以手动打开已授权的 Telegram 私聊。'],
  }
  let generation = 0, timer, controller, state = '', deadline = 0
  const botFormat = /^[a-z][a-z0-9_]{1,28}bot$/i
  const bot = () => {
    const value = read('keywakeBot', '')
    return typeof value === 'string' && botFormat.test(value) ? value : ''
  }
  const valid = (id) => id === generation && modal === 'boot' && !locked && !live
  function clearInput() {
    const input = $('#wakePIN')
    if (input) input.value = ''
    const box = $('#wakeConfirm')
    if (box) box.checked = false
  }
  function dispose() {
    generation++
    clearTimeout(timer)
    controller?.abort()
    controller = null
    clearInput()
    state = ''
  }
  function fallback() {
    const id = bot()
    return (data?.Local && data.Self === 'win' ?
      action('wakeNetwork', icon('network',16) + 'KeyWake 网络配对','wake-link wake-network') +
      action('wakeCheck', icon('signal',16) + '检查 Tailscale 连接','wake-link wake-network') : '') +
      '<div class="wake-alt">' +
      action(id ? 'wakeTelegram' : 'wakeBotEdit', icon('arrow-right', 16) +
        (id ? '打开 Telegram · @' + esc(id) : '设置 Telegram 备用入口'), 'wake-link') +
      (id ? action('wakeBotEdit', '修改', 'wake-edit') : '') + '</div>'
  }
  function controls(status) {
    if (status === 'ready') return '<div class="wake-fields">' +
      '<label for="wakePIN">KeyWake PIN <small>与 Telegram 相同</small></label>' +
      '<input type="password" id="wakePIN" autocomplete="off" autocapitalize="off" spellcheck="false" inputmode="numeric" maxlength="6" placeholder="4–6 位数字" aria-describedby="wakeRisk">' +
      '<label class="wake-confirm"><input id="wakeConfirm" type="checkbox"><span>我已确认 Mac 停在首次登录密码框</span></label>' +
      '<small id="wakeRisk">请勿输入 Mac 登录密码。连续输错 5 次会清除板上的 PIN 解锁配置。</small>' +
      '<button type="button" class="btn full" data-do="wakeSend" disabled>' + icon('lock-keyhole', 17) + '解锁 Mac</button></div>'
    if (['checking','sending','sent'].includes(status)) return ''
    if (status === 'online') {
      const d = device('mac')
      if (d?.Online && !local(d) && !d.Paused && d.screen && !d.Busy)
        return action('connect:mac', d.input && !d.Controlled ? '远程连接' : '仅观看', 'btn full')
      return action('close', '知道了', 'btn full')
    }
    if (status === 'useWindows' && !data?.Local && fallbackEntry()) return '<div class="wake-jump">' + fallbackEntry() + '</div>'
    if (['wiped','disabled','notConfigured','identity','useWindows'].includes(status))
      return action('close', '知道了', 'btn full')
    return action('boot', icon('refresh-cw', 17) + '重新检查', 'btn full light')
  }
  function draw(status, remaining) {
    clearTimeout(timer)
    clearInput()
    state = Object.hasOwn(messages, status) ? status : 'unknown'
    let [title, detail] = messages[state]
    if (state === 'wrong' && Number.isInteger(remaining) && remaining >= 0 && remaining <= 4)
      detail = '剩余 ' + remaining + ' 次机会。' + detail + '请先核对 PIN。'
    const progress = ['checking','sending','sent'].includes(state)
    const warn = ['wrong','wiped','unknown','storage'].includes(state)
    dialog('开机解锁',
      '<div class="wake" data-state="' + state + '"><div class="wake-hero"><img alt="" src="mac.svg">' +
      '<div><b>Mac</b><small>KeyWake · 首次登录</small></div></div>' +
      '<div class="wake-status' + (warn ? ' warn' : '') + '" role="status">' +
      (progress ? '<span class="spin"></span>' : icon(state === 'online' ? 'circle-check' : 'lock-keyhole', 17)) +
      '<b>' + esc(title) + '</b></div><p>' + esc(detail) + '</p>' + controls(state) +
      (state === 'sending' ? '' : fallback()) + '</div>', 'boot')
    if (state === 'ready') {
      const id = generation
      const update = () => {
        const input = $('#wakePIN')
        input.value = input.value.replace(/[^0-9]/g, '').slice(0, 6)
        $('[data-do=wakeSend]').disabled = !$('#wakeConfirm').checked || !/^[0-9]{4,6}$/.test(input.value)
      }
      $('#wakePIN').oninput = update
      $('#wakeConfirm').onchange = update
      deadline = performance.now() + 45000
      timer = setTimeout(() => {
        if (valid(id) && state === 'ready') draw('expired')
      }, 45000)
    }
  }
  async function ask(action, fields) {
    const request = new AbortController()
    controller = request
    const timeout = setTimeout(() => request.abort(), 10000)
    try { return await api(action, fields, request.signal) }
    finally {
      clearTimeout(timeout)
      if (controller === request) controller = null
    }
  }
  async function open() {
    if (locked || live) return
    dispose()
    const id = generation
    draw('checking')
    if (!data) return draw('offline')
    if (device('mac')?.Online) return draw('online')
    if (data?.Self === 'mac') return draw('useWindows')
    let reply
    try { reply = await ask('bootStatus', { Target: 'mac' }) }
    catch { reply = { State: 'offline' } }
    if (!valid(id) || state !== 'checking') return
    draw(reply.State === 'sent' ? 'unknown' : reply.State)
  }
  function online() {
    if (modal !== 'boot' || !state || ['online','editing','enrollment'].includes(state)) return
    dispose()
    draw('online')
  }
  async function send() {
    if (state !== 'ready' || modal !== 'boot' || locked || live || document.hidden ||
        !$('#wakeConfirm')?.checked || !/^[0-9]{4,6}$/.test($('#wakePIN')?.value || '')) return
    if (performance.now() >= deadline) return draw('expired')
    if (device('mac')?.Online) return online()
    const id = generation
    const request = ask('bootUnlock', { Target: 'mac', Confirmed: true, PIN: $('#wakePIN').value })
    draw('sending')
    let reply
    try { reply = await request }
    catch { reply = { State: 'unknown' } }
    if (!valid(id) || state !== 'sending') return
    draw(reply.State === 'ready' ? 'unknown' : reply.State, reply.Remaining)
    if (state === 'sent') {
      const until = performance.now() + 90000
      const poll = async () => {
        if (!valid(id) || state !== 'sent') return
        if (performance.now() >= until) return draw('pending')
        if (!document.hidden) await refresh()
        if (valid(id) && state === 'sent') timer = setTimeout(poll, 3000)
      }
      timer = setTimeout(poll, 2500)
    }
  }
  function edit() {
    dispose()
    state = 'editing'
    dialog('Telegram 备用入口',
      '<div class="wake"><p>只填写你已授权的 KeyWake 机器人公开用户名。请在 Telegram 核对身份，应用不会自动发送消息。</p>' +
      '<label for="wakeBot">机器人用户名</label><input id="wakeBot" autocomplete="off" autocapitalize="off" spellcheck="false" maxlength="52" placeholder="@example_bot" value="' + esc(bot()) + '">' +
      '<p>仅保存在此浏览器。留空可移除。请勿填写密钥、聊天 ID 或 PIN。</p>' +
      action('wakeBotSave','保存','btn full') + '</div>', 'boot')
  }
  async function checkTunnel() {
    if (!data?.Local || data.Self !== 'win' || locked || live || state === 'sending') return
    dispose()
    const id = generation
    state = 'enrollment'
    const show = (html) => dialog('KeyWake 连接检查','<div class="wake">' + html + '</div>','boot')
    show('<div class="loading"><span class="spin"></span>正在通过 Tailscale 验证 KeyWake</div>')
    let result
    try { result = await ask('bootCheck', { Target: 'mac' }) }
    catch { result = {State:'noTunnel'} }
    if (!valid(id) || state !== 'enrollment') return
    const ok = result.State === 'verified'
    const reason = result.State === 'notVisible' ? '同一 Tailscale 账户中未找到在线的 KeyWake。刚完成配对时，请稍后再检查。' :
      result.State === 'noTunnel' ? '未能通过 Tailscale 验证设备。请检查板子供电、网络和访问权限。' :
      Object.hasOwn(messages,result.State) ? messages[result.State][1] : '没有收到可验证的设备状态。'
    show('<div class="wake-status' + (ok ? '' : ' warn') + '" role="status">' +
      icon(ok ? 'circle-check' : 'signal',18) + '<b>' + (ok ? 'Tailscale 连接已验证' : '连接尚未验证') + '</b></div>' +
      '<p>' + (ok ? 'Windows 已通过 Tailscale 连接配对的 KeyWake。用手机或平板时，保持 Windows 在线，并打开它的配对网页。' : esc(reason)) +
      '</p><p>本次只检查连接，不使用 PIN，也不向 Mac 输入按键。</p>' +
      (!ok ? action('wakeCheck','重新检查','btn full light') : '') + action('boot','返回开机解锁','btn full'))
  }
  const enrollmentIssues = {
    memory: '小屏内部内存暂时不足，未启动网络。等十几秒后可以重新确认添加。',
    fragmented: '小屏暂时没有足够的连续内存。稍后再试，现有解锁配置已保留。',
    psram: '小屏的外部内存尚不可用，网络组件未启动。请检查固件和硬件版本。',
    storage: '小屏可用的配置空间不足。请保留现有配置，不要恢复出厂设置。',
    context: '小屏未能初始化网络客户端。请检查设备状态和固件版本。',
    tasks: '小屏未能启动网络任务。已停止本次配对，原有配置保持不变。',
    runtime: '小屏的网络客户端报告异常，未取得授权信息。',
    address: '授权链接未通过校验，已停止显示二维码。请重新检查官方授权状态。',
    save: '小屏已联网，但无法保存入网状态。请先检查小屏存储。',
    tls: '小屏未能初始化安全通信所需的内存，已停止配对。',
  }
  async function network(start = false) {
    if (!data?.Local || data.Self !== 'win' || locked || live || state === 'sending') return
    if (start && (state !== 'enrollment' || !$('#wakeEnroll')?.checked)) return
    dispose()
    const id = generation
    state = 'enrollment'
    const show = (html) => dialog('KeyWake 网络配对', '<div class="wake">' + html + '</div>', 'boot')
    show('<div class="loading"><span class="spin"></span>正在检查本地设备</div>')
    const until = performance.now() + 120000
    let last = ''
    async function check(join) {
      if (!valid(id) || state !== 'enrollment') return
      if (performance.now() >= until) {
        show('<p>本次配对已超时。请重新检查设备状态。</p>' + action('wakeNetwork','重新检查','btn full'))
        return
      }
      let r
      try { r = await ask(join ? 'bootJoin' : 'bootNetwork', { Target: 'mac', Confirmed: join }) }
      catch { r = { State: 'unreachable' } }
      if (!valid(id) || state !== 'enrollment') return
      const issue = Object.hasOwn(enrollmentIssues,r.Reason) ? enrollmentIssues[r.Reason] : ''
      if (r.State === 'login' && /^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(r.QR)) {
        if (r.QR !== last) {
          last = r.QR
          show('<div class="qr"><p>用手机相机扫码，在 Tailscale 官方页面确认添加自己的 KeyWake。</p>' +
            '<img src="' + r.QR + '" width="220" height="220" alt="Tailscale 设备授权二维码">' +
            '<small>仅供你本人使用，请勿分享或截图。</small></div>')
        }
      } else if (r.State === 'starting') {
        if (last !== 'starting') show('<div class="loading"><span class="spin"></span>正在向 Tailscale 申请授权二维码</div>')
        last = 'starting'
      } else if (r.State === 'connected') {
        return checkTunnel()
      } else if (r.State === 'unpaired') {
        show((issue ? '<p class="wake-status warn" role="status">' + esc(issue) + '</p>' : '') +
          '<p>首次配对需要让 Windows 和 KeyWake 连接同一局域网。之后可把电脑带出门。</p>' +
          '<p>设备使用第三方开源客户端 MicroLink。扫码会在你的 Tailscale 账户中添加一个设备。此操作不会解锁 Mac。</p>' +
          '<label class="wake-confirm"><input id="wakeEnroll" type="checkbox"><span>我确认要添加这台 KeyWake</span></label>' +
          '<button type="button" data-do="wakeJoin" disabled class="btn full">生成授权二维码</button>')
        $('#wakeEnroll').onchange = () => { $('[data-do=wakeJoin]').disabled = !$('#wakeEnroll').checked }
        return
      } else {
        const reason = r.State === 'expired' ? '设备授权已过期，请在 Tailscale 中核实。' :
          r.State === 'unavailable' ? issue || '小屏没有返回可用的入网状态。请检查小屏是否已连接 Wi-Fi，再重试。' :
          (Object.hasOwn(messages, r.State) ? messages[r.State][1] : '未能读取网络状态。')
        return show('<p>' + esc(reason) + '</p>' + action('wakeNetwork','重新检查','btn full light') + action('boot','返回','btn full'))
      }
      timer = setTimeout(() => check(false), 3000)
    }
    await check(start)
  }
  function saveBot() {
    if (state !== 'editing') return
    const name = $('#wakeBot').value.trim().replace(/^(?:https:\/\/t\.me\/|@)/i, '')
    if (name && !botFormat.test(name)) return toast('请填写以 bot 结尾的公开用户名')
    save('keywakeBot', name)
    return open()
  }
  function telegram() {
    const name = bot()
    if (!name || state === 'sending') return
    hideDialog()
    if (window.webkit?.messageHandlers?.keywake) window.webkit.messageHandlers.keywake.postMessage(name)
    else if (window.chrome?.webview) window.chrome.webview.postMessage('keywake:' + name)
    else window.open('https://t.me/' + name, '_blank', 'noopener,noreferrer')
  }
  function background() {
    if (modal === 'boot' && ['ready','checking','editing','enrollment'].includes(state)) hideDialog()
    else clearInput()
  }
  document.addEventListener('visibilitychange', () => { if (document.hidden) background() })
  window.addEventListener('pagehide', background)
  return { open, send, dispose, edit, saveBot, telegram, online, network, checkTunnel }
})()
