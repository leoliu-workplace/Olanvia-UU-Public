'use strict'
const root = document.documentElement
const standalone = () =>
  window.matchMedia('(display-mode: standalone)').matches || navigator.standalone === true
function isMobileDevice() {
  return (
    /iPhone|iPad|iPod/.test(navigator.userAgent) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  )
}
let layoutFrame = 0
let layoutTimers = []
function applyViewport() {
  layoutFrame = 0
  root.classList.toggle('installed', standalone())
  root.classList.toggle('apple-touch', isMobileDevice())
  const v = window.visualViewport
  if (v && Math.abs(v.scale - 1) > 0.04) return
  const h = Math.round(v?.height || window.innerHeight),
    top = Math.max(0, Math.round(v?.pageTop ?? v?.offsetTop ?? 0))
  if (h <= 0) return
  root.style.setProperty('--visible-height', h + 'px')
  root.style.setProperty('--visible-top', top + 'px')
  const focused = document.activeElement
  if (['pin', 'message', 'wakePIN', 'wakeBot'].includes(focused?.id))
    focused.scrollIntoView({ block: 'nearest' })
  if (typeof layoutKeyboard === 'function' && !$('#keys').hidden) layoutKeyboard(h)
  if (typeof resizeScreen === 'function' && live) resizeScreen()
  if (typeof updateFitPreview === 'function' && modal === 'screens') updateFitPreview()
}
function requestLayout() {
  if (!layoutFrame) layoutFrame = requestAnimationFrame(applyViewport)
}
function settleLayout() {
  requestLayout()
  for (const timer of layoutTimers) clearTimeout(timer)
  layoutTimers = [100, 350, 750].map(wait => setTimeout(requestLayout, wait))
}
for (const type of ['resize', 'pageshow', 'orientationchange', 'focusin', 'focusout'])
  addEventListener(type, settleLayout)
window.visualViewport?.addEventListener('resize', requestLayout)
window.visualViewport?.addEventListener('scroll', requestLayout)
screen.orientation?.addEventListener?.('change', settleLayout)
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) settleLayout()
})
if ('ResizeObserver' in window) new ResizeObserver(requestLayout).observe(document.getElementById('stage'))
// WebKit can restore the cached shell before scheduling the first animation
// frame. Apply home-screen insets before mounting a dialog or input field.
applyViewport()
settleLayout()
function installHelp() {
  const browser = /CriOS/.test(navigator.userAgent) ? 'Chrome' : 'Safari'
  const text = standalone()
    ? '你正在使用主屏幕版本。可在多任务视图中切换应用，重新进入会自动刷新设备状态。'
    : '在 ' +
      browser +
      ' 的分享菜单中选择「添加到主屏幕」。如果有「作为网页 App 打开」选项，请将它打开，再轻点「添加」。找不到该选项时，请用 Safari 打开此网址。'
  dialog(
    '添加到主屏幕',
    '<div class="install"><img src="touch.png" width="60" height="60" alt=""><div><b>Olanvia UU</b><small>' +
      (standalone() ? '主屏幕应用' : 'iPhone 与 iPad') +
      '</small></div></div><p>' +
      text +
      '</p><p>主屏幕应用可能需要单独配对。请先开启 Tailscale，再从电脑端获取配对码。</p>' +
      action('close', '知道了', 'btn full'),
  )
}
if ('serviceWorker' in navigator && location.protocol === 'https:') {
  navigator.serviceWorker.register('/sw.js', { scope: '/', updateViaCache: 'none' }).catch(() => {})
}
