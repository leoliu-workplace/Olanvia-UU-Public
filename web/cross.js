'use strict'
// Each message still carries an absolute, normalized point. Integrate mouse
// deltas here, not on the network, so a lost packet cannot accumulate drift.
function crossOffer(s) {
  if (s.view || !s.d.Managed || s.d.Panels?.length !== 2 || s.panel?.Primary === false) return null
  const side = s.d.Panels.find(p => !p.Primary)
  return side && (!s.d.ManagedID || side.ID === s.d.ManagedID) ? side : null
}
function crossGeometry(main, side) {
  const frame = p => ({
    x: p.Left ?? 0, y: p.Top ?? 0,
    w: p.PointWidth || p.Width, h: p.PointHeight || p.Height,
  })
  if (!main?.Primary || !side || side.Primary || main.ID === side.ID) return null
  const a = frame(main), b = frame(side)
  for (const f of [a,b]) {
    if (![f.x,f.y,f.w,f.h].every(Number.isSafeInteger) || Math.min(f.w,f.h)<2 || Math.max(f.w,f.h)>32768) return null
  }
  if ((a.x+a.w !== b.x && b.x+b.w !== a.x) || Math.max(a.y,b.y) >= Math.min(a.y+a.h,b.y+b.h)) return null
  return {a,b, right:b.x>a.x, mode:'', side:false, pending:false}
}
function configureCross(s, reply) {
  const offered = crossOffer(s)
  if (!offered || s.inputVersion !== 1 || reply?.ID !== offered.ID) return
  s.cross = crossGeometry(s.d.Panels.find(p=>p.Primary),reply)
  if (s.cross) drawDock()
}
function crossStep(c, dx, dy) {
  const {a,b} = c
  c.x = clamp(c.x+dx, Math.min(a.x,b.x), Math.max(a.x+a.w,b.x+b.w)-1)
  c.side = c.x < a.x || c.x >= a.x+a.w
  const f = c.side ? b : a
  // macOS reports display origins in points. Preserve the shared seam and
  // slide along the shorter screen at a height not present on that screen.
  c.y = clamp(c.y+dy, f.y, f.y+f.h-1)
  return { x: clamp((c.x-f.x)/(f.w-1)), y: (c.y-f.y)/(f.h-1) }
}
function crossHint(s) {
  const c = s.cross
  if (!c?.mode) return
  if (!c.hint) {
    c.hint = document.createElement('div')
    c.hint.id = 'crossHint'
    c.hint.setAttribute('role','status')
    $('#viewer').appendChild(c.hint)
  }
  const where = c.side ? '鼠标在扩展屏' : '鼠标在主屏'
  const direction = c.side === c.right ? '向左' : '向右'
  c.hint.textContent = where + (c.mode === 'locked' ? ' · ' + direction + '跨屏 · Esc 退出' : ' · 点击「回主屏」或按 Esc')
  paintPointer(s)
}
function enterCross(s, mode) {
  const c=s.cross
  if (live!==s || !c?.pending || s.view || !s.ready || document.hidden) return false
  clearTimeout(c.lockTimer)
  c.pending=false
  c.mode=mode
  c.side=mode==='mapped'
  c.x=c.a.x + pos.x*(c.a.w-1)
  c.y=c.a.y + pos.y*(c.a.h-1)
  s.mouse=true
  s.touchActive=false
  $('#viewer').classList.toggle('cross-locked',mode==='locked')
  drawDock()
  crossHint(s)
  if (mode==='locked') move()
  return true
}
function leaveCross(s) {
  const c=s?.cross
  if (!c || (!c.mode && !c.pending)) return
  clearTimeout(c.lockTimer)
  c.pending=false
  if (c.mode && live===s) release()
  c.side=false
  c.mode=''
  c.hint?.remove()
  c.hint=null
  $('#viewer').classList.remove('cross-locked')
  if (document.pointerLockElement===stage) document.exitPointerLock()
  if (live===s) drawDock()
}
function crossFallback(s) {
  if (s?.cross?.pending && enterCross(s,'mapped'))
    toast('当前窗口不支持连续跨屏，鼠标已映射到扩展屏。可点击「回主屏」退出。')
}
function toggleCross(s) {
  const c=s.cross
  if (!c || s.view || !s.ready) return
  if (c.mode || c.pending) return leaveCross(s)
  if (mouseHeld || touches.size) return toast('请先松开鼠标或手指')
  release()
  c.pending=true
  if (!stage.requestPointerLock) return crossFallback(s)
  try {
    // Older embedded browsers sometimes neither reject nor fire an event.
    // Keep the explicit mapped mode usable. A late lock is released below.
    c.lockTimer=setTimeout(()=>crossFallback(s),1500)
    const pending=stage.requestPointerLock()
    pending?.catch(()=>crossFallback(s))
  } catch { crossFallback(s) }
}
document.addEventListener('pointerlockchange',()=>{
  const s=live
  if (document.pointerLockElement===stage) {
    if (s?.cross?.mode==='locked') return
    if (!s || !enterCross(s,'locked')) document.exitPointerLock()
  } else if (s?.cross?.mode==='locked') leaveCross(s)
})
document.addEventListener('pointerlockerror',()=>crossFallback(live))
document.addEventListener('mousemove',e=>{
  const s=live, c=s?.cross
  if (!s?.ready || s.view || c?.mode!=='locked' || document.pointerLockElement!==stage || document.hidden) return
  if (!e.movementX && !e.movementY) return
  const prev=c.side
  const scale=c.a.w / Math.max(1,rect().width)
  pos=crossStep(c,e.movementX*scale,e.movementY*scale)
  if (prev!==c.side) crossHint(s)
  move()
})
for (const type of ['mousedown','mouseup']) {
  document.addEventListener(type,e=>{
    if (live?.cross?.mode!=='locked' || document.pointerLockElement!==stage ||
        !live.ready || live.view || document.hidden || e.button<0 || e.button>2) return
    e.preventDefault()
    const down=type==='mousedown'
    if (down) {
      if (heldButtons.has(e.button)) return
      heldButtons.add(e.button)
    } else if (!heldButtons.delete(e.button)) return
    mouseHeld=heldButtons.size>0
    mouseButton(down,e.button)
  },true)
}
window.addEventListener('keydown',e=>{
  if (e.code!=='Escape' || (!live?.cross?.mode && !live?.cross?.pending)) return
  e.stopImmediatePropagation()
  leaveCross(live)
},true)
