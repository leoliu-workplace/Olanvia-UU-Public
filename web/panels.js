'use strict'
function panelState(d) {
  return JSON.stringify(d && [d.Name, d.Online, d.Paused, d.screen, d.input, d.Controlled,
    d.Extendable, d.Managed, d.ManagedID, d.Headless, d.Sessions, d.Panels, local(d)])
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
          d.Online ? (d.Extendable && !d.Managed && d.Panels?.length === 1 && d.screen && !d.Paused
            ? '可创建扩展屏' : (d.Panels?.length || 1) + ' 个显示器') + ' · ' + (d.Sessions || 0) + ' 台已连接' : '离线',
        ),
      ).join('') +
      '</div>',
    'displays',
  )
}
function panels(id, view = false) {
  const d = device(id)
  if (!d.Online || d.Paused || !d.screen) {
    details(id)
    return
  }
  const list = d.Panels || [],
    watch = view || !d.input || d.Controlled
  let secondary = 0
  const items = list
    .map((p) => {
      const name = p.Primary ? '主屏幕' : '扩展屏 ' + ++secondary,
        sub = p.Width + ' × ' + p.Height + (p.Hz ? ' · ' + p.Hz + ' Hz' : '')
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
  if (d.Managed) {
    const extended = list.find((p) => p.ID === d.ManagedID && !p.Primary)
    const right = mac && extended && extended.Left > list.find((p) => p.Primary)?.Left
    extra =
      (right ? '<p>扩展屏在主屏右侧。将窗口拖过主屏右边缘，即可移到扩展屏。</p>' : '') +
      (blocked ? '' : action('unextend:' + id + (watch ? ':view' : ''), '关闭扩展屏', 'btn light full')) +
      (mac && d.Headless
        ? '<p>这台 Mac 没有外接显示器。断开主屏和扩展屏的全部连接后，可手动关闭扩展屏，或等待两分钟自动关闭。</p>'
        : '<p>断开扩展屏连接两分钟后自动关闭。</p>')
  } else if (d.Extendable && list.length === 1) {
    const verb = mac ? '创建' : '开启'
    extra =
      (blocked
        ? '<p>请先断开主屏连接。这台 Mac 没有外接显示器，创建扩展屏时会重新加载主屏。创建后可同时连接两块屏幕。</p>'
        : local(d)
          ? action('extend:' + id, icon('plus', 18) + verb + '独立扩展屏', 'btn full')
          : action(
              'extendNow:' + id + (watch ? ':view' : ''),
              icon('plus', 18) + verb + (watch ? '并观看扩展屏' : '并连接扩展屏'),
              'btn full',
            )) +
      (mac && !local(d) && !blocked
        ? action('extend:' + id + (watch ? ':view' : ''), '仅创建，稍后连接', 'btn light full')
        : '') +
      (mac ? '<p>2360 × 1640 · 60 Hz · 适合 11 英寸 iPad。新桌面在主屏右侧，切换时可能短暂闪屏。' +
        (d.Headless ? '所有连接断开' : '扩展屏空闲') + '两分钟后自动关闭。</p>'
        : '<p>使用已配置的虚拟显示驱动。显示器连接时可能短暂闪烁，扩展屏空闲两分钟后自动关闭。</p>')
  } else if (list.length === 1)
    extra =
      '<p>系统当前只识别到主屏。' +
      (id === 'mac'
        ? '当前无法创建临时扩展屏。请检查 Mac 端版本与系统兼容性，也可以连接另一台显示器并设为扩展。'
        : '请在 Windows 显示设置中启用扩展桌面。') +
      '完成后刷新设备。</p>'
  if (!local(d) && !watch && !(blocked && !d.Managed))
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
}
