'use strict'
const stage = $('#stage'),
  video = $('#screen'),
  canvas = $('#canvas'),
  ime = $('#ime')
const clamp = (v, a = 0, b = 1) => Math.min(b, Math.max(a, v))
const delay = (t) => new Promise((r) => setTimeout(r, t))
let zoom = 1,
  px = 0,
  py = 0,
  pos = { x: 0.5, y: 0.5 },
  folded = false,
  mods = new Set(),
  retrying = null
let firstRTC = true
// Chromium on Windows synchronously asks Media Foundation about *encoders*
// even for a receive-only WebRTC connection. The WebCodecs capability query
// warms the same GPU process asynchronously. No codec instance, capture
// device, peer connection or traffic is created here.
let rtcPreflight
function prepareRTC() {
  if (rtcPreflight || !firstRTC || !data || locked || document.hidden ||
      prefs.transport === 'ws' || navigator.connection?.saveData ||
      !data.Devices.some(d => d.Online && d.screen && !d.Paused) ||
      !(navigator.userAgentData?.platform === 'Windows' || navigator.platform === 'Win32') ||
      !/Chrom(?:e|ium)\//.test(navigator.userAgent) ||
      typeof window.VideoEncoder?.isConfigSupported !== 'function') return
  try {
    rtcPreflight = Promise.resolve(VideoEncoder.isConfigSupported({
      codec: 'avc1.42001f', width: 1280, height: 720, framerate: 30,
      bitrate: 3000000, hardwareAcceleration: 'prefer-hardware',
    })).then(() => {}, () => {})
  } catch {
    rtcPreflight = Promise.resolve()
  }
}
// A fast local list response can arrive before this deferred script loads.
prepareRTC()
// Scope compatibility decisions to this tab. A newly upgraded host will
// advertise support on its next handshake, including over WebSocket.
const previousHosts = new Set()
const previewEncoder = 'GDI · 启动'
function preferLegacyLink(d, view) {
  return (
    !view &&
    d.ID === 'mac' &&
    data?.Local &&
    data.Self === 'win' &&
    prefs.transport === 'auto' &&
    prefs.lowDelay !== false &&
    !!window.VideoDecoder
  )
}
$('[data-icon]').innerHTML = icon('arrow-left', 18)
function release() {
  send({ t: 'release' })
  mods.clear()
  if (!$('#keys').hidden) resetKeyboardKeys()
  touches.clear()
  gesture = null
  mouseHeld = false
  heldButtons.clear()
  if (live) {
    live.raw = null
    live.sentMouse = false
    live.remoteKeys?.clear()
  }
}
function waitText(msg) {
  $('#waiting').hidden = false
  $('#waiting').innerHTML = `<span class="spin"></span><p>${esc(msg)}</p>`
}
function seen(s) {
  if (live !== s) return
  if (s.ready) {
    if (s.pc) s.report?.picture(video.videoWidth, video.videoHeight, s.panelCursor)
    return
  }
  s.ready = Date.now()
  $('#waiting').hidden = true
  clearTimeout(s.timeout)
  s.first = Math.round(performance.now() - s.at)
  if (s.report) s.report.transitions++
  else s.report = new SessionReport(s.first)
  if (s.videoTiming) s.videoTiming.report = s.report
  if (s.pc) s.report.picture(video.videoWidth, video.videoHeight, s.panelCursor)
  else if (s.ws) s.report.picture(canvas.width, canvas.height, false)
  s.healthFrom = s.lastBeat = performance.now()
  if (s.autoDisplay) {
    folded = true
    drawDock()
    toast('轻点右下角可展开工具栏')
  }
  resizeScreen()
  keepScreenOn(s)
  if (s.cross && !s.attempt) toast('点击工具栏的「跨屏」移动鼠标和拖动窗口，按 Esc 退出')
}
async function keepScreenOn(s) {
  if (!s?.ready || s !== live || document.hidden || s.requestingWake ||
      (s.wake && !s.wake.released) || !navigator.wakeLock?.request) return
  s.requestingWake = true
  try {
    const lock = await navigator.wakeLock.request('screen')
    if (live === s && !document.hidden) s.wake = lock
    else await lock.release()
  } catch {
    // Low power mode and the OS can revoke or deny screen wake locks.
  } finally {
    s.requestingWake = false
  }
}
function controlMsg(s, d) {
  if (s !== live) return
  let m
  try { m = JSON.parse(d) } catch { return }
  if (!m || typeof m.t !== 'string') return
  if (m.t === 'input') {
    if (Number.isInteger(m.inputID) && typeof m.ok === 'boolean') s.keyReceipts?.get(m.inputID)?.finish(m.ok)
    return
  }
  if (m.t === 'error') {
    disconnect()
    toast(m.error)
    return
  }
  if (m.t === 'ping') {
    const now = performance.now()
    if (!Number.isFinite(m.time) || m.time < (s.lastPing ?? -1) || m.time > now) return
    s.lastPing = m.time
    s.rtt = Math.round(now - m.time)
    if (!document.hidden && !m.bench) s.videoTiming?.clock(m.time, now, m.clock)
    s.lastBeat = now
    if (!document.hidden) {
      if (s.ready) {
        s.peakRTT = Math.max(s.peakRTT || 0, s.rtt)
        if (!m.bench) s.report?.ping(s.rtt)
      }
      s.rttWindow ??= []
      s.rttWindow.push(s.rtt)
      if (s.rttWindow.length > 40) s.rttWindow.shift()
    }
  }
  if (m.t === 'host') {
    // Statistics from the 8 FPS startup stream do not describe the live
    // encoder. Give its replacement a fresh measurement window.
    if (s.ready && s.host?.encoder === previewEncoder && m.encoder !== previewEncoder) {
      s.mediaSample = s.playSnapshot = s.stall = null
      s.healthFrom = performance.now()
      s.bad = 0
      s.badCause = ''
    }
    s.host = m
    s.hostAt = performance.now()
    if (!document.hidden) {
      s.videoTiming?.host(m.marks, s.hostAt)
      if (s.ready) s.videoTiming?.cadence(s.hostAt, m.frames)
    }
    if (routeText(m.path)) s.lastRoute = m.path
  }
}
function drawDock() {
  const s = live
  if (!s) return
  const tool = (a, i, t) => action(a, icon(i, 21) + `<small>${t}</small>`, '', t)
  $('#dock').innerHTML = folded
    ? action('fold', icon('panel-top-open', 20), '', '展开工具栏')
    : (s.view
        ? tool('unwatch', 'eye', '仅观看')
        : tool('switch', prefs.mode === 'pad' ? 'mouse' : 'hand', prefs.mode === 'pad' ? '触控板' : '触屏') +
          (s.cross ? tool('crossMouse', 'screen-share', s.cross.mode ? '回主屏' : '跨屏') : '') +
          tool('keyboard', 'keyboard', '键盘') +
          tool('paste', 'clipboard', '文字')) +
      tool('quality', 'monitor-play', '画质') +
      tool('expand', 'maximize', '全屏') +
      tool('fold', 'panel-top-close', '收起') +
      tool('leave', 'log-out', '断开')
  $('#viewer').classList.toggle('immersive', folded)
  $('#dock').classList.toggle('fold', folded)
  $('#liveTop').hidden = folded
  paintPointer(s)
}
async function negotiate(s, fields) {
  // The PC's own mouse is a valid input source on an extended display.
  // Keep it in the video until a compatible host accepts the reverse stream.
  // Legacy hosts only understand LocalCursor, which would hide it entirely.
  const secondary = s.panel?.Primary === false
  const adjacent = crossOffer(s)
  const wantPanelCursor = secondary && s.transport === 'rtc' && s.lowDelay && prefs.localCursor !== false
  const res = await api('start', {
    Target: s.d.ID,
    ...(adjacent ? { CrossPanel: adjacent.ID } : {}),
    Transport: s.transport,
    View: s.view,
    LocalCursor: !secondary && !s.view && prefs.localCursor !== false,
    PanelCursor: wantPanelCursor,
    InputVersion: s.view ? 0 : 1,
    Keyboard: !s.view && s.d.ID === 'win' ? 1 : 0,
    LowDelay: prefs.lowDelay !== false,
    Adaptive: !!s.adaptiveRate,
    Timing: s.transport === 'rtc',
    StableDetail: !!s.stableDetail,
    ...(s.reconnectEpoch ? { ReconnectEpoch: s.reconnectEpoch } : {}),
    Panel: s.panel?.ID || '',
    ...s.quality,
    ...fields,
  })
  if (s !== live) {
    await api('stop', { Target: s.d.ID, Session: res.Session }).catch(() => {})
    throw Error('已取消')
  }
  s.id = res.Session
  if (typeof res.ReconnectEpoch === 'string' && res.ReconnectEpoch.length <= 64)
    s.reconnectEpoch = res.ReconnectEpoch
  s.panelCursor = wantPanelCursor && res.PanelCursor === true
  s.localCursor = !s.view && (secondary ? s.panelCursor : res.LocalCursor === true)
  s.inputVersion = !s.view && res.InputVersion === 1 ? 1 : 0
  s.keyboardV1 = !s.view && s.d.ID === 'win' && res.Keyboard === 1
  configureCross(s, res.CrossPanel)
  if (s.inputVersion === 1) previousHosts.delete(s.d.ID)
  paintPointer(s)
  return res
}
async function rtc(s) {
  // Edge's first PeerConnection can block the UI thread during media startup.
  // Present the connecting state first. Do not block the device list on load.
  if (firstRTC && !document.hidden) {
    prepareRTC()
    await Promise.race([delay(42), new Promise((done) => requestAnimationFrame(() => setTimeout(done, 0)))])
    if (rtcPreflight) await Promise.race([rtcPreflight, delay(5000)])
    if (s !== live) return
    if (document.hidden) return disconnect()
    firstRTC = false
  }
  const pc = (s.pc = new RTCPeerConnection({ iceServers: [], bundlePolicy: 'max-bundle' }))
  const tr = pc.addTransceiver('video', { direction: 'recvonly' })
  try {
    const arr = RTCRtpReceiver.getCapabilities('video').codecs.filter(
      (c) => /h264/i.test(c.mimeType) && /packetization-mode=1/.test(c.sdpFmtpLine),
    )
    arr.sort(
      (a, b) =>
        Number(/profile-level-id=64/i.test(b.sdpFmtpLine)) -
        Number(/profile-level-id=64/i.test(a.sdpFmtpLine)),
    )
    if (arr.length) tr.setCodecPreferences(arr)
  } catch {}
  if (prefs.lowDelay !== false) {
    for (const key of ['jitterBufferTarget', 'playoutDelayHint']) {
      try {
        if (key in tr.receiver) tr.receiver[key] = 0
      } catch {}
    }
  }
  s.control = pc.createDataChannel('control', { ordered: true })
  s.control.bufferedAmountLowThreshold = 0
  s.control.onbufferedamountlow = () => resumeCorrection(s)
  s.pointer = pc.createDataChannel('pointer', { ordered: false, maxRetransmits: 0 })
  s.pointer.bufferedAmountLowThreshold = 64
  s.pointer.onopen = s.pointer.onbufferedamountlow = () => resumeMotion(s)
  s.pointer.binaryType = s.control.binaryType = 'arraybuffer'
  s.pointer.onmessage = (e) => panelMessage(s, e.data)
  s.control.onmessage = (e) => typeof e.data === 'string' ? controlMsg(s, e.data) : panelMessage(s, e.data)
  s.control.onclose = () => failed(s, '控制通道已断开')
  pc.ontrack = (e) => {
    if (live !== s) return
    video.srcObject = new MediaStream([e.track])
    observeFrames(s)
    video.onplaying = () => {
      if (video.videoWidth) seen(s)
    }
    video.onresize = () => {
      if (video.videoWidth) seen(s)
      resizeScreen()
    }
    video.play().catch(() => {
      if (live === s) $('#waiting').innerHTML = action('play', '轻触播放', 'btn')
    })
  }
  pc.onconnectionstatechange = () => {
    if (pc.connectionState === 'failed') failed(s, '无法建立 UDP 通道')
    if (pc.connectionState === 'connected' && live === s && !s.ready) {
      waitText('正在接收桌面画面')
      clearTimeout(s.timeout)
      s.timeout = setTimeout(() => failed(s, '等待首帧超时'), 8500)
    }
  }
  const offer = await pc.createOffer()
  await pc.setLocalDescription(offer)
  const res = await negotiate(s, { SDP: offer.sdp })
  if (!s.inputVersion && s.autoTransport && preferLegacyLink(s.d, s.view)) {
    // The first generation Mac stream timestamps can stall for hundreds of
    // milliseconds. Stop the unused offer before it starts capture and use
    // the WebCodecs receiver for this version only.
    previousHosts.add(s.d.ID)
    await restart(s, 'ws', s.quality, '旧版 Mac 主机，使用低缓冲兼容通道')
    return
  }
  s.timeout = setTimeout(() => failed(s, '直连超时'), 3500)
  await pc.setRemoteDescription({ type: 'answer', sdp: res.SDP })
}
function nals(b) {
  let key = false,
    codec = ''
  for (let i = 2; i + 4 < b.length; i++) {
    if (b[i] !== 1 || b[i - 1] || b[i - 2]) continue
    const n = b[i + 1] & 31
    if (n === 7)
      codec = 'avc1.' + [b[i + 2], b[i + 3], b[i + 4]].map((a) => a.toString(16).padStart(2, '0')).join('')
    if (n === 5 || n === 1) {
      key = n === 5
      break
    }
  }
  return { key, codec }
}
async function fallback(s) {
  if (!window.VideoDecoder) throw Error('当前浏览器不支持兼容模式，请使用新版 Safari 或 Chrome')
  const r = await negotiate(s, {})
  const url =
    s.d.ID === data.Self
      ? (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host
      : 'wss://' + s.d.Host
  const ws = (s.ws = new WebSocket(url + '/stream', ['olanvia', r.Ticket]))
  ws.binaryType = 'arraybuffer'
  const ctx = canvas.getContext('2d', { alpha: false, desynchronized: true })
  s.decoder = new VideoDecoder({
    output: (frame) => {
      try {
        if (live !== s) return
        // A new, independently decodable picture has already been accepted
        // after overload. Do not spend another canvas upload on its backlog.
        if (s.presentAfter != null && frame.timestamp < s.presentAfter) {
          s.drops++
          return
        }
        if (canvas.width !== frame.displayWidth || canvas.height !== frame.displayHeight) {
          canvas.width = frame.displayWidth
          canvas.height = frame.displayHeight
          s.report?.picture(canvas.width, canvas.height, false)
          resizeScreen()
        }
        ctx.drawImage(frame, 0, 0)
        s.decoded++
        seen(s)
      } finally {
        frame.close()
      }
    },
    error: (e) => failed(s, '解码失败 ' + e.message),
  })
  ws.onmessage = (e) => {
    if (live !== s) return
    if (typeof e.data === 'string') return controlMsg(s, e.data)
    const b = new Uint8Array(e.data)
    s.bytes += b.length
    const { key, codec } = nals(b)
    if (!key && (s.awaitKey || s.decoder.decodeQueueSize > 5)) {
      // Discard the broken dependency chain. Ask once, with a bounded retry
      // if the IDR went missing. A burst of large IDRs makes congestion worse.
      s.awaitKey = true
      s.drops++
      const now = performance.now()
      if (now - (s.keyRequestedAt ?? -Infinity) >= 750) {
        s.keyRequestedAt = now
        send({ t: 'idr' })
      }
      return
    }
    const recovered = key && s.ready && (s.awaitKey || s.decoder.decodeQueueSize > 5)
    try {
      if (s.decoder.state === 'unconfigured') {
        if (!codec || !key) return
        s.decoder.configure({ codec, optimizeForLatency: true, hardwareAcceleration: 'no-preference' })
      }
      // WebKit may give all messages in one burst the same coarse clock.
      const timestamp = Math.max((s.chunkTime ?? -1) + 1, Math.floor(performance.now() * 1000))
      // The WebSocket supplied this unique ArrayBuffer. Older WebCodecs
      // implementations ignore the optional transfer list and copy instead.
      s.decoder.decode(new EncodedVideoChunk({
        type: key ? 'key' : 'delta', timestamp, data: b, transfer: [b.buffer],
      }))
      s.chunkTime = timestamp
      if (recovered) s.presentAfter = timestamp
      if (key) s.awaitKey = false
    } catch (err) {
      failed(s, err.message)
    }
  }
  ws.onclose = async (e) => {
    if (live !== s || s.failing) return
    if (e?.code === 1000 || e?.code === 1008) {
      await disconnect()
      if (!live && !retrying) toast('主机已结束连接')
      return
    }
    await failed(s, '兼容通道已关闭', e?.code === 1006)
  }
  s.timeout = setTimeout(() => failed(s, '没有收到兼容画面'), 9000)
}
// Count frames the video element kept, independently of the RTP decoder.
// Some WebKit versions expose the method but no counters for a MediaStream.
function playbackStats(s, q, now, hidden) {
  const prev = s.playSnapshot
  s.playSnapshot = null
  if (hidden || !q) return null
  const { totalVideoFrames: total, droppedVideoFrames: dropped } = q
  if (!Number.isFinite(total) || !Number.isFinite(dropped) || total <= 0 || dropped < 0 || dropped > total)
    return null
  s.playSnapshot = { total, dropped, now }
  if (!prev || now <= prev.now || total < prev.total || dropped < prev.dropped) return null
  const missed = dropped - prev.dropped
  const kept = total - prev.total - missed
  if (kept < 0) return null
  if (kept > 0) s.playbackSeen = true
  return { fps: Math.round((kept * 1000) / (now - prev.now)), missed, kept, dropped }
}
function tailLatency(samples) {
  if (!samples || samples.length < 20) return null
  return [...samples].sort((a, b) => a - b)[Math.ceil(samples.length * 0.95) - 1]
}
// Snapshot cumulative counters only once per interval. Missing reports, a new
// SSRC, counter resets and suspended pages cannot contribute to a downgrade.
function mediaInterval(s, report, now) {
  const prev = s.mediaSample
  s.mediaSample = report ? { report, now } : null
  if (!report) return null
  const { framesDecoded, bytesReceived, framesDropped } = report
  if (Number.isFinite(framesDecoded)) s.decoded = framesDecoded
  if (Number.isFinite(bytesReceived)) s.bytes = bytesReceived
  if (Number.isFinite(framesDropped)) s.drops = framesDropped
  if (!prev || prev.report.ssrc !== report.ssrc) return null
  const elapsed = now - prev.now
  if (elapsed < 500 || elapsed > 2200) return null
  const delta = (key) => {
    const a = prev.report[key],
      b = report[key]
    return Number.isFinite(a) && Number.isFinite(b) && b >= a ? b - a : null
  }
  const frames = delta('framesDecoded'),
    bytes = delta('bytesReceived')
  if (frames == null || bytes == null) return null
  const meanMs = (key, count) => {
    const total = delta(key)
    return count > 0 && total != null ? (total * 1000) / count : null
  }
  const received = delta('packetsReceived')
  // Late retransmissions can reduce packetsLost (even below zero).
  const lost = delta('packetsLost')
  const packets = received != null && lost != null ? received + lost : null
  return {
    seconds: elapsed / 1000,
    fps: Math.round((frames * 1000) / elapsed),
    bitrate: (bytes * 0.008) / elapsed,
    packets,
    loss: packets ? (100 * lost) / packets : null,
    buffer: meanMs('jitterBufferDelay', delta('jitterBufferEmittedCount')),
    decode: meanMs('totalDecodeTime', frames),
    drops: delta('framesDropped'),
    freezes: delta('freezeCount'),
  }
}

// A working control heartbeat does not imply live video. Confirm a stall
// only against independent reports of active capture. Missing metrics and
// an idle desktop are inconclusive and must never trigger a reconnection.
function stallStatus(s, sample, playback, host, now) {
  let reason = ''
  const at = s.hostAt
  if (sample && host.frames >= 12 && Number.isFinite(at) && now - at < 2400) {
    if (sample.fps === 0) reason = sample.bitrate > 0 ? '解码停滞' : '未收到视频'
    else if (sample.fps >= 8 && s.playbackSeen && playback?.fps === 0) reason = '播放停滞'
  }
  if (!reason) {
    s.stall = null
    return ''
  }
  const last = s.stall
  // Keep watching packet delivery even if not a single frame decodes. Count
  // each capture report only once. Missing bytes and a stopped renderer alone
  // do not establish congestion.
  const damaged = reason === '解码停滞' && sample.packets >= 50 && sample.loss >= 6
  if (last?.reason !== reason || at < last.at || at - last.at >= 2400) {
    s.stall = { reason, at, count: 1, losses: damaged ? 1 : 0 }
  } else if (at > last.at) {
    last.at = at
    last.count++
    last.losses = damaged ? last.losses + 1 : 0
  } else if (!damaged) {
    last.losses = 0
  }
  return s.stall.count >= 3 ? reason : '等待画面更新'
}
// If fast frames decode in full but the browser keeps presenting at a
// lower, steady cadence, show a hint. Never infer hardware refresh rate
// from a browser counter or override a manually selected quality.
function presentationHint(s, sample, playback, host, eligible) {
  let target = 0
  if (eligible && s.transport === 'rtc' && host.fps >= 90 &&
      host.frames >= host.fps * 0.9 && sample.fps >= host.fps * 0.9 &&
      Number.isFinite(sample.decode) && sample.decode < 850 / host.fps &&
      Number.isFinite(sample.buffer) && sample.buffer < 30 &&
      Number.isFinite(sample.loss) && sample.loss < 1 && !sample.freezes &&
      playback?.missed >= 8 && playback.fps < sample.fps * 0.9) {
    for (const rate of [120, 90, 60]) {
      if (Math.abs(playback.fps - rate) <= rate * 0.05) {
        target = rate
        break
      }
    }
  }
  const prev = s.presentation
  if (!target) {
    s.presentation = null
    return 0
  }
  if (prev?.target === target && prev.source === host.fps) prev.count = Math.min(3, prev.count + 1)
  else s.presentation = { source: host.fps, target, count: 1 }
  return s.presentation.count >= 3 ? target : 0
}
// A long route can have stable RTT. Use relative RTT for context, never as
// the sole trigger. The sender may intentionally skip unchanged frames.
function streamHealth(s, sample, playback, host, now) {
  const warming = !s.ready || !Number.isFinite(s.healthFrom) || now - s.healthFrom < 4000
  const preview = (host.encoder ?? s.host?.encoder) === previewEncoder
  const stall = stallStatus(s, document.hidden || warming || preview ? null : sample, playback, host, now)
  const starvation = s.adaptiveRate && s.lowDelay && s.transport === 'rtc' &&
    host.rate >= 2 && s.stall?.losses >= 2
  const quiet =
    !sample ||
    sample.bitrate <= 0 ||
    (Number.isFinite(host.frames) && host.frames < 8) ||
    (sample.fps < 8 && !(host.frames >= 12 && sample.bitrate >= 0.25))
  let state = '接收正常'
  let cause = ''
  let pathPressure = false
  const rtts = s.rttWindow
  const base = rtts?.length >= 5 ? [...rtts].sort((a, b) => a - b)[Math.floor(rtts.length / 4)] : null
  const rising = base != null && s.rtt > base + Math.max(65, base / 2)
  const presentationRate = presentationHint(s, sample, playback, host,
    !preview && !document.hidden && !warming && !stall && !quiet && !rising)
  if (preview) state = '等待硬件编码'
  else if (document.hidden || warming || !sample) state = '采样中'
  else if (starvation) {
    state = '严重丢包，画面停滞'
    cause = 'loss'
  } else if (stall) state = stall
  else if (quiet) state = '画面更新少'
  else {
    const { fps, seconds, packets, loss, buffer, decode, drops, freezes } = sample
    const frameMs = 1000 / (host.fps || s.quality.FPS)
    const missed = playback?.missed ?? 0
    const total = (playback?.fps || 0) * seconds + missed
    const behind = missed >= 5 && missed >= total * 0.3
    const decoderSlow = decode > frameMs && ((host.frames >= 12 && fps < host.frames * 0.8) || behind)
    const decoderReady = Number.isFinite(decode) && decode >= 0 && decode < frameMs * 0.65
    // With immediate playout a burst may leave several decoded frames for
    // one vsync. A new session will not fix that. A busy, fully decoded QSV
    // stream needs all three signals before acting on late, recovered packets:
    // elevated RTT, a low TWCC estimate and visible presentation loss.
    const playable = playback?.fps >= Math.max(24, host.frames * 0.45)
    pathPressure = !!(s.stableDetail && s.adaptiveRate && s.lowDelay && s.autoQuality && s.playbackSeen && playable &&
      s.d?.ID === 'win' && host.rate > 6 && host.targetKbps === host.rate * 500 &&
      host.frames >= 40 && fps >= host.frames * 0.80 && decoderReady && packets >= 80 &&
      sample.bitrate >= host.targetKbps * 0.00070 && host.estimateKbps > 0 &&
      host.estimateKbps < host.targetKbps * 0.92 && base != null && s.rtt > base + Math.max(35, base / 3) &&
      missed >= 8 && missed >= total * 0.20)
    const highLoss = packets >= 50 && loss >= 3
    const queued = buffer >= 120 || (buffer >= 65 && (rising || loss >= 1 || freezes > 0 || behind))
    const discarding = drops >= 5 && drops >= (fps * seconds + drops) * 0.3
    if (highLoss) {
      state = '网络丢包较多'
      cause = 'loss'
    } else if (queued) {
      state = '视频缓冲偏高'
      // When low-delay is off, the browser may be buffering deliberately.
      if (s.lowDelay && (buffer >= 120 || rising || loss >= 1 || behind)) cause = 'queue'
    } else if (pathPressure) {
      state = '往返波动，播放掉帧'
    } else if (presentationRate) {
      state = '播放低于解码帧率'
    } else if (decoderSlow || discarding || behind) {
      state = decoderSlow ? '解码跟不上' : discarding ? '接收端丢帧' : '播放掉帧较多'
      // A fast decoder that keeps up with capture gives us no evidence
      // that resizing will help. Retain the rescue for sustained low FPS.
      const keepSize = s.stableDetail && !discarding && decoderReady && fps >= host.frames * 0.8 && playable
      if (!keepSize) cause = 'receiver'
    } else if (host.captureMs > Math.max(100, 5 * frameMs)) state = '主机出帧间隔长'
    else if (freezes > 0) state = '播放有停顿'
    else if (rising) state = '往返延迟上升'
    else if (s.rtt > 160) state = '往返延迟较高'
  }
  if (!s.autoQuality || prefs.quality !== 'auto' || s.quality.Height <= 720 || host.height <= 720) cause = ''
  s.bad = cause ? (s.badCause === cause ? s.bad + 1 : 1) : 0
  s.badCause = cause
  return {
    state, presentationRate, reduce: s.bad >= (s.stableDetail && cause !== 'receiver' ? 7 : 4) || !!(starvation && cause), rising, starvation, pathPressure,
    active: !!starvation || (!document.hidden && !warming && !preview && !stall && !quiet),
  }
}

// A request is not an acknowledgement. Only the encoder's new target in a
// fresh host report confirms success. Never infer support from OS or version.
function planRate(s, health, sample, host, now) {
  const cap = s.quality.Rate
  const rate = host.rate
  if (!s.adaptiveRate || s.transport !== 'rtc' || !s.lowDelay ||
      !Number.isInteger(cap) || !Number.isInteger(rate) || rate < 2 || rate > cap) {
    s.ratePlan = null
    return null
  }
  const p = s.ratePlan ??= { bad: 0, good: 0, pending: 0, at: -Infinity }
  if (p.disabled) return null
  const failedProbe = rate < p.observed && now - p.probeAt < 6500
  const hostCut = rate < p.observed && (host.resize || p.pending !== rate || failedProbe)
  if (hostCut) {
    // A probe that immediately congests the path must not be repeated every
    // twelve seconds. Let a recovered transport climb in small steps again.
    p.holdMs = failedProbe ? Math.min(90000, 2 * (p.holdMs || 22000)) : 22000
    p.probeAfter = now + p.holdMs
    p.probeAt = -Infinity
  }
  p.observed = rate
  if (p.pending) {
    // A faster host-side loss response can overtake a requested decrease.
    if (rate === p.pending || (p.lowering && rate < p.pending) || hostCut) {
      p.pending = 0
      p.good = p.bad = p.room = 0
      s.bad = 0
    } else if (now - p.at >= 3500) {
      p.disabled = true
      return null
    } else return { hold: s.badCause !== 'receiver' }
  }
  // This measurement spans both the old queue and the new encoder settings.
  // Don't cut a second time based on the same set of missing packets.
  if (hostCut && !health.starvation && s.badCause !== 'receiver') {
    p.good = p.bad = p.room = 0
    s.bad = 0
    return { hold: true }
  }
  if (!health.active || !sample || host.frames < 8 || !Number.isFinite(host.frames) ||
      s.badCause === 'receiver' || sample.decode > 1000 / (host.fps || s.quality.FPS)) {
    p.good = p.bad = p.room = 0
    return null
  }
  // Older macOS helpers have no in-stream resize. Keep their 1080p
  // encoder above the rate where motion can get stuck at 30 fps.
  const fullSize = s.autoQuality && s.quality.Height > 720
  const floor = Math.min(fullSize && !host.resize ? (s.d?.ID === 'mac' ? 6 : 3) : 2, cap)
  const { loss, packets, buffer, freezes, bitrate } = sample
  // A native VBR stream at its normal target should be able to recover.
  // Older hosts and encoders with no explicit average keep the old threshold.
  const halfRate = s.d?.ID === 'win' && host.targetKbps === rate * 500
  const utilized = bitrate >= (halfRate ? rate * 0.40 : rate * 0.55)
  const lost = packets >= 50 && loss >= 1.5
  const queued = buffer >= 100 || (buffer >= 45 && (health.rising || lost || freezes > 0))
  const pressure = lost || queued || !!health.pathPressure
  const clearVideo = !pressure && packets >= 50 && loss != null && loss < 0.35 && buffer != null && buffer < 35 &&
    !freezes && (!sample.drops || (sample.drops === 1 && sample.fps >= 35)) &&
    utilized
  // A periodic RTT spike alone can keep a clean stream stuck at its lowest
  // rate forever. Decay the evidence during a spike, but never raise on it.
  // Any real video impairment still clears the entire window.
  const clear = clearVideo && !health.rising
  if (health.rising) p.rttHold = now + 2500
  p.bad = pressure ? p.bad + 1 : 0
  p.good = clear ? p.good + 1 : clearVideo ? Math.max(0, p.good - 1) : 0
  const next = Math.min(cap, rate + (rate >= 8 && !s.stableDetail ? 2 : 1))
  // A jump from 2 to 3 raises QSV's average by 50%. Don't force that
  // trial into an already full pipe just because frames arrived on time.
  // The estimate can be application-limited. Permit a cautious probe after
  // a longer clean interval even if it never rises on its own.
  const hasEstimate = halfRate && Number.isFinite(host.estimateKbps) && host.estimateKbps > 0
  const bigStep = halfRate && next >= rate * 1.45
  const roomNeeded = next * (bigStep ? 625 : 525)
  p.room = clear && hasEstimate && host.estimateKbps >= roomNeeded ? (p.room || 0) + 1 : 0
  const canProbe = clear && now >= (p.rttHold ?? 0) &&
    (!hasEstimate || p.room >= (bigStep ? 3 : 2) || p.good >= 60)
  let target = rate
  const severe = (packets >= 50 && loss >= 6) || buffer >= 160
  const softPressure = health.pathPressure && !lost && !queued
  const confirm = (s.stableDetail || softPressure) && !severe ? 3 : 2
  if ((p.bad >= confirm || health.starvation) && rate > floor && now - p.at >= 1800) {
    target = Math.max(softPressure ? 6 : floor, Math.floor(rate * (severe ? 0.56 : 0.75)))
  } else if (canProbe && p.good >= 12 && rate < cap && now - p.at >= 12000 && now >= (p.probeAfter ?? 0)) {
    target = next
    p.probeAt = now
  }
  if (target !== rate) {
    p.pending = target
    p.lowering = target < rate
    p.at = now
    p.bad = p.good = p.room = 0
    return { target, hold: true }
  }
  return { hold: pressure && rate > floor }
}

async function tick(s) {
  if (live !== s) return
  const started = performance.now()
  send({ t: 'ping', time: started, ...(!document.hidden && s.meters ? { meters: s.meters } : {}) })
  s.meters = null
  if (document.hidden || !s.ready) return
  if (started - s.lastBeat > 6500) return failed(s, '网络连接已中断')
  if (s.sampling) return
  const epoch = s.healthFrom
  let report
  s.iceRTT = null
  if (s.pc) {
    if (s.pc.connectionState === 'connected') {
      s.sampling = true
      try {
        const stats = await s.pc.getStats()
        stats.forEach((t) => {
          if (t.type === 'inbound-rtp' && (t.kind || t.mediaType) === 'video') report = t
          if (t.type === 'transport' && t.selectedCandidatePairId) {
            const pair = stats.get?.(t.selectedCandidatePairId)
            if (Number.isFinite(pair?.currentRoundTripTime))
              s.iceRTT = Math.round(pair.currentRoundTripTime * 1000)
          }
        })
      } catch {
        // The transport can be closing, or statistics unavailable on WebKit.
      } finally {
        s.sampling = false
      }
    }
  } else {
    report = { framesDecoded: s.decoded, bytesReceived: s.bytes, framesDropped: s.drops }
  }
  if (s !== live || document.hidden || s.healthFrom !== epoch) return
  const now = performance.now()
  const sample = mediaInterval(s, report, now)
  let playback = null
  if (s.pc && video.getVideoPlaybackQuality) {
    try {
      playback = playbackStats(s, video.getVideoPlaybackQuality(), now, false)
    } catch {
      s.playSnapshot = null
    }
  }
  const host = now - s.hostAt < 2400 ? s.host : {}
  playbackMeters(s, sample, playback, now)
  const health = streamHealth(s, sample, playback, host, now)
  s.report?.sample(s, sample, playback, host)
  const adaptation = planRate(s, health, sample, host, now)
  if (adaptation?.target) send({ t: 'rate', rate: adaptation.target })
  const decodedFps = sample?.fps ?? '—'
  const fps = playback?.fps ?? decodedFps
  const latency = s.rtt == null ? '—' : s.rtt + ' ms'
  const meter = $('#meter')
  meter.innerHTML = icon('signal', 16) + '<span><span class="rtt-label">往返 </span>' +
    latency + '</span><em></em><span>' + fps + ' FPS</span>'
  meter.setAttribute('aria-label', '查看性能数据，控制往返 ' + latency + '，' + fps + ' FPS')
  s.samples ??= []
  s.samples.push([Number.isFinite(fps) ? fps : null, s.rtt ?? null])
  if (s.samples.length > 40) s.samples.shift()
  if (!$('#stats').hidden) {
    const p95 = tailLatency(s.rttWindow)
    const label = playback ? '播放帧率' : s.pc ? '解码帧率' : '绘制帧率'
    const dims = s.transport === 'rtc' ? [video.videoWidth, video.videoHeight] : [canvas.width, canvas.height]
    const number = (n, unit = '', decimals = 0) => (Number.isFinite(n) ? n.toFixed(decimals) + unit : '—')
    const drops = playback?.dropped ?? report?.framesDropped
    const pli = host.pli ?? report?.pliCount
    const nack = host.nack ?? report?.nackCount
    $('#stats').innerHTML = [
      ['当前状态', health.state],
      ...(health.presentationRate ? [['节省带宽', '可试 ' + health.presentationRate + ' FPS']] : []),
      ['传输', s.transport === 'rtc' ? 'WebRTC · UDP' : 'WebSocket · TCP'],
      ...(routeText(host.path) ? [['Tailscale', routeText(host.path)]] : []),
      ...(Number.isFinite(s.iceRTT) ? [['ICE 往返', number(s.iceRTT, ' ms')]] : []),
      ['画面', dims.join(' × ')],
      ['编码', esc(host.encoder || '—')],
      ...(host.encodeUs > 0
        ? [[host.workFrames ? '等候 / 编码中位数' : '帧龄 / 编码耗时', number(host.sourceUs / 1000, '', 1) + ' / ' + number(host.encodeUs / 1000, '', 1) + ' ms']]
        : []),
      ...(host.workFrames >= 20 ? [['等候 / 编码 P95', number(host.source95 / 1000, '', 1) + ' / ' + number(host.encode95 / 1000, '', 1) + ' ms']] : []),
      ...(Number.isFinite(s.videoDelay?.tail) ? [[s.videoDelay.full ? '取帧至预计显示 P95' : '发出至预计显示 P95',
        number(s.videoDelay.tail) + ' ± ' + number(s.videoDelay.error, ' ms')]] : []),
      ...(Number.isFinite(s.videoDelay?.present) ? [['收齐至预计显示 P95', number(s.videoDelay.present, ' ms')]] : []),
      ...(Number.isFinite(s.videoDelay?.gap) ? [['视频回调间隔 P95', number(s.videoDelay.gap, ' ms')]] : []),
      [
        playback ? '采集 / 解码 / 播放' : '采集 / 解码',
        [number(host.frames), decodedFps, ...(playback ? [fps] : [])].join(' / ') + ' FPS',
      ],
      ...(host.captureMs > 0 ? [['主机最长帧间隔', number(host.captureMs, ' ms')]] : []),
      ...(Number.isFinite(report?.freezeCount)
        ? [['累计卡顿 / 丢帧', number(report.freezeCount, ' 次') + ' / ' + number(drops, ' 帧')]]
        : [['累计丢帧', number(drops, ' 帧')]]),
      p95 == null ? ['往返延迟', latency] : ['往返 / 近期 P95', number(s.rtt) + ' / ' + p95 + ' ms'],
      ['指针', s.panelCursor ? '扩展屏独立同步' : s.localCursor ? '本地即时显示' : '随画面显示'],
      ...(s.pc
        ? [['视频缓冲 / 解码', number(sample?.buffer, '', 1) + ' / ' + number(sample?.decode, '', 1) + ' ms']]
        : []),
      ...(Number.isInteger(host.rate)
        ? [[host.targetKbps ? '实时 / 峰值设置' : '实时 / 目标码率', number(sample?.bitrate, '', 1) + ' / ' + number(host.rate, ' Mbps')]]
        : [['实时码率', number(sample?.bitrate, ' Mbps', 1)]]),
      ...(host.targetKbps ? [['编码平均目标', number(host.targetKbps / 1000, ' Mbps', 1)]] : []),
      ...(s.stableDetail ? [['稳定清晰度', s.report?.pictureStats?.resizes ?
        '已调整 ' + s.report.pictureStats.resizes + ' 次' : '尺寸保持中']] : []),
      ...(s.pc ? [['丢包', number(sample?.loss, '%', 2)]] : []),
      ...(s.pc && (pli != null || nack != null)
        ? [['补帧 / 重传请求', number(pli) + ' / ' + number(nack) + ' 次']]
        : []),
      ['首帧', s.first ? s.first + ' ms' : '—'],
    ]
      .map((a) => value(...a))
      .join('')
    const curve = (col, color, limit) =>
      '<polyline fill="none" stroke="' +
      color +
      '" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" points="' +
      s.samples
        .map((a, i) =>
          a[col] == null
            ? ''
            : 201 - (s.samples.length - i - 1) * 5 + ',' + (42 - 38 * clamp(a[col] / limit)),
        )
        .join(' ') +
      '"/>'
    $('#stats').insertAdjacentHTML(
      'afterbegin',
      '<div class="chartLegend"><span>● ' +
        label +
        '</span><span>● 往返延迟</span></div><svg viewBox="0 0 204 46"><path d="M0 4H204 M0 23H204 M0 42H204" stroke="#ffffff22" stroke-dasharray="3 3"/>' +
        curve(0, '#e4eaff', Math.max(60, s.quality.FPS)) +
        curve(1, '#84b8ff', Math.max(60, ...s.samples.map((a) => a[1]))) +
        '</svg>',
    )
  }
  if (
    health.reduce && !adaptation?.hold &&
    !mouseHeld &&
    !s.remoteKeys?.size &&
    !touches.size &&
    !mods.size &&
    $('#keys').hidden &&
    $('#backdrop').hidden
  ) {
    // A deliberate quality change should not consume a connection retry.
    await restart(
      s,
      s.transport,
      { Height: 720, FPS: Math.min(60, s.quality.FPS), Rate: Math.min(s.d.ID === 'mac' && host.rate ? 3 : 5, host.rate || s.quality.Rate) },
      health.state + '，切换到 720p',
      s.attempt,
    )
  }
}
async function connect(
  d,
  view = false,
  via = '',
  quality = profile(),
  attempt = 0,
  panel = null,
  previous = null,
) {
  if (live || retrying || !d || locked) return
  if (!d.Online || d.Paused || !d.screen) {
    details(d.ID)
    return
  }
  const compatibility = previousHosts.has(d.ID) && preferLegacyLink(d, view)
  const transport = via || (prefs.transport === 'ws' || compatibility ? 'ws' : 'rtc')
  const s = (live = {
    d,
    panel,
    transport,
    view,
    quality,
    autoDisplay: !previous && view && panel?.Primary === false && d.AutoFit &&
      d.ManagedID === panel.ID && isMobileDevice(),
    attempt,
    reconnectEpoch: previous?.reconnectEpoch,
    retriedWebSocket: !!previous?.retriedWebSocket,
    // Preserve the logical session across a quality change or reconnect.
    // RTT windows, ICE and playback samples belong to one transport only.
    sessionStart: previous?.sessionStart || previous?.ready,
    report: previous?.report,
    peakRTT: previous?.peakRTT,
    lastRoute: previous?.lastRoute,
    autoQuality: prefs.quality === 'auto',
    adaptiveRate: transport === 'rtc' && prefs.lowDelay !== false && ['auto', 'mobile'].includes(prefs.quality),
    stableDetail: prefs.stableDetail === true && transport === 'rtc' &&
      prefs.lowDelay !== false && ['auto','mobile'].includes(prefs.quality),
    lowDelay: prefs.lowDelay !== false,
    autoTransport: !via && prefs.transport === 'auto',
    at: performance.now(),
    decoded: 0,
    bytes: 0,
    drops: 0,
    bad: 0,
    seq: 0,
    barrier: 0,
    lastMotion: -Infinity,
    mouse: false,
    localCursor: false,
    inputVersion: 0,
  })
  document.body.classList.add('streaming')
  $('meta[name=theme-color]').content = '#070a0e'
  $('#viewer').hidden = false
  $('#remoteName').textContent = d.Name + (panel && !panel.Primary ? ' · 扩展屏' : '')
  $('#meter').innerHTML = icon('signal', 16) + '连接中'
  $('#meter').setAttribute('aria-label', '查看性能数据，连接中')
  $('#stats').hidden = !prefs.stats
  $('#stats').innerHTML = ''
  canvas.hidden = transport === 'rtc'
  video.hidden = !canvas.hidden
  folded = previous?.wasFolded === true
  drawDock()
  zoom = 1
  pos = { x: 0.5, y: 0.5 }
  px = py = 0
  resizeScreen()
  waitText(transport === 'rtc' ? '正在连接 ' + d.Name : '正在启动兼容模式')
  s.timer = setInterval(() => tick(s), 1000)
  try {
    if (transport === 'rtc') await rtc(s)
    else await fallback(s)
  } catch (e) {
    if (live !== s) return
    if (e.endedByHost) {
      await disconnect()
      if (!live && !retrying) toast(e.message)
      return
    }
    await failed(s, e.message)
  }
}
async function failed(s, reason, abnormalSocketClose = false) {
  if (s !== live || s.failing) return
  s.failing = true
  if (
    s.transport === 'ws' &&
    !s.ready &&
    s.attempt < 2 &&
    previousHosts.has(s.d.ID) &&
    preferLegacyLink(s.d, s.view)
  ) {
    previousHosts.delete(s.d.ID)
    await restart(s, 'rtc', s.quality, '兼容通道不可用，改用 WebRTC')
    return
  }
  if (
    s.transport === 'rtc' &&
    s.attempt < 2 &&
    prefs.transport === 'auto' &&
    window.VideoDecoder &&
    (!s.ready || s.attempt > 0)
  ) {
    await restart(s, 'ws', s.quality, '切换至兼容模式')
    return
  }
  // A socket ticket is single-use. For an abnormal close before frame one,
  // request a new ticket once. Only retry hosts that can veto a stale retry.
  if (abnormalSocketClose && !s.ready && s.transport === 'ws' && s.reconnectEpoch &&
      !s.retriedWebSocket && s.attempt < 2 && !document.hidden) {
    s.retriedWebSocket = true
    await restart(s, 'ws', s.quality, '兼容通道中断，正在重试')
    return
  }
  if (s.ready && s.attempt < 2 && !document.hidden) {
    await restart(s, s.transport, s.quality, '网络波动，正在重连')
    return
  }
  await disconnect()
  toast(reason)
}
async function restart(s, via, quality, msg, attempt = s.attempt + 1) {
  if (s !== live || retrying) return
  retrying = s
  try {
    await disconnect(true)
    if (retrying !== s) return
    if (msg) toast(msg)
    await delay(220)
  } finally {
    if (retrying === s) retrying = null
  }
  if (s.cancelled || live) return
  if (locked || document.hidden || !s.d.Online || s.d.Paused || !s.d.screen) {
    finishViewer(s)
    render()
    return
  }
  await connect(s.d, s.view, via, quality, attempt, s.panel, s)
}
async function disconnect(restart = false) {
  const s = live
  if (!s) {
    if (!restart && retrying) {
      const old = retrying
      old.cancelled = true
      retrying = null
      finishViewer(old)
      render()
      refresh()
    }
    return
  }
  s.wasFolded = folded
  leaveCross(s)
  release()
  send({ t: 'bye' })
  live = null
  for (const item of s.keyReceipts?.values() || []) clearTimeout(item.timer)
  s.keyReceipts?.clear()
  stage.classList.remove('local-pointer')
  delete stage.dataset.pointerOs
  touchCursor.hidden = true
  clearTimeout(s.panelExpiry)
  s.panelTip?.remove()
  if (s.frameTicket != null) video.cancelVideoFrameCallback?.(s.frameTicket)
  clearTimeout(s.timeout)
  clearInterval(s.timer)
  video.onplaying = video.onresize = null
  if (video.srcObject) {
    video.pause()
    for (const track of video.srcObject.getTracks()) track.stop()
    video.srcObject = null
    video.load()
  }
  s.pc?.close()
  s.ws?.close()
  s.wake?.release().catch(() => {})
  if (s.decoder && s.decoder.state !== 'closed') s.decoder.close()
  canvas.width = 1
  canvas.height = 1
  if (!$('#keys').hidden) closeKeyboard(false)
  hideDialog()
  if (!restart) finishViewer(s)
  if (s.id) {
    const stopped = api('stop', { Target: s.d.ID, Session: s.id }).catch(() => {})
    // The control channel also releases the session on close. Do not wait
    // for a network timeout with the Disconnect button disabled.
    await Promise.race([stopped, delay(700)])
  }
  if (!restart && !live && !retrying) {
    render()
    refresh()
  }
}
function finishViewer(s) {
  if (s.finished) return
  s.finished = true
  const started = s.sessionStart || s.ready
  if (started) {
    historyList.unshift({
      time: started,
      id: s.d.ID,
      view: s.view,
      extended: !!s.panel && !s.panel.Primary,
      path: s.lastRoute,
      peak: s.peakRTT,
      p95: tailLatency(s.rttWindow),
      recap: s.report?.recap(),
      seconds: Math.round((Date.now() - started) / 1000),
    })
    historyList = historyList.slice(0, 40)
    save('history', historyList)
  }
  document.body.classList.remove('streaming')
  $('meta[name=theme-color]').content = '#ffffff'
  $('#viewer').hidden = true
  if (document.fullscreenElement) document.exitFullscreen().catch(() => {})
}
function resizeScreen() {
  if (!live) return
  const w = stage.clientWidth,
    h = stage.clientHeight
  const a =
    (live.transport === 'rtc' ? video.videoWidth / video.videoHeight : canvas.width / canvas.height) ||
    live.panel?.Width / live.panel?.Height || live.d.width / live.d.height ||
    1.777
  const sw = Math.min(w, h * a) * zoom,
    sh = sw / a
  const mx = Math.max(0, (sw - w) / 2),
    my = Math.max(0, (sh - h) / 2)
  px = clamp(px, -mx, mx)
  py = clamp(py, -my, my)
  const left = (w - sw) / 2 + px,
    top = (h - sh) / 2 + py
  const frame = stage.getBoundingClientRect()
  live.bounds = {
    left: frame.left + left,
    top: frame.top + top,
    x: frame.left + left,
    y: frame.top + top,
    width: sw,
    height: sh,
    leftInStage: left,
    topInStage: top,
  }
  for (const el of [video, canvas]) {
    el.style.width = sw + 'px'
    el.style.height = sh + 'px'
    el.style.left = left + 'px'
    el.style.top = top + 'px'
  }
  if (live.panelCursor) drawPanelPoint(live)
  updateCursor()
}
function rect() {
  return live?.bounds || (live?.transport === 'rtc' ? video : canvas).getBoundingClientRect()
}
function updateCursor() {
  if (touchCursor.hidden || !live?.bounds) return
  positionPointer(touchCursor, live.bounds, pos, arrowHot)
}
function absolute(x, y, allow = false) {
  const r = rect(),
    nx = (x - r.left) / r.width,
    ny = (y - r.top) / r.height
  if (!allow && (nx < 0 || nx > 1 || ny < 0 || ny > 1)) return false
  pos = { x: clamp(nx), y: clamp(ny) }
  return true
}
function mouseButton(down, b = 0) {
  if (down && mods.size) keyClickModifiers(true, b)
  send({ t: 'button', ...pos, b, down, ...(live?.cross?.side ? {side:true} : {}) })
  if (!down && !$('#keys').hidden) keyClickModifiers(false, b)
}
function move() {
  send({ t: 'move', ...pos, ...(live?.cross?.side ? {side:true} : {}) })
  updateCursor()
}
function key(code, down) {
  send({ t: 'key', code, down })
}
let touches = new Map(),
  gesture = null,
  mouseHeld = false
stage.oncontextmenu = (e) => e.preventDefault()
stage.onpointerdown = (e) => {
  if (!live?.ready || live.cross?.mode === 'locked') return
  stage.setPointerCapture(e.pointerId)
  if (e.pointerType === 'mouse') {
    if (!live.view && e.button >= 0 && e.button <= 2 && absolute(e.clientX, e.clientY)) {
      useMouse()
      heldButtons.add(e.button)
      mouseHeld = true
      mouseButton(true, e.button)
    }
    return
  }
  live.mouse = false
  live.touchActive = true
  if (live.panelCursor && !live.view) live.remotePoint = null
  touches.set(e.pointerId, [e.clientX, e.clientY])
  if (touches.size === 1) {
    gesture = {
      x: e.clientX,
      y: e.clientY,
      start: performance.now(),
      drag: false,
      moved: false,
      ok: prefs.mode === 'pad' || absolute(e.clientX, e.clientY),
    }
    paintPointer(live)
  } else {
    if (gesture?.drag) mouseButton(false)
    gesture = { multi: true, ...pairPos() }
  }
}
function pairPos() {
  const [[a, b], [c, d]] = [...touches.values()]
  return { x: (a + c) / 2, y: (b + d) / 2, dist: Math.max(1, Math.hypot(a - c, b - d)) }
}
function handlePointer(e) {
  if (!live?.ready || live.cross?.mode === 'locked') return
  if (e.pointerType === 'mouse') {
    if (live.view) return
    if (e.type === 'pointerrawupdate') {
      live.raw = { stamp: e.timeStamp, id: e.pointerId }
    } else if (e.isTrusted && live.raw?.id === e.pointerId && e.timeStamp <= live.raw.stamp + 0.25) return
    useMouse()
    const oldX = pos.x,
      oldY = pos.y
    if (absolute(e.clientX, e.clientY, mouseHeld) && (!live.sentMouse || oldX !== pos.x || oldY !== pos.y)) {
      live.sentMouse = true
      move()
    }
    return
  }
  if (!touches.has(e.pointerId) || !gesture) return
  const last = touches.get(e.pointerId)
  touches.set(e.pointerId, [e.clientX, e.clientY])
  if (gesture.multi) {
    if (touches.size !== 2) return
    const p = pairPos(),
      dx = p.x - gesture.x,
      dy = p.y - gesture.y
    if (Math.abs(p.dist - gesture.dist) > 3 || gesture.zoom) {
      gesture.zoom = true
      zoom = clamp((zoom * p.dist) / gesture.dist, 1, 4)
      gesture.dist = p.dist
      resizeScreen()
    } else if (zoom > 1) {
      px += dx
      py += dy
      resizeScreen()
    } else if (!live.view) {
      send({ t: 'wheel', dx: clamp(-dx * 3, -2000, 2000), dy: clamp(-dy * 3, -2000, 2000) })
    }
    gesture.x = p.x
    gesture.y = p.y
    return
  }
  if (live.view || !gesture.ok) return
  if (
    !gesture.moved &&
    Math.hypot(e.clientX - gesture.x, e.clientY - gesture.y) < (prefs.mode === 'pad' ? 1.5 : 5)
  )
    return
  if (!gesture.moved && performance.now() - gesture.start > 260) {
    gesture.drag = true
    mouseButton(true)
  }
  if (prefs.mode === 'pad') {
    const r = rect()
    pos.x = clamp(pos.x + ((e.clientX - (gesture.moved ? last[0] : gesture.x)) * 1.3) / r.width)
    pos.y = clamp(pos.y + ((e.clientY - (gesture.moved ? last[1] : gesture.y)) * 1.3) / r.height)
  } else absolute(e.clientX, e.clientY, true)
  gesture.moved = true
  move()
}
stage.onpointermove = handlePointer
if ('onpointerrawupdate' in window) {
  stage.addEventListener(
    'pointerrawupdate',
    (e) => {
      if (e.pointerType === 'mouse') handlePointer(e)
    },
    { passive: true },
  )
}
stage.onpointerup = (e) => {
  if (!live || live.cross?.mode === 'locked') return
  if (e.pointerType === 'mouse') {
    if (heldButtons.delete(e.button)) {
      absolute(e.clientX, e.clientY, true)
      mouseButton(false, e.button)
      mouseHeld = heldButtons.size > 0
    }
    return
  }
  touches.delete(e.pointerId)
  if (gesture && !gesture.multi && !live.view && gesture.ok) {
    if (gesture.drag) mouseButton(false)
    else if (!gesture.moved) {
      const b = performance.now() - gesture.start > 480 ? 2 : 0
      mouseButton(true, b)
      mouseButton(false, b)
    }
  }
  if (!touches.size) {
    gesture = null
    if (live.panelCursor && !live.view) {
      live.touchActive = false
      paintPointer(live)
    }
  }
}
stage.onpointercancel = release
stage.addEventListener('lostpointercapture', (e) => {
  if (live && (e.pointerType === 'mouse' ? mouseHeld : touches.has(e.pointerId))) release()
})
stage.onwheel = (e) => {
  e.preventDefault()
  if (!live || live.view) return
  send({ t: 'wheel', dx: clamp(e.deltaX, -2000, 2000), dy: clamp(e.deltaY, -2000, 2000) })
}
function mapped(code) {
  if (prefs.remap && live.d.ID === 'mac' && !/Mac|iPhone|iPad/.test(navigator.platform))
    return code.replace(/^Control/, 'Meta').replace(/^Meta/, 'Control')
  if (prefs.remap && live.d.ID === 'win' && /Mac|iPhone|iPad/.test(navigator.platform))
    return code.replace(/^Meta/, 'Control').replace(/^Control/, 'Meta')
  return code
}
for (const type of ['keydown', 'keyup'])
  window.addEventListener(type, (e) => {
    // Release the exact mapping that went down, even if focus moved to a
    // local text field or the modifier mapping changed in the meantime.
    if (type === 'keyup') {
      const code = live?.remoteKeys?.get(e.code)
      if (code) {
        live.remoteKeys.delete(e.code)
        key(code, false)
      }
      return
    }
    if (
      !live?.ready ||
      live.view ||
      !$('#keys').hidden ||
      e.defaultPrevented ||
      (e.repeat && !live.remoteKeys?.has(e.code)) ||
      !$('#backdrop').hidden ||
      document.hidden ||
      e.isComposing ||
      e.target?.isContentEditable ||
      e.target?.closest?.('input, textarea, select, [role="textbox"]') ||
      !e.code
    )
      return
    e.preventDefault()
    live.remoteKeys ??= new Map()
    const code = live.remoteKeys.get(e.code) || mapped(e.code)
    live.remoteKeys.set(e.code, code)
    key(code, true)
  })
window.addEventListener('blur', () => {
  if (!$('#keys').hidden) closeKeyboard(false)
  if (live) { leaveCross(live); release() }
})
window.addEventListener('pagehide', () => {
  if (live || retrying) disconnect()
})
document.addEventListener('visibilitychange', () => {
  if (!live) return
  live.playSnapshot = null
  live.mediaSample = null
  live.bad = 0
  live.badCause = ''
  live.ratePlan = null
  live.stall = null
  live.iceRTT = null
  live.videoTiming?.reset()
  live.meters = live.videoDelay = null
  if (document.hidden) {
    if (!$('#keys').hidden) closeKeyboard(false)
    leaveCross(live)
    live.remotePoint = null
    if (live.panelCursor) drawPanelPoint(live)
    release()
  } else {
    // A sleeping phone can resume with the old heartbeat already expired.
    // Give this connection a new probe before deciding to reconnect.
    keepScreenOn(live)
    const now = performance.now()
    live.rttWindow = []
    live.rtt = null
    live.healthFrom = live.lastBeat = live.lastPing = now
    send({ t: 'ping', time: now })
  }
})
async function liveAction(a, id) {
  if (a === 'leave' && retrying) return disconnect()
  if (!live) return
  switch (a) {
    case 'crossMouse':
      toggleCross(live)
      break
    case 'leave':
      await disconnect()
      break
    case 'stats':
      $('#stats').hidden = !$('#stats').hidden
      break
    case 'fold':
      folded = !folded
      drawDock()
      resizeScreen()
      break
    case 'switch':
      prefs.mode = prefs.mode === 'pad' ? 'touch' : 'pad'
      save('settings', prefs)
      drawDock()
      toast(prefs.mode === 'pad' ? '触控板模式' : '触屏模式')
      break
    case 'keyboard':
      if ($('#keys').hidden) openKeyboard()
      else closeKeyboard()
      break
    case 'keyHide':
      closeKeyboard()
      break
    case 'keyMode':
      switchKeyboardMode()
      break
    case 'keyGroup':
    case 'keyShortcut':
    case 'key':
      handleKeyAction(a, id)
      break
    case 'paste':
      if (!live?.ready || live.view || document.hidden) break
      dialog(
        '整段输入',
        '<p>先点电脑上的输入框。文字只会写到光标处，不会自动按回车。</p>' +
        '<textarea id="message" aria-label="整段输入" autocomplete="off" autocorrect="off" spellcheck="false" ' +
        'maxlength="1000" rows="4" placeholder="在这里输入或粘贴文字"></textarea>' +
        '<p id="messageResult" role="status" hidden></p>' +
        action('sendText', '写入电脑', 'btn full'), 'compose',
      )
      $('#message').focus({preventScroll:true})
      break
    case 'sendText':
      sendComposedText()
      break
    case 'play':
      await video.play()
      break
    case 'unwatch':
      toast('仅观看已在被控端生效，请断开后重新选择远程连接')
      break
    case 'expand':
      if (document.fullscreenElement) await document.exitFullscreen()
      else if ($('#viewer').requestFullscreen) {
        await $('#viewer')
          .requestFullscreen()
          .catch(() => {
            folded = true
            drawDock()
          })
      } else {
        folded = true
        drawDock()
        toast('转动手机进入横屏，添加到主屏幕可隐藏浏览器栏')
      }
      break
    case 'reconnect':
      hideDialog()
      await restart(live, live.transport, profile(), '正在应用新画质', 0)
      break
  }
}
