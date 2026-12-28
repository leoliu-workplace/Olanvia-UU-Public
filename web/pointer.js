'use strict'
// One latest-wins movement, never a queue of stale intermediate coordinates.
// Button transitions and the final correction travel on the reliable channel.
const heldButtons = new Set()
const touchCursor = document.querySelector('#cursor')
function channel(s, pointer = false) {
  if (s.transport === 'rtc') {
    if (pointer && s.pointer?.readyState === 'open') return s.pointer
    return s.control?.readyState === 'open' ? s.control : null
  }
  return s.ws?.readyState === 1 ? s.ws : null
}
function nextInput(s) {
  s.seq = (s.seq + 1) >>> 0 || 1
  return s.seq
}
function transmit(s, link, payload) {
  if (!link) return false
  try {
    link.send(payload)
    return true
  } catch {
    // A link can close between readyState and send(). Never abort release(),
    // pagehide cleanup or an explicit disconnect in that case.
    Promise.resolve().then(() => {
      if (live === s && !s.failing && link !== s.pointer) failed(s, '控制通道已断开')
    })
    return false
  }
}
function cancelMotion(s) {
  clearTimeout(s.flushTimer)
  clearTimeout(s.settleTimer)
  s.pending = s.flushTimer = s.settleTimer = s.correction = s.rescueAt = null
}
// The two uint16 coordinates have less than 0.04 px of error on a 4K display.
function positionPacket(s, e) {
  if (s.inputVersion !== 1) return JSON.stringify(e)
  // DataChannel.send copies the buffer in the calling task. Each session
  // has its own scratch. Keep ownership per message on other transports.
  const buf = s.transport === 'rtc' ? (s.motionBytes ??= new DataView(new ArrayBuffer(13))) :
    new DataView(new ArrayBuffer(13))
  buf.setUint8(0, e.side ? 0x58 : 0x4d)
  buf.setUint32(1, e.seq)
  buf.setUint32(5, e.after)
  buf.setUint16(9, Math.round(clamp(e.x) * 65535))
  buf.setUint16(11, Math.round(clamp(e.y) * 65535))
  return buf.buffer
}
// The unordered channel can stay blocked well past the last physical move.
// Keep just one correction. An ongoing drag may also use the idle control
// channel at most once per fallback interval, always with the newest sequence.
const correctionMs = 36
function motionDeadline(s) {
  if (!s.lowDelay || !Number.isFinite(s.rtt) || s.rtt < 0 ||
      s.control?.bufferedAmount !== 0) return correctionMs
  const samples = s.rttWindow
  if (s.rtt <= 24) {
    // A very short, stable route can repair a lost final point within a
    // 60 Hz refresh. Keep the original drag cap on a blocked motion pipe.
    if (s.rtt <= 12 && samples?.length >= 5 && s.pointer?.readyState === 'open' && s.pointer.bufferedAmount <= 64) {
      for (let i = samples.length - 5; i < samples.length; i++)
        if (!Number.isFinite(samples[i]) || samples[i] < 0 || samples[i] > 16) return 16
      return 12
    }
    return 16
  }
  // Moderate, steady Wi-Fi need not jump straight from 16 to 36 ms.
  if (s.rtt > 64 || !samples || samples.length < 5) return correctionMs
  for (let i = samples.length - 5; i < samples.length; i++)
    if (samples[i] > 72 || Math.abs(samples[i] - s.rtt) > 20) return correctionMs
  return 24
}
function correctMotion(s) {
  s.settleTimer = null
  const e = s.correction
  if (s !== live || !s.ready || s.view || !e || e.seq !== s.seq || e.after !== s.barrier) return
  const now = performance.now()
  // The pointer channel may drain in the same turn as the short rescue
  // timer. Prefer it while there is still time for the final correction.
  if (s.pending && now < s.settleAt && s.pointer?.readyState === 'open' && s.pointer.bufferedAmount <= 64) {
    clearTimeout(s.flushTimer)
    flushMotion(s)
  }
  const wait = Math.min(s.settleAt, s.rescueAt ?? Infinity) - now
  const control = channel(s)
  if (wait > 0 || !control || control.bufferedAmount !== 0) {
    // Drain events normally resume us immediately. Leave a bounded
    // watchdog in case a closing browser transport misses an event.
    s.settleTimer = setTimeout(() => correctMotion(s), wait > 0 ? Math.ceil(wait) : 32)
    return
  }
  transmit(s, control, positionPacket(s, e))
  s.lastCorrection = now
  if (s.pending) s.lastMotion = now
  cancelMotion(s)
}
function flushMotion(s) {
  s.flushTimer = null
  if (s !== live || !s.pending || s.view) return
  const link = channel(s, true)
  const now = performance.now()
  const wait = 4 - (now - s.lastMotion)
  const blocked = !link || link.bufferedAmount > 64 || (s.correction && link === s.control)
  if (blocked && s.correction) {
    if (s.rescueAt == null) {
      const deadline = motionDeadline(s)
      let first = deadline
      if (deadline < correctionMs && channel(s) && now - (s.lastCorrection ?? -Infinity) >= deadline) {
        // Don't stall the first movement after an idle period just because
        // the unordered channel hasn't opened. Allow a busy channel a short
        // chance to drain. Continued drags retain the usual rescue cap.
        first = link === s.control ? 0 : 8
      }
      s.rescueAt = now + first
      if (first < deadline) {
        clearTimeout(s.settleTimer)
        if (!first) return correctMotion(s)
        s.settleTimer = setTimeout(() => correctMotion(s), first)
      }
    }
  } else s.rescueAt = null
  if (wait > 0.25 || blocked) {
    const backoff = blocked && s.correction ? 24 : 4
    s.flushTimer = setTimeout(() => flushMotion(s), wait > 0.25 ? Math.ceil(wait) : backoff)
    return
  }
  const e = s.pending
  s.pending = null
  s.lastMotion = now
  transmit(s, link, positionPacket(s, e))
}
function resumeMotion(s) {
  if (s !== live || !s.ready || !s.pending || s.view) return
  clearTimeout(s.flushTimer)
  flushMotion(s)
}
function resumeCorrection(s) {
  if (s !== live || !s.correction || !s.settleTimer || s.control?.bufferedAmount !== 0) return
  if (performance.now() < Math.min(s.settleAt, s.rescueAt ?? Infinity)) return
  clearTimeout(s.settleTimer)
  correctMotion(s)
}
function send(e) {
  const s = live
  if (!s) return
  if (s.panelCursor && !s.view && (e.t === 'move' || e.t === 'button')) {
    s.localUntil = performance.now() + 140
    if (s.remotePoint) {
      s.remotePoint = null
      paintPointer(s)
    }
  }
  if (e.t === 'move') {
    if (s.view || !s.ready) return
    if (s.inputVersion === 1) {
      e.seq = nextInput(s)
      e.after = s.barrier
      if (s.transport === 'rtc') {
        s.correction = e
        const delay = motionDeadline(s)
        s.settleAt = performance.now() + delay
        if (!s.settleTimer) s.settleTimer = setTimeout(() => correctMotion(s), delay)
      }
    }
    s.pending = e
    if (!s.flushTimer) flushMotion(s)
    return
  }
  if (e.t === 'wheel') {
    if (s.view || !s.ready) return
    // Both host APIs accept only integers. Preserve sub-unit trackpad deltas
    // independently on both axes, including a change of scroll direction.
    const x = (s.wheelX || 0) + (e.dx || 0)
    const y = (s.wheelY || 0) + (e.dy || 0)
    e.dx = Math.trunc(x + Math.sign(x) * 1e-9)
    e.dy = Math.trunc(y + Math.sign(y) * 1e-9)
    s.wheelX = x - e.dx
    s.wheelY = y - e.dy
    if (!e.dx && !e.dy) return
  }
  if (e.t === 'button' || e.t === 'release') {
    if (e.t === 'release') s.wheelX = s.wheelY = 0
    cancelMotion(s)
    if (s.inputVersion === 1) e.seq = s.barrier = nextInput(s)
  }
  transmit(s, channel(s), JSON.stringify(e))
}
// The native CSS cursor, pointer-lock overlay, touch cursor and remote
// display use the very same art. Padding belongs outside the hit point.
const arrowHot = [3, 3]
function positionPointer(el, r, point, hot) {
  el.style.transform = 'translate3d(' + (r.leftInStage + r.width * point.x - hot[0]) + 'px,' +
    (r.topInStage + r.height * point.y - hot[1]) + 'px,0)'
}
function paintPointer(s) {
  const os = s.d?.ID === 'win' ? 'win' : 'mac'
  if (stage.dataset.pointerOs !== os) stage.dataset.pointerOs = os
  if (s.cross?.mode) {
    stage.classList.remove('local-pointer')
    touchCursor.hidden = s.cross.side || !s.localCursor
    updateCursor()
    return
  }
  // The OS cursor stays on the hardware cursor path, independent of the video.
  const remote = s.panelCursor && s.remotePoint && !document.hidden
  stage.classList.toggle('local-pointer', !!s.localCursor && !s.view && (!s.panelCursor || s.mouse))
  touchCursor.hidden = !!remote || s.view || s.mouse || !s.localCursor ||
    !(s.touchActive || (!s.panelCursor && prefs.mode === 'pad'))
  if (s.panelCursor) drawPanelPoint(s)
  updateCursor()
}
function useMouse() {
  if (!live.mouse) {
    live.mouse = true
    live.touchActive = false
    paintPointer(live)
  }
}

