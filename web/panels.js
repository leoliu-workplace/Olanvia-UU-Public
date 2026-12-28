'use strict'
// Use the receiving screen, never the height left by a keyboard, toolbar or
// safe-area inset. A connected desktop keeps its mode until explicitly closed.
const displayPresets = [
  ['auto', '自动 · 当前设备'],
  ['pad', 'iPad 11 英寸 · 横屏', 2360, 1640],
  ['padV', 'iPad 11 英寸 · 竖屏', 1640, 2360],
  ['phone', 'iPhone 16 Pro Max · 横屏', 2868, 1320],
  ['phoneV', 'iPhone 16 Pro Max · 竖屏', 1320, 2868],
  ['lightPhone', 'iPhone 低负载 · 横屏', 1912, 880, 'win'],
  ['lightPhoneV', 'iPhone 低负载 · 竖屏', 880, 1912, 'win'],
  ['wide', '宽屏 · 16∶9', 1920, 1080],
  ['work', '宽屏 · 16∶10', 1920, 1200],
  ['classic', '标准 · 4∶3', 2048, 1536],
]
function fitPixels(width, height, scale, horizontal) {
  if (![width, height, scale].every(n => Number.isFinite(n) && n > 0))
    return {Width:2360, Height:1640}
  const short = Math.min(width, height)
  const aspect = Math.min(2.5, Math.max(width, height) / short)
  const edge = Math.max(1080, Math.min(short * scale, 3072 / aspect, Math.sqrt(4200000 / aspect)))
  let w = Math.min(3072, Math.round(edge * aspect / 4) * 4)
  const h = Math.round(edge / 4) * 4
  while (w * h > 4200000 || w * 2 > h * 5) w -= 4
  return horizontal ? {Width:w, Height:h} : {Width:h, Height:w}
}
function displayFit(choice) {
  const preset = displayPresets.find(p => p[0] === choice)
  if (preset?.length >= 4) return {Width:preset[2], Height:preset[3]}
  const screen = window.screen
  let horizontal = screen.width >= screen.height
  // Some versions of iOS report portrait CSS dimensions in both orientations.
  if (isMobileDevice()) {
    const type = screen.orientation?.type
    if (type?.startsWith('landscape') || type?.startsWith('portrait')) horizontal = type.startsWith('landscape')
    else if (typeof window.orientation === 'number') horizontal = Math.abs(window.orientation) === 90
    else horizontal = matchMedia('(orientation: landscape)').matches
  }
  return fitPixels(screen.width, screen.height, window.devicePixelRatio || 1, horizontal)
}
function fitPicker(id) {
  return '<label class="fit-picker"><span>显示比例</span><select id="displayFit" aria-label="显示比例">' +
    displayPresets.filter(p => !p[4] || p[4] === id)
      .map(([v, label]) => '<option value="' + v + '">' + label + '</option>').join('') +
    '</select></label><p id="fitPreview" aria-live="polite"></p>'
}
function updateFitPreview() {
  const picker = $('#displayFit')
  if (!picker || modal !== 'screens') return
  const { Width:w, Height:h } = displayFit(picker.value)
  const d = device($('#sheet').dataset.host)
  const detail = d?.ID === 'win' ? '优先使用驱动支持的最接近比例。' : '60 Hz · 主屏右侧。'
  const text = w + ' × ' + h + ' · ' + (w >= h ? '横屏' : '竖屏') + '。' + detail
  if ($('#fitPreview').textContent !== text) $('#fitPreview').textContent = text
}
function panelState(d) {
  return JSON.stringify(d && [d.Name, d.Online, d.Pending, d.Paused, d.screen, d.input, d.Controlled,
    d.Extendable, d.AutoFit, d.Managed, d.ManagedID, d.Headless, d.Sessions, d.Panels, local(d)])
}
// Keep the open picker in sync if another viewer creates or removes a
// display. A read-only picker must never silently change into control mode.
function refreshPanelSheet() {
  if (modal !== 'screens' && modal !== 'displays') return
  const sheet = $('#sheet'), top = sheet.scrollTop
  if (modal === 'screens') {
    const id = sheet.dataset.host, d = device(id)
    if (!d) return displayList()
    if (sheet.dataset.panelState === panelState(d)) return
    panels(id, sheet.dataset.watch === 'true')
  } else displayList()
  sheet.scrollTop = top
}
function displayList() {
  dialog(
    '多屏扩展',
    '<p>选择提供桌面的主机。其他设备可以同时接收不同的屏幕，共用一套系统键鼠。</p><div class="box">' +
      data.Devices.map((d) =>
        shortcut(
          'screens:' + d.ID,
          d.ID === 'win' ? 'laptop' : 'monitor',
          esc(d.Name),
          d.Pending ? '检测中' : d.Online ? (d.Extendable && !d.Managed && d.Panels?.length === 1 && d.screen && !d.Paused
            ? '可创建扩展屏' : (d.Panels?.length || 1) + ' 个显示器') + ' · ' + (d.Sessions || 0) + ' 台已连接' : '离线',
        ),
      ).join('') +
      '</div>',
    'displays',
  )
}
function panels(id, view = false) {
  const d = device(id)
  const previous = modal === 'screens' && $('#sheet').dataset.host === id ? $('#displayFit')?.value : null
  if (!d.Online || d.Paused || !d.screen) {
    details(id)
    return
  }
  const list = d.Panels || [],
    watch = view || !d.input || d.Controlled
  // A tablet used as a monitor must not take the host's only input slot
  // from the desktop client. Touch control remains an explicit option.
  const receiver = !!d.AutoFit && !local(d) && !watch && isMobileDevice()
  let secondary = 0
  const items = list
    .map((p) => {
      const name = p.Primary ? '主屏幕' : '扩展屏 ' + ++secondary,
        sub = p.Width + ' × ' + p.Height + (p.Hz ? ' · ' + p.Hz + ' Hz' : '')
      if (receiver && !p.Primary && d.Managed && p.ID === d.ManagedID) {
        return shortcut('viewPanel:' + id + ':' + p.ID, 'monitor', name + ' · 仅显示', sub + ' · 保留主屏控制权') +
          shortcut('openPanel:' + id + ':' + p.ID, 'mouse', '触控' + name, '使用此设备控制主机键鼠')
      }
      return local(d)
        ? value(name, sub)
        : shortcut(
            (watch ? 'viewPanel' : 'openPanel') + ':' + id + ':' + p.ID,
            'monitor',
            name,
            sub + (watch ? ' · 仅观看' : ' · 远控'),
          )
    })
    .join('')
  let help = d.Controlled
    ? '其他设备正在控制键鼠，本次连接将仅观看。'
    : local(d)
      ? '在另一台电脑或手机上选择下方屏幕，即可接收画面。'
      : '选择要连接的屏幕。各屏幕共用主机桌面，可在屏幕间拖动窗口。'
  let extra = ''
  const mac = id === 'mac'
  const blocked = mac && d.Headless && d.Sessions > 0
  if (d.Managed && !local(d) && !watch)
    help = '连接主屏后，点工具栏的「跨屏」即可把鼠标和窗口移到扩展屏。按 Esc 退出。'
  if (receiver && (d.Managed || (d.Extendable && list.length === 1)) && !blocked)
    help = '用作副屏时请选择「仅显示」，另一台电脑可同时远控主屏并跨屏拖动。'
  if (d.Managed) {
    const extended = list.find((p) => p.ID === d.ManagedID && !p.Primary)
    const main = list.find((p) => p.Primary)
    const direction = extended && main && extended.Left !== main.Left ?
      (extended.Left > main.Left ? '右' : '左') : ''
    extra =
      (direction ? '<p>扩展屏在主屏' + direction + '侧。将窗口拖过主屏' + direction + '边缘，即可移到扩展屏。</p>' : '') +
      (blocked ? '' : action('unextend:' + id + (watch ? ':view' : ''), '关闭扩展屏', 'btn light full')) +
      (mac && d.Headless
        ? '<p>这台 Mac 没有外接显示器。断开主屏和扩展屏的全部连接后，可手动关闭扩展屏，或等待两分钟自动关闭。</p>'
        : '<p>断开扩展屏连接两分钟后自动关闭。</p>')
  } else if (d.Extendable && list.length === 1) {
    const verb = mac ? '创建' : '开启'
    extra =
      (d.AutoFit && !blocked ? fitPicker(id) : '') +
      (blocked
        ? '<p>请先断开主屏连接。这台 Mac 没有外接显示器，创建扩展屏时会重新加载主屏。创建后可同时连接两块屏幕。</p>'
        : local(d)
          ? action('extend:' + id, icon('plus', 18) + verb + '独立扩展屏', 'btn full')
          : receiver
          ? action('extendNow:' + id + ':view', icon('plus', 18) + verb + '扩展屏 · 仅显示', 'btn full') +
            action('extendNow:' + id, verb + '并触控扩展屏', 'btn light full')
          : action(
              'extendNow:' + id + (watch ? ':view' : ''),
              icon('plus', 18) + verb + (watch ? '并观看扩展屏' : '并连接扩展屏'),
              'btn full',
            )) +
      (mac && !local(d) && !blocked
        ? action('extend:' + id + (watch ? ':view' : ''), '仅创建，稍后连接', 'btn light full')
        : '') +
      (d.AutoFit && !blocked
        ? '<p>创建后比例固定。需要换方向时，先关闭扩展屏再创建。切换时可能短暂闪屏，' +
          (mac && d.Headless ? '所有连接断开' : '扩展屏空闲') + '两分钟后自动关闭。</p>'
        : mac ? '<p>2360 × 1640 · 60 Hz · 适合 11 英寸 iPad。新桌面在主屏右侧，切换时可能短暂闪屏。' +
        (d.Headless ? '所有连接断开' : '扩展屏空闲') + '两分钟后自动关闭。</p>'
        : '<p>使用已配置的虚拟显示驱动。显示器连接时可能短暂闪烁，扩展屏空闲两分钟后自动关闭。</p>')
  } else if (list.length === 1)
    extra =
      '<p>系统当前只识别到主屏。' +
      (id === 'mac'
        ? '当前无法创建临时扩展屏。请检查 Mac 端版本与系统兼容性，也可以连接另一台显示器并设为扩展。'
        : '请在 Windows 显示设置中启用扩展桌面。') +
      '完成后刷新设备。</p>'
  if (!local(d) && !watch && !(blocked && !d.Managed) && !(receiver && !d.Managed && d.Extendable && list.length === 1))
    extra += action('screens:' + id + ':view', icon('eye', 17) + '改为仅观看', 'btn light full')
  dialog(
    esc(d.Name) + ' · 多屏扩展',
    '<p>' + help + '</p><div class="' + (local(d) ? '' : 'box') + '">' + items + '</div>' + extra,
    'screens',
  )
  const sheet = $('#sheet')
  sheet.dataset.host = id
  sheet.dataset.watch = String(!!watch)
  sheet.dataset.panelState = panelState(d)
  const picker = $('#displayFit')
  if (picker) {
    picker.value = previous || (local(d) ? 'pad' : 'auto')
    picker.addEventListener('change', updateFitPreview)
    updateFitPreview()
  }
}
