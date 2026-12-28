'use strict'
const $ = (s) => document.querySelector(s),
  $$ = (s) => Array.from(document.querySelectorAll(s))
const esc = (s) =>
  String(s ?? '').replace(
    /[&<>"']/g,
    (t) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[t],
  )
const icon = (id, size = 20) =>
  `<svg width="${size}" height="${size}" class="ico" aria-hidden="true"><use href="icons.svg#${id}"/></svg>`
const action = (a, content, cls = '', label = '') =>
  `<button type="button" data-do="${a}" class="${cls}" ${label ? 'aria-label="' + esc(label) + '" title="' + esc(label) + '"' : ''}>${content}</button>`
const osIcon = (id) =>
  id === 'win'
    ? '<svg class="os" viewBox="0 0 24 24" fill="#2083fa"><path d="M1 1H11V11H1ZM13 1H23V11H13ZM1 13H11V23H1ZM13 13H23V23H13Z"/></svg>'
    : '<svg class="os" viewBox="0 0 24 24" fill="currentColor"><path d="M17.1.5c.1 1.4-.6 2.8-1.3 3.6-.9 1-2.2 1.7-3.6 1.6-.2-1.4.5-2.7 1.3-3.6C14.4 1.1 15.9.5 17.1.5ZM21.7 17c-.4 1.3-1.1 2.6-2 3.9-1 1.4-2 2.6-3.5 2.6-1.4 0-2-1-3.9-1s-2.6 1-4 1C6.8 23.5 5.7 22.2 4.7 20.8 2 17 1 11.5 3.5 8.3 4.7 6.8 6.5 6 8.3 6c1.6 0 3 1.1 4 1.1.9 0 2.8-1.3 4.7-1.2 1 0 3.1.4 4.4 2.3-3.6 2.2-3.6 7.1.3 8.8Z"/></svg>'
const read = (k, f) => {
  try {
    return JSON.parse(localStorage.getItem(k)) ?? f
  } catch {
    return f
  }
}
function save(k, v) {
  // Safari can deny storage or run out of space. Teardown must still finish.
  try { localStorage.setItem(k, JSON.stringify(v)) }
  catch { toast('浏览器无法保存设置或记录，本次仍可使用') }
}
const profiles = {
  auto: ['智能均衡', 1080, 60, 12],
  fast: ['低延迟', 720, 60, 6],
  mobile: ['蜂窝网络', 720, 60, 3],
  fluid: ['高帧率', 1080, 120, 24],
  hd: ['超清', 2160, 60, 42],
  custom: ['自定义', 1080, 60, 15],
}
let prefs = Object.assign(
  {
    quality: 'auto',
    transport: 'auto',
    mode: 'touch',
    stats: false,
    remap: true,
    localCursor: true,
    lowDelay: true,
    stableDetail: /iPhone|iPad|Android/i.test(navigator.userAgent) ||
      (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1),
    height: 1080,
    fps: 60,
    rate: 15,
  },
  read('settings', {}),
)
let data = null,
  tab = 'home',
  locked = false,
  refreshing = false,
  deviceEpoch = 0,
  noticeTimer,
  modal = '',
  live = null
let historyList = read('history', [])
if (!Array.isArray(historyList)) historyList = []
else historyList = historyList.filter(r => r && typeof r === 'object' && ['mac','win'].includes(r.id)).slice(0,40)
if (!Object.hasOwn(profiles, prefs.quality)) prefs.quality = 'auto'
if (!['auto','rtc','ws'].includes(prefs.transport)) prefs.transport = 'auto'
if (!['pad','touch'].includes(prefs.mode)) prefs.mode = 'touch'
if (![720,1080,1440,2160].includes(prefs.height)) prefs.height = 1080
if (![30,60,90,120,144].includes(prefs.fps)) prefs.fps = 60
if (!Number.isInteger(prefs.rate) || prefs.rate < 2 || prefs.rate > 100) prefs.rate = 15
const device = (id) => data?.Devices.find((d) => d.ID === id)
const local = (d) => data.Local && d.ID === data.Self
const caption = (d) =>
  d.Pending ? '检测中' : !d.Online
    ? '离线'
    : d.Paused
      ? '已暂停'
      : d.Sessions
        ? d.Sessions + ' 台已连接'
        : !d.screen
          ? '待授权'
          : !d.input
            ? '仅观看'
            : '在线'
const info = (d) =>
  d.Pending ? '正在检查连接' : d.Online ? `${d.width} × ${d.height}${d.hz ? ' · ' + d.hz + ' Hz' : ''}` : '主机暂时不可达'
const value = (k, v) => `<div class="kv"><span>${k}</span><strong>${v}</strong></div>`
function toast(t) {
  clearTimeout(noticeTimer)
  $('#toast').textContent = t
  $('#toast').hidden = false
  noticeTimer = setTimeout(() => ($('#toast').hidden = true), 3200)
}
// Render the first usable host while the slower peer is still pending.
// A partial response can never stand in for a complete device list.
async function readDeviceList(response, preview) {
  const decoder = new TextDecoder()
  const reader = response.body.getReader()
  let buffer = '', final, shown = false
  try {
    for (;;) {
      const { value, done } = await reader.read()
      buffer += decoder.decode(value, { stream: !done })
      if (buffer.length > (1 << 20)) throw Error('设备状态异常')
      const lines = buffer.split('\n')
      buffer = lines.pop()
      for (const line of lines) {
        if (!line.trim()) continue
        const item = JSON.parse(line)
        if (final || !Array.isArray(item.Devices)) throw Error('设备状态异常')
        if (item.Devices.some(d => d.Pending)) {
          if (shown) throw Error('设备状态异常')
          shown = true
          preview(item)
        } else final = item
      }
      if (done) break
    }
    if (buffer.trim() || !final) throw Error('设备状态未完整返回')
    return final
  } finally {
    reader.releaseLock()
  }
}
async function api(Action, fields = {}, signal = null, preview = null) {
  const stream = Action === 'list' && !!preview && typeof ReadableStream === 'function' &&
    typeof TextDecoder === 'function' && typeof Response !== 'undefined' && 'body' in Response.prototype
  const r = await fetch('/api', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(stream ? { Accept:'application/x-ndjson, application/json' } : {}) },
    body: JSON.stringify({ Action, ...fields }),
    keepalive: Action === 'stop',
    signal: signal || AbortSignal.timeout(9500),
  })
  if (stream && r.ok && r.headers?.get('Content-Type')?.startsWith('application/x-ndjson') && r.body?.getReader)
    return readDeviceList(r, preview)
  const a = await r.json().catch(() => ({ Error: '无法连接，检查 Tailscale 和电脑上的应用' }))
  if (r.status === 401) {
    deviceEpoch++
    refreshing = false
    hideDialog()
    locked = true
    render()
  }
  if (!r.ok || a.Error) {
    const error = Error(a.Error || '请求失败')
    if (Action === 'start' && a.Ended === true) error.endedByHost = true
    throw error
  }
  return a
}
function profile() {
  const [label, h, f, r] = profiles[prefs.quality] || profiles.auto
  return prefs.quality === 'custom'
    ? { label, Height: prefs.height, FPS: prefs.fps, Rate: prefs.rate }
    : { label, Height: h, FPS: f, Rate: r }
}
function drawNav() {
  $('#nav').dataset.tab = tab
  $('#nav').innerHTML = [
    ['home', 'monitor', '我的设备'],
    ['history', 'history', '连接记录'],
    ['settings', 'settings-2', '偏好设置'],
  ]
    .map(([a, i, t]) => action(a, icon(i, 19) + t, a === tab ? 'active' : ''))
    .join('')
}
function panelEntry(d) {
  const n = d.Panels?.length || 0
  if (!d.Online || d.Paused || !d.screen || !n || (!d.Extendable && n < 2 && !d.Managed))
    return '<span>' + icon('monitor', 16) + info(d) + '</span>'
  const create = n === 1 && !d.Managed
  const label = create ? '创建扩展屏' : '管理屏幕'
  return action('screens:' + d.ID,
    '<b>' + icon(create ? 'plus' : 'screen-share', 15) + label + '</b><span>' + info(d) + '</span>',
    'panel-entry', label + ' · ' + d.Name)
}
function card(d) {
  const mine = local(d),
    ready = d.Online && d.screen && !d.Paused && !d.Busy
  let link = mine
    ? d.screen && d.input
      ? 'pairing'
      : 'details:' + d.ID
    : ready
      ? 'connect:' + d.ID
      : 'details:' + d.ID
  let label = mine
    ? d.screen && d.input
      ? '手机连接'
      : '系统授权'
    : ready
      ? d.input && !d.Controlled
        ? '远程连接'
        : '仅观看'
      : !d.Online
        ? '查看详情'
        : !d.screen
          ? '授权指引'
          : '查看状态'
  if (d.Pending) {
    link = 'refresh'
    label = '重新检查'
  }
  const boot = !d.Pending && data.KeyWake !== false && !mine && !d.Online && d.ID === 'mac'
  if (boot) {
    link = 'boot'
    label = '开机解锁'
  }
  return `<article class="card ${d.ID} ${!d.Online ? 'offline' : ''}">
  <div class="visual"><img src="${d.ID}.svg" alt=""></div>
  <div class="card-body"><div class="platform">${osIcon(d.ID)}${esc(d.OS)}${mine ? '<small>本机</small>' : ''}</div>
  ${action('details:' + d.ID, icon('ellipsis', 22), 'more', '设备详情')}
  <h2>${esc(d.Name)}</h2><div class="state ${!d.Online || d.Paused ? 'gray' : !d.screen || !d.input ? 'amber' : ''}"><i></i>${caption(d)}</div></div>
  <div class="card-bottom">${panelEntry(d)}${action(link, label + icon(boot ? 'lock-keyhole' : mine ? (d.screen && d.input ? 'qr-code' : 'shield-check') : ready ? 'arrow-right' : 'chevron-right', 17), mine ? 'btn pale' : ready ? 'btn' : 'btn light')}</div>
 </article>`
}
function shortcut(a, i, title, detail) {
  return action(
    a,
    `<span class="tile">${icon(i, 21)}</span><span class="text"><b>${title}</b><small>${detail}</small></span>${icon('chevron-right', 18)}`,
    'shortcut',
  )
}
function home() {
  let n = data.Devices.filter((d) => d.Online).length
  return `<div class="heading"><div><h1>我的设备</h1><div class="hint"><i></i>${n} 台在线 <em></em> 共 ${data.Devices.length} 台设备</div></div>
 <div class="commands">${action('refresh', icon('refresh-cw', 17), 'square', '刷新设备')}${data.Local ? action('pairing', icon('smartphone', 17) + '配对手机', 'btn outline') : action('network', icon('shield-check', 18) + '私有网络', 'btn outline')}</div></div>
 <div class="cards">${data.Devices.map(card).join('')}</div>
 <h3 class="section-title">快捷设置</h3><div class="shortcuts">
 ${shortcut('quality', 'monitor-play', '画质与帧率', profile().label + ' · ' + profile().Height + 'p / ' + profile().FPS + ' FPS')}
 ${shortcut('touch', 'mouse-pointer-click', '操控方式', prefs.mode === 'touch' ? '触屏模式' : '触控板模式')}
 ${shortcut('displays', 'screen-share', '多屏扩展', '选择主屏或独立扩展屏')}
 </div>
 <div class="foot">${icon('lock-keyhole', 14)} 连接仅限已授权的设备</div>`
}
function routeText(path) {
  switch (path) {
    case 'direct-private':
      return '私网直连'
    case 'direct-public':
      return '公网直连'
    case 'peer-relay':
      return '设备中继'
    case 'derp':
      return 'DERP 中继'
    default:
      return ''
  }
}
function records() {
  return `<div class="heading"><h1>连接记录</h1>${historyList.length ? action('clear', icon('trash-2', 16) + '清空记录', 'btn outline') : ''}</div><div class="box">${
    historyList.length
      ? historyList
          .map((h, index) => {
            const d = device(h.id)
            if (!d) return ''
            const details = [
              routeText(h.path),
              Number.isFinite(h.p95) ? '近期 P95 ' + h.p95 + ' ms' : '',
              Number.isFinite(h.peak) ? '最高 ' + h.peak + ' ms' : '',
            ].filter(Boolean)
            const again = h.extended
              ? 'screens:' + d.ID + (h.view ? ':view' : '')
              : (h.view ? 'watch:' : 'connect:') + d.ID
            return `<div class="row"><span class="tile">${osIcon(d.ID)}</span><span class="text"><b>${esc(d.Name)}${h.extended ? ' · 扩展屏' : ''}</b><small>${new Date(h.time).toLocaleString('zh-CN', { hour12: false })} · ${h.view ? '仅观看' : '远程控制'} · ${Number(h.seconds)} 秒</small>${reportLink(index,h,details)}</span>${action(again, (h.extended ? '选择副屏' : '重新连接') + icon('arrow-right', 16), 'btn pale')}</div>`
          })
          .join('')
      : '<div class="empty">' +
        icon('history', 40) +
        '<h3>还没有连接记录</h3><p>成功连接的设备会显示在这里。</p>' +
        action('home', '查看设备', 'btn') +
        '</div>'
  }</div>`
}
function settings() {
  const mine = device(data.Self)
  const access = mine?.Pending
    ? shortcut('details:' + mine.ID, 'power', '允许远程访问本机', '正在检查连接')
    : shortcut(mine?.Paused ? 'resume' : 'pause', 'power', '允许远程访问本机', mine?.Paused ? '已暂停，点击恢复' : '已开启，点击暂停')
  return `<div class="heading"><h1>偏好设置</h1></div><div class="box">
 ${shortcut('quality', 'monitor-play', '画质与帧率', profile().label)}
 ${shortcut('touch', 'mouse', '操控方式', prefs.mode === 'touch' ? '触屏模式' : '触控板模式')}
 ${data.KeyWake === false ? '' : shortcut('boot', 'lock-keyhole', 'Mac 开机解锁', 'KeyWake · 首次登录与备用方式')}
 ${shortcut('install', 'smartphone', '添加到主屏幕', 'iPhone 与 iPad')}${shortcut('network', 'network', '连接与安全', 'Tailscale · ' + (prefs.transport === 'auto' ? '自动选择' : prefs.transport === 'rtc' ? 'WebRTC' : '兼容模式'))}
 ${data.Local ? shortcut('pairing', 'qr-code', '手机配对', '用 iPhone 扫描二维码') + access + shortcut('revoke', 'unlink', '撤销手机配对', '使通过本入口配对的设备重新验证') : shortcut('logout', 'log-out', '取消此设备配对', '下次连接需要重新验证')}
 </div><div class="foot">Olanvia UU · 0.4.6</div>`
}
function render() {
  if (locked) {
    document.body.classList.add('locked')
    $('#page').innerHTML =
      `<div class="pair box"><img width="63" src="mark.svg" alt=""><h1>连接你的电脑</h1><p>在电脑端打开 Olanvia UU，点「配对手机」，输入 6 位配对码。</p><form id="pairForm"><input aria-label="配对码" autofocus id="pin" placeholder="000000" pattern="[0-9]{6}" inputmode="numeric" autocomplete="one-time-code" required maxlength="6"><button class="btn full" type="submit">配对并连接 ${icon('arrow-right', 17)}</button></form><div class="foot">${icon('shield-check', 15)} 仅限同一 Tailscale 账户</div></div>`
    $('#pairForm').onsubmit = (e) => {
      e.preventDefault()
      pair($('#pin').value)
    }
    return
  }
  if (!data) return
  document.body.classList.remove('locked')
  drawNav()
  $('#page').innerHTML = tab === 'home' ? home() : tab === 'history' ? records() : settings()
}
function fallbackEntry() {
  const alt = read('alternate', '')
  if (!/^https:\/\/[a-z0-9.-]+\.ts\.net:9460\/$/i.test(alt)) return ''
  return '<a class="btn light" href="' + esc(alt) + '">切换到另一台电脑</a>'
}
async function refresh(force = false) {
  if (live || modal === 'switching' || (locked && !force) || (refreshing && !force)) return
  const epoch = ++deviceEpoch
  refreshing = true
  const el = $('[data-do=refresh]')
  el?.classList.add('rotating')
  try {
    const next = await api('list', {}, null, data ? null : partial => {
      if (epoch !== deviceEpoch || locked || live || data) return
      data = partial
      render()
      if (typeof prepareRTC === 'function') prepareRTC()
    })
    if (epoch !== deviceEpoch || locked || live) return
    const changed =
      !data || next.Devices.length !== data.Devices.length || next.KeyWake !== data.KeyWake ||
      next.Devices.some((d) => {
        let { Ping, ...a } = d,
          { Ping: prev, ...b } = device(d.ID) || {}
        return JSON.stringify(a) !== JSON.stringify(b)
      })
    const hadPending = data?.Devices.some(d => d.Pending)
    data = next
    if (hadPending && modal === 'network') network()
    if (modal === 'boot' && device('mac')?.Online) wakeUI.online()
    locked = false
    if (!next.Local) {
      const alt = next.Devices.find((d) => d.ID !== next.Self)
      save('alternate', alt ? 'https://' + alt.Host + '/' : '')
      save('keyWakeAvailable', next.KeyWake !== false)
    }
    if (changed || force || (!$('.card') && tab === 'home')) render()
    if ((changed || force) && typeof refreshPanelSheet === 'function') refreshPanelSheet()
    if (typeof prepareRTC === 'function') prepareRTC()
    if (force && el) toast('设备状态已更新')
    $('.network').classList.remove('lost')
  } catch (e) {
    if (!locked && epoch === deviceEpoch && !live) {
      $('.network').classList.add('lost')
      if (data?.Devices.some(d => d.Pending)) {
        // A truncated preview must not leave an actionable stale picker.
        hideDialog()
        data = null
      }
      if (!data)
        $('#page').innerHTML =
          `<div class="empty"><h3>无法连接主机</h3><p>检查 Tailscale 与 Olanvia 是否正在运行。</p>${action('refresh', '重试', 'btn') + fallbackEntry()}<p>${read('keyWakeAvailable', false) ? action('boot',icon('lock-keyhole',16)+'Mac 开机解锁','btn light') : ''}</p></div>`
      else {
        data.Devices.forEach((d) => { d.Pending = d.Online = false })
        render()
        if (typeof refreshPanelSheet === 'function') refreshPanelSheet()
        if (force) toast(e.message)
        if (!$('#offlineJump') && fallbackEntry())
          $('#page').insertAdjacentHTML(
            'afterbegin',
            '<div id="offlineJump">当前入口不可用 ' + fallbackEntry() + '</div>',
          )
      }
    }
  } finally {
    if (epoch === deviceEpoch) refreshing = false
    el?.classList.remove('rotating')
  }
}
async function pair(PIN) {
  try {
    await api('pair', { PIN })
    locked = false
    await refresh(true)
  } catch (e) {
    if (!locked) {
      locked = true
      render()
    }
    toast(e.message)
  }
}
function dialog(title, content, type = '') {
  if (modal === 'boot' && type !== 'boot') wakeUI.dispose()
  if (!$('#keys').hidden) closeKeyboard()
  if (live?.ready && !live.view && (live.remoteKeys?.size || mods.size || mouseHeld || touches.size)) release()
  modal = type
  $('#sheet').innerHTML =
    `<div class="sheethead"><h2>${title}</h2>${action('close', icon('x'), 'square', '关闭')}</div>${content}`
  $('#backdrop').hidden = false
  $('#sheet').scrollTop = 0
}
function hideDialog() {
  if (modal === 'boot') wakeUI.dispose()
  if (modal === 'compose' && $('#message')) $('#message').value = ''
  if (modal === 'pair' || modal === 'boot' || modal === 'compose') $('#sheet').replaceChildren()
  modal = ''
  $('#backdrop').hidden = true
}
function confirmIt(t, s, a) {
  dialog(t, `<p>${s}</p>${action(a, '确认', 'btn full danger')}`)
}
const choices = (key, list, cur = prefs[key]) =>
  `<div class="choices">${list.map(([v, t]) => action('set:' + key + ':' + v, t, v === cur ? 'chosen' : '')).join('')}</div>`
