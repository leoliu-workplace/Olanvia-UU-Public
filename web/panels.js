'use strict'
function panelState(d) {
  return JSON.stringify(d && [d.Name, d.Online, d.Paused, d.screen, d.input, d.Controlled,
    d.Extendable, d.Managed, d.Panels, local(d)])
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
          d.Online ? (d.Panels?.length || 1) + ' 个显示器 · ' + (d.Sessions || 0) + ' 台已连接' : '离线',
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
  if (d.Extendable && list.length === 1)
    extra =
      (local(d)
        ? action('extend:' + id, icon('plus', 18) + '开启独立扩展屏', 'btn full')
        : action(
            'extendNow:' + id + (watch ? ':view' : ''),
            icon('plus', 18) + (watch ? '开启并观看扩展屏' : '开启并连接扩展屏'),
            'btn full',
          )) + '<p>使用已配置的虚拟显示驱动。显示器连接时可能短暂闪烁，扩展屏空闲两分钟后自动关闭。</p>'
  else if (d.Managed)
    extra =
      action('unextend:' + id + (watch ? ':view' : ''), '关闭扩展屏', 'btn light full') +
      '<p>断开扩展屏连接两分钟后自动关闭。</p>'
  else if (list.length === 1)
    extra =
      '<p>系统当前只识别到主屏。' +
      (id === 'mac'
        ? '可连接另一台显示器，或在 BetterDisplay 中创建虚拟屏并设为扩展。'
        : '请在 Windows 显示设置中启用扩展桌面。') +
      '完成后刷新设备。</p>'
  if (!local(d) && !watch)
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