// Host to receiver only. The shape index selects a local glyph. No image,
// SVG path, global screen position or input event is accepted from the peer.
const panelGlyphs = [
  '', 'arrow',
  'M8 2H16M12 2V22M8 22H16', 'M12 1V23M1 12H23',
  'M2 12H22M7 7L2 12L7 17M17 7L22 12L17 17',
  'M12 2V22M7 7L12 2L17 7M7 17L12 22L17 17',
  'M4 4L20 20M4 11V4H11M13 20H20V13',
  'M4 20L20 4M4 13V20H11M13 4H20V11',
  'M2 12H22M12 2V22M6 8L2 12L6 16M18 8L22 12L18 16M8 6L12 2L16 6M8 18L12 22L16 18',
  'M6 13V4Q8 0 10 4V10Q12 7 14 10Q16 8 18 11Q21 10 21 14L19 22H9L2 14Q1 10 6 13Z',
  'M3 12A9 9 0 1 0 21 12A9 9 0 1 0 3 12M6 6L18 18',
  'M3 12A9 9 0 1 0 21 12A9 9 0 1 0 3 12M12 6V12L16 15',
  'M2 2L17 14L11 14L15 21L11 23L7 16L2 21ZM15 6A4 4 0 1 0 23 6A4 4 0 1 0 15 6',
]
function drawPanelPoint(s) {
  const p = s.remotePoint, r = s.bounds
  if (!p || !r || !s.ready || document.hidden) {
    if (s.panelTip) s.panelTip.hidden = true
    return
  }
  if (!s.panelTip) {
    s.panelTip = document.createElement('div')
    s.panelTip.id = 'panelCursor'
    s.panelTip.setAttribute('aria-hidden', 'true')
    stage.appendChild(s.panelTip)
  }
  const el = s.panelTip
  if (s.glyph !== p.shape) {
    s.glyph = p.shape
    const windows = s.d.ID === 'win'
    const waiting = windows && (p.shape === 11 || p.shape === 12)
    const arrow = p.shape === 1 || (windows && p.shape === 12)
    el.classList.toggle('arrow', arrow)
    el.classList.toggle('waiting', waiting)
    if (arrow || waiting) {
      s.hot = arrow ? arrowHot : [9, 9]
      el.replaceChildren()
    } else {
      const busy = p.shape === 12, hand = p.shape === 9
      s.hot = busy ? [2, 2] : hand ? [8, 3] : [12, 12]
      const path = panelGlyphs[p.shape]
      const fill = busy || hand ? (windows ? '#fff' : '#101114') : 'none'
      const outline = windows && (hand || busy) ? 1.2 : 1.7
      el.innerHTML = '<svg viewBox="0 0 24 24" width="24" height="24" fill="' + fill +
        '" stroke-linejoin="round" stroke-linecap="round"><path d="' + path +
        '" stroke="white" stroke-width="3.6"/><path d="' + path + '" stroke="#101114" stroke-width="' + outline + '"/></svg>'
    }
  }
  if (el.hidden) el.hidden = false
  positionPointer(el, r, p, s.hot)
}
// Keep one watchdog per receiver instead of cancelling and allocating a
// timer on every pointer sample. Its deadline follows even duplicate packets.
function expirePanelPoint(s) {
  s.panelExpiry = null
  if (s !== live || !s.remotePoint) return
  const wait = s.panelDeadline - performance.now()
  if (wait > 0) {
    s.panelExpiry = setTimeout(() => expirePanelPoint(s), Math.ceil(wait))
    return
  }
  s.remotePoint = null
  drawPanelPoint(s)
}
function panelMessage(s, data) {
  if (live !== s || !s.panelCursor || !(data instanceof ArrayBuffer) || data.byteLength !== 10) return
  const b = new DataView(data), seq = b.getUint32(2), shape = b.getUint8(1)
  if (b.getUint8(0) !== 0x50 || shape >= panelGlyphs.length ||
      (s.panelSeq != null && ((seq - s.panelSeq) | 0) <= 0)) return
  s.panelSeq = seq
  if (document.hidden || (!s.view && (mouseHeld || touches.size || performance.now() < s.localUntil))) return
  const next = shape ? {shape, x: b.getUint16(6) / 65535, y: b.getUint16(8) / 65535} : null
  // Do not echo a stationary local mouse back as a second pointer.
  if (next && s.mouse && Math.abs(next.x - pos.x) < 0.001 && Math.abs(next.y - pos.y) < 0.001) return
  const previous = s.remotePoint
  if (next) {
    s.panelDeadline = performance.now() + 1650
    if (!s.panelExpiry) s.panelExpiry = setTimeout(() => expirePanelPoint(s), 1650)
    if (previous && previous.x === next.x && previous.y === next.y && previous.shape === shape &&
        s.panelTip && !s.panelTip.hidden && !s.mouse && !s.touchActive) return
  } else {
    clearTimeout(s.panelExpiry)
    s.panelExpiry = null
  }
  s.remotePoint = next
  if (next) {
    s.mouse = s.touchActive = false
    // Hand the trackpad the current host position when the user switches
    // from the physical mouse to touch. Do not send it back to the host.
    if (!s.view) pos = { x: next.x, y: next.y }
  }
  if (previous && next) drawPanelPoint(s)
  else paintPointer(s)
}
