// Loaded by the native Windows WebView2 process at the local origin only.
;(() => {
  if (window !== top || !window.chrome?.webview || document.getElementById('window-bar')) return
  const html = document.documentElement
  const post = (message) => window.chrome.webview.postMessage(message)
  html.classList.add('native-window')
  const bar = document.createElement('div')
  bar.id = 'window-bar'
  bar.innerHTML = `
    <div id="window-controls" role="group" aria-label="窗口控制">
      <button type="button" data-window="close" aria-label="关闭窗口" title="关闭窗口，保留后台服务"><span>
        <svg viewBox="0 0 12 12"><path d="m3.25 3.25 5.5 5.5m0-5.5-5.5 5.5"/></svg>
      </span></button>
      <button type="button" data-window="minimize" aria-label="最小化" title="最小化"><span>
        <svg viewBox="0 0 12 12"><path d="M2.6 6h6.8"/></svg>
      </span></button>
      <button type="button" data-window="zoom" aria-label="最大化" title="最大化"><span>
        <svg viewBox="0 0 12 12"><path class="enlarge" d="M2.8 2.8h5L2.8 7.8zm6.4 6.4h-5l5-5z"/><path class="restore" d="M5.3 5.3H.8l4.5-4.5zm1.4 1.4h4.5l-4.5 4.5z"/></svg>
      </span></button>
    </div>
    <div id="window-title">Olanvia UU</div>`
  document.body.prepend(bar)
  for (const button of bar.querySelectorAll('button')) {
    button.addEventListener('click', () => post(button.dataset.window))
  }
  const zoomButton = bar.querySelector('[data-window="zoom"]')
  const reflectState = () => {
    const name = html.classList.contains('win-maximized') ? '还原窗口' : '最大化'
    zoomButton.title = name
    zoomButton.setAttribute('aria-label', name)
  }
  new MutationObserver(reflectState).observe(html, { attributes: true, attributeFilter: ['class'] })
  reflectState()
  const focusChange = () => html.classList.toggle('inactive', !document.hasFocus())
  window.addEventListener('focus', focusChange)
  window.addEventListener('blur', focusChange)
  focusChange()
  const grips = document.createElement('div')
  grips.id = 'resize-grips'
  grips.setAttribute('aria-hidden', 'true')
  for (const edge of ['n', 'e', 's', 'w', 'ne', 'nw', 'se', 'sw']) {
    const handle = document.createElement('div')
    handle.dataset.edge = edge
    handle.style.cursor = edge + '-resize'
    grips.append(handle)
  }
  document.body.append(grips)
  const dragArea = (e) =>
    !e.target.closest('button, input, textarea, a, #nav, #sheet') &&
    e.target.closest('#window-bar, #shell header, .heading')
  let click = null
  document.addEventListener('pointerdown', (e) => {
    if (e.button !== 0 || !e.isPrimary || document.fullscreenElement) return
    if (e.target.dataset.edge) {
      e.preventDefault()
      post('size-' + e.target.dataset.edge)
      return
    }
    if (!dragArea(e)) return
    e.preventDefault()
    const now = performance.now()
    if (click && now - click.time < 420 && Math.hypot(e.screenX - click.x, e.screenY - click.y) < 4) {
      click = null
      post('zoom')
    } else {
      click = { time: now, x: e.screenX, y: e.screenY }
      post('move')
    }
  })
  // Escape is reserved for leaving native full screen. Other keys still travel
  // to the Mac while in a session, including normal Escape outside full screen.
  for (const eventName of ['keydown', 'keyup']) {
    window.addEventListener(
      eventName,
      (e) => {
        if (e.altKey && e.code === 'F4') {
          e.stopImmediatePropagation()
          e.preventDefault()
          if (e.type === 'keydown' && !e.repeat) post('close')
        } else if (e.code === 'Escape' && document.fullscreenElement && !document.querySelector('#viewer.typing') &&
                   !document.pointerLockElement && !document.querySelector('#crossHint')) {
          e.stopImmediatePropagation()
          if (e.type === 'keydown') document.exitFullscreen().catch(() => {})
        } else if (e.target.closest?.('#window-controls') && ['Enter', 'Space', 'Tab'].includes(e.code)) {
          e.stopImmediatePropagation()
        }
      },
      true,
    )
  }
})()