function toggle(key, label) {
  return `<label class="kv">${label}<input type="checkbox" data-setting="${key}" ${prefs[key] ? 'checked' : ''}></label>`
}
function quality() {
  dialog(
    '画质与帧率',
    `<div class="profiles">${Object.entries(profiles)
      .map(([v, [name, h, f, r]]) =>
        action(
          'set:quality:' + v,
          `<b>${name}</b><small>${v === 'custom' ? '选择分辨率、帧率上限和码率' : h + 'p · ' + f + ' FPS · ' + r + ' Mbps'}</small>${prefs.quality === v ? icon('circle-check', 19) : ''}`,
          prefs.quality === v ? 'chosen' : '',
        ),
      )
      .join('')}</div>
 ${
   prefs.quality === 'custom'
     ? `<h4>分辨率上限</h4>${choices(
         'height',
         [720, 1080, 1440, 2160].map((h) => [h, h + 'p']),
       )}<h4>帧率上限</h4>${choices(
         'fps',
         [30, 60, 90, 120, 144].map((f) => [f, f]),
       )}<h4>目标码率 <output>${prefs.rate}</output> Mbps</h4><input id="rate" type="range" min="2" max="100" value="${prefs.rate}">`
     : ''
 }
 <p>帧率受屏幕和浏览器限制。智能均衡和蜂窝网络可在低延迟连接中调节码率。</p>
 ${toggle('lowDelay', '优先低延迟')}<p>尽早显示最新画面，减少操作等待。</p>
 ${['auto','mobile'].includes(prefs.quality) ? toggle('stableDetail','稳定清晰度') +
  '<p>在 WebRTC 连接中开启优先低延迟后生效。智能均衡可在持续拥塞时降至 720p，本次连接不再反复升降。蜂窝网络保持 720p。实际清晰度仍受带宽影响。</p>' : ''}
 ${live && (!live.view || live.panel?.Primary === false) ? cursorOption() : ''}${toggle('stats', '默认显示性能数据')}${action(live ? 'reconnect' : 'close', live ? '应用并重新连接' : '完成', 'btn full')}`,
    'quality',
  )
}
function cursorOption() {
  return (
    toggle('localCursor', '本地指针') +
    '<p>指针跟随被控电脑。Mac 使用黑色白边箭头，Windows 使用白色黑边箭头。扩展屏支持独立同步。需要查看应用自定义光标时，可关闭并重连。</p>'
  )
}
function touch() {
  dialog(
    '操控方式',
    `${choices('mode', [
      ['touch', '触屏模式'],
      ['pad', '触控板模式'],
    ])}<p>${prefs.mode === 'touch' ? '轻点目标直接点击，按住后移动可拖拽。' : '单指滑动移动光标，轻点左键，按住后移动可拖拽。'}长按后松开为右键。双指滑动滚屏，双指捏合缩放，放大后用双指平移。</p>
    <p>点「键盘」可切换输入法和电脑键盘。点右侧「收起键盘」返回画面，蓝色「回车」发给远端。「快捷」使用远端电脑的剪贴板。</p>
    ${cursorOption()}${toggle('remap', '跨系统映射 Ctrl 与 ⌘')}${action('close', '完成', 'btn full')}`,
    'touch',
  )
}
function network() {
  dialog(
    '连接与安全',
    `<div class="netbox"><span class="ts"></span><b>Tailscale</b><span>私有网络</span></div>
 ${data.Devices.map((d) => value(esc(d.Name), d.Pending ? '检测中' : !d.Online ? '离线' : d.ID === data.Self ? '网页入口' : d.Ping + ' ms · 服务响应')).join('')}
 <h4>传输方式</h4>${choices('transport', [
   ['auto', '自动'],
   ['rtc', 'WebRTC'],
   ['ws', '兼容模式'],
 ])}
 <p>自动模式优先使用 WebRTC。遇到旧版 Mac 主机或 UDP 不通时，可自动使用加密 WebSocket。服务响应时间包含应用处理耗时，会话内可查看实时往返延迟和视频缓冲。</p>
 ${data.Local ? value('手机入口', esc(data.URL)) + action('pairing', '配对手机', 'btn full') : action('close', '完成', 'btn full')}`,
    'network',
  )
}
function details(id) {
  if (device(id)?.Pending) return toast('正在检查连接，请稍候')
  let d = device(id),
    mine = local(d)
  let help = !d.Online
    ? '请检查电脑是否开机，Tailscale 与 Olanvia 是否正在运行。'
    : d.Paused
      ? '已暂停远程访问，请在被控端恢复。'
      : !d.screen || !d.input
        ? d.ID === 'mac'
          ? '在 Mac 的「系统设置 → 隐私与安全」中，为 Olanvia UU 开启「录屏与系统录音」和「设备控制和数据访问」（旧版称「辅助功能」）。若找不到，点 ＋，按 ⌘⇧G 输入 ~/Applications/Olanvia UU.app。'
          : '请检查主机上的 FFmpeg 和主显示器。'
        : ''
  dialog(
    esc(d.Name),
    `${d.Online && d.screen ? action('screens:' + id, icon('screen-share', 17) + '多屏扩展 · ' + (d.Panels?.length || 1) + ' 个显示器', 'btn light full') : ''}${value('设备名称', esc(d.Name))}${value('操作系统', esc(d.OS))}${value('状态', caption(d))}${value('显示器', info(d))}${value('Tailscale 地址', esc(d.IP))}${d.Encoder ? value('编码器', esc(d.Encoder)) : ''}${help ? '<p>' + help + '</p>' : ''}
 ${data.KeyWake !== false && id === 'mac' ? action('boot', icon('lock-keyhole', 17) + '开机解锁', 'btn light full') : ''}
 ${mine ? (help && window.webkit?.messageHandlers?.permissions ? action('permissions', '前往系统授权', 'btn full') : '') + action(d.Paused ? 'resume' : 'pause', d.Paused ? '允许远程访问' : '暂停远程访问', 'btn full light') + (d.Sessions ? action('kick', '断开当前连接', 'btn full danger') : '') + action('pairing', '配对手机', 'btn full') : d.Online && d.screen && !d.Paused && !d.Busy ? action('watch:' + id, icon('eye') + '仅观看', 'btn full light') + (d.input && !d.Controlled ? action('connect:' + id, '远程连接', 'btn full') : '') : action('refresh', '刷新状态', 'btn full')}`,
    'details',
  )
}
async function pairing() {
  const { PIN, Expires, QR } = await api('pairing')
  dialog(
    '配对手机',
    `<div class="qr"><p>用 iPhone 相机扫码，在 Safari 中打开。</p><img alt="配对二维码" width="210" src="${QR}"><div>或输入一次性配对码</div><strong>${PIN.slice(0, 3)} ${PIN.slice(3)}</strong><small>有效至 ${new Date(Expires * 1000).toLocaleTimeString('zh-CN', { hour12: false })}，请勿分享</small></div>${action('copy', icon('copy', 16) + '复制网页地址', 'btn full light')}`,
    'pair',
  )
}
async function click(task) {
  const [a, id, v] = task.split(':')
  switch (a) {
    case 'home':
    case 'history':
    case 'settings':
      tab = a
      render()
      $('#content').scrollTop = 0
      break
    case 'close':
      hideDialog()
      break
    case 'report':
      showSessionReport(id)
      break
    case 'boot':
      if (device('mac')?.Pending) return toast('正在检查连接，请稍候')
      await wakeUI.open()
      break
    case 'wakeSend':
      await wakeUI.send()
      break
    case 'wakeTelegram':
      wakeUI.telegram()
      break
    case 'wakeBotEdit':
      wakeUI.edit()
      break
    case 'wakeBotSave':
      await wakeUI.saveBot()
      break
    case 'wakeCheck':
      await wakeUI.checkTunnel()
      break
    case 'wakeNetwork':
    case 'wakeJoin':
      await wakeUI.network(a === 'wakeJoin')
      break
    case 'refresh':
      hideDialog()
      await refresh(true)
      break
    case 'connect':
    case 'watch': {
      const d = device(id)
      const watch = a === 'watch' || !d.input || d.Controlled
      if (d.Panels?.length > 1) {
        panels(id, watch)
        break
      }
      hideDialog()
      await connect(d, watch)
      break
    }
    case 'displays':
      displayList()
      break
    case 'screens':
      panels(id, v === 'view')
      break
    case 'openPanel':
    case 'viewPanel': {
      const d = device(id),
        p = d.Panels.find((x) => x.ID === v)
      if (!p) throw Error('屏幕已断开，请刷新')
      hideDialog()
      await connect(d, a === 'viewPanel' || d.Controlled || !d.input, '', profile(), 0, p)
      break
    }
    case 'extendNow':
    case 'extend':
    case 'unextend': {
      deviceEpoch++
      refreshing = false
      const open = a === 'extendNow'
      const onlyView = v === 'view'
      const request = { Target: id }
      if (a !== 'unextend' && device(id)?.AutoFit) {
        request.Fit = displayFit($('#displayFit')?.value || (local(device(id)) ? 'pad' : 'auto'))
      }
      dialog(
        '多屏扩展',
        '<div class="loading"><span class="spin"></span>正在等待系统切换显示器</div>',
        'switching',
      )
      // A dismissed request must not act on a newer sheet, even if that
      // sheet is also waiting for a display and has different permissions.
      const waitNode = $('#sheet').firstElementChild
      const current = () => modal === 'switching' && !live && $('#sheet').firstElementChild === waitNode
      try {
        const r = await api(open ? 'extend' : a, request)
        if (!current()) break
        Object.assign(device(id), r.Device)
        render()
        if (!current()) break
        const d = device(id)
        const screens = d.Panels?.filter((p) => !p.Primary) || []
        const target = d.ManagedID
          ? screens.find((p) => p.ID === d.ManagedID)
          : screens.length === 1 ? screens[0] : null
        const approximate = request.Fit && target &&
          Math.abs((target.Width * request.Fit.Height) / (target.Height * request.Fit.Width) - 1) > 0.005
        if (open && !local(d) && d.Managed && target) {
          hideDialog()
          await connect(d, onlyView || !!d.Controlled || !d.input, '', profile(), 0, target)
        } else panels(id, onlyView)
        if (approximate) toast('主机使用最接近的比例，实际为 ' + target.Width + ' × ' + target.Height + '，画面等比显示')
      } catch (e) {
        if (!current()) break
        hideDialog()
        throw e
      }
      break
    }
    case 'details':
      details(id)
      break
    case 'quality':
      quality()
      break
    case 'touch':
      touch()
      break
    case 'network':
      network()
      break
    case 'install':
      installHelp()
      break
    case 'permissions':
      window.webkit?.messageHandlers?.permissions?.postMessage('request')
      hideDialog()
      break
    case 'pairing':
      await pairing()
      break
    case 'copy':
      await navigator.clipboard.writeText(data.URL + '/')
      toast('已复制网页地址')
      break
    case 'set':
      prefs[id] = ['height', 'fps', 'rate'].includes(id) ? Number(v) : v
      save('settings', prefs)
      render()
      ;({ quality, touch, network })[modal]?.()
      break
    case 'clear':
      confirmIt('清空连接记录', '仅清空此浏览器保存的连接记录。', 'clearNow')
      break
    case 'clearNow':
      historyList = []
      save('history', [])
      hideDialog()
      render()
      break
    case 'revoke':
      confirmIt('撤销所有配对', '已配对的浏览器需要重新验证，当前被控连接也会断开。', 'revokeNow')
      break
    case 'revokeNow':
      await api('revoke')
      hideDialog()
      toast('配对已撤销')
      break
    case 'pause':
    case 'resume':
    case 'kick':
      await api(a)
      hideDialog()
      await refresh(true)
      break
    case 'logout':
      await api('logout')
      location.reload()
      break
    default:
      await liveAction(a, id)
  }
}
document.addEventListener('click', (e) => {
  if (e.target === $('#backdrop')) hideDialog()
  const b = e.target.closest('[data-do]')
  if (b) click(b.dataset.do).catch((err) => toast(err.message))
})
document.addEventListener('input', (e) => {
  const t = e.target
  if (t.id === 'rate') {
    prefs.rate = Number(t.value)
    $('output').textContent = t.value
  } else if (t.dataset.setting) {
    prefs[t.dataset.setting] = t.checked
    if (live && t.dataset.setting === 'stats') $('#stats').hidden = !t.checked
  } else return
  save('settings', prefs)
})
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && !$('#backdrop').hidden) {
    e.preventDefault()
    e.stopPropagation()
    hideDialog()
  }
})
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && !locked && !live) refresh()
})
setInterval(() => {
  if (!document.hidden && !locked && !live) refresh()
}, 6000)
const code = new URLSearchParams(location.hash.slice(1)).get('pair')
if (code) {
  history.replaceState(null, '', '/')
  pair(code)
} else refresh()
