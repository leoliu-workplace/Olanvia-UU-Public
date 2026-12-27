'use strict'
// Bounded, per-connection counters. Only the numeric recap is kept in the
// existing local history. No packet data, host addresses, input or images.
class MetricWindow {
  constructor(limit = 10001) {
    this.bins = new Uint32Array(limit + 1)
    this.count = 0
  }
  add(ms) {
    if (!Number.isFinite(ms) || ms < 0) return
    this.bins[Math.min(this.bins.length - 1, Math.round(ms))]++
    this.count++
  }
  percentile(q) {
    if (this.count < (q > .5 ? 20 : 5)) return null
    let k = Math.ceil(this.count * q)
    for (let i = 0; i < this.bins.length; i++) {
      k -= this.bins[i]
      if (k <= 0) return i
    }
    return null
  }
}
class SessionReport {
  constructor(first) {
    this.first = first
    this.control = new MetricWindow()
    this.ice = new MetricWindow()
    this.buffer = new MetricWindow()
    this.high = this.transitions = this.stalls = 0
    this.freezes = null
    this.seconds = this.frames = this.lost = this.packets = 0
    this.displayed = this.missed = 0
  }
  ping(ms) {
    if (!Number.isFinite(ms) || ms < 0) return
    this.control.add(ms)
    if (ms >= 300) this.high++
  }
  // Each displayed frame contributes at most once to a given distribution.
  // Never combine rolling P95s or add percentiles from different clocks.
  receivedFrame(ms) {
    this.present ??= new MetricWindow(5000)
    this.present.add(ms)
  }
  callbackInterval(ms) {
    this.callbackGaps ??= new MetricWindow(2400)
    this.callbackGaps.add(ms)
  }
  matchedFrame(flight, full, error) {
    this.sent ??= new MetricWindow(5000)
    this.sent.add(flight)
    if (Number.isFinite(full)) {
      this.captured ??= new MetricWindow()
      this.captured.add(full)
    }
    this.clockError = Math.max(this.clockError || 0, Math.ceil(error))
  }
  picture(width, height, independent) {
    if (!Number.isInteger(width) || !Number.isInteger(height) || width <= 0 || height <= 0) return
    if (!this.pictureStats) this.pictureStats = { width, height, resizes: 0, independent: false }
    const p = this.pictureStats
    if (width !== p.width || height !== p.height) p.resizes++
    p.width = width
    p.height = height
    if (independent) p.independent = true
  }
  sample(s, interval, playback, host) {
    if (s.iceRTT > 0) this.ice.add(s.iceRTT)
    if (!interval || host.encoder === previewEncoder) return
    if (interval.packets > 0 && Number.isFinite(interval.loss)) {
      this.packets += interval.packets
      this.lost += Math.round(interval.packets * interval.loss / 100)
    }
    const stalled = s.stall?.count >= 3
    if (stalled && !this.stalled) this.stalls++
    this.stalled = stalled
    // Idle desktop cadence and browsers with inert playback counters are
    // not evidence of slow rendering. Keep missing samples out of averages.
    if (!(host.frames >= 12)) return
    if (Number.isFinite(interval.freezes) && interval.freezes >= 0)
      this.freezes = (this.freezes ?? 0) + interval.freezes
    this.buffer.add(interval.buffer)
    if (s.playbackSeen && Number.isFinite(playback?.fps) && interval.seconds > 0) {
      this.seconds += interval.seconds
      this.frames += playback.fps * interval.seconds
      if (Number.isSafeInteger(playback.kept) && playback.kept >= 0 &&
          Number.isSafeInteger(playback.missed) && playback.missed >= 0) {
        this.displayed += playback.kept
        this.missed += playback.missed
      }
    }
  }
  recap() {
    const fromCapture = this.captured?.count >= 20
    const delay = fromCapture ? this.captured : this.sent
    return {
      first: this.first, samples: this.control.count, high: this.high,
      p50: this.control.percentile(.5), p95: this.control.percentile(.95),
      ice: this.ice.percentile(.95), buffer: this.buffer.percentile(.95),
      fps: this.seconds >= 4 ? Math.round(this.frames / this.seconds * 10) / 10 : null,
      loss: this.packets >= 100 ? Math.round(this.lost * 10000 / this.packets) / 100 : null,
      freezes: this.freezes, stalls: this.stalls, changes: this.transitions,
      ...(this.pictureStats && { video: {
        ...this.pictureStats,
        fromCapture, samples: delay?.count || 0, error: this.clockError ?? null,
        delay: delay?.percentile(.95) ?? null, present: this.present?.percentile(.95) ?? null,
        ...(this.callbackGaps?.count >= 20 ? { callback95: this.callbackGaps.percentile(.95) } : {}),
        dropPct: this.displayed + this.missed >= 100 ?
          Math.round(10000 * this.missed / (this.displayed + this.missed)) / 100 : null,
      }}),
    }
  }
}
function reportLink(index, h, details) {
  if (!h.recap || typeof h.recap !== 'object')
    return details.length ? '<small class="network-recap">' + details.join(' · ') + '</small>' : ''
  const label = Number.isFinite(h.recap.p95) && h.recap.p95 >= 0
    ? '整段 P95 ' + (h.recap.p95 === 10001 ? '超过 10 秒' : h.recap.p95 + ' ms') : '连接详情'
  const path = [routeText(h.path), Number.isFinite(h.peak) && h.peak >= 0 ? '最高 ' + h.peak + ' ms' : '']
    .filter(Boolean).join(' · ')
  return (path ? '<small class="history-path">' + esc(path) + '</small>' : '') +
    action('report:' + index, icon('signal',15) + esc(label) + icon('chevron-right',14),
    'session-report-link', '查看连接表现')
}
function showSessionReport(id) {
  if (live || !/^[0-9]{1,2}$/.test(id)) return
  const h = historyList[Number(id)], r = h?.recap
  const d = h && device(h.id)
  if (!d || !r || typeof r !== 'object') return
  const ok = x => Number.isFinite(x) && x >= 0
  const number = (v, unit='') => ok(v) ? v + unit : '—'
  const ms = x => x === 10001 ? '超过 10 秒' : number(x,' ms')
  const hints = []
  const v = r.video
  const video = v && ok(v.width) && ok(v.height) && ok(v.resizes)
  const timed = video && ok(v.delay) && ok(v.error) && v.samples >= 20
  if (ok(r.high) && r.high > 0)
    hints.push('控制往返曾达到 300 毫秒。对比静止和拖动时的往返，静止时也高可先换网络。')
  else if (ok(r.p95) && ok(r.p50) && r.p95-r.p50 >= 50)
    hints.push('控制往返波动较大。电脑可优先接网线，再对比相同操作。')
  if (h.path === 'derp' || h.path === 'peer-relay')
    hints.push('结束前经过中继。两端可检查 Tailscale 是否能建立直连。')
  if (ok(r.buffer) && r.buffer >= 65)
    hints.push('视频缓冲偏高。建议开启优先低延迟，并降低码率。')
  if (ok(r.loss) && r.loss >= 1.5)
    hints.push('接收端有明显丢包。可更换网络后对比。')
  if (video && v.resizes >= 2)
    hints.push('画面尺寸发生多次变化。可在画质与帧率里开启稳定清晰度。')
  const insufficient = !ok(r.p95) || !ok(r.buffer) || !ok(r.ice)
  const card = (title, text) => '<div><small>' + title + '</small><b>' + text + '</b></div>'
  dialog('连接表现',
    '<section class="session-report"><p>' + esc(d.Name) + (h.extended?' · 扩展屏':'') +
    ' · ' + number(h.seconds,' 秒') + '</p>' +
    '<div class="session-highlights">' + card('控制往返中位数',ms(r.p50)) + card('整段往返 P95',ms(r.p95)) + '</div>' +
    value('最后网络路径', routeText(h.path) || '—') +
    (ok(h.p95) ? value('断开前近期往返 P95', ms(h.p95)) : '') +
    value('控制往返峰值', ms(h.peak)) +
    value('至少 300 ms 的往返', number(r.high) + ' / ' + number(r.samples) + ' 次') +
    value('ICE 往返 P95', ms(r.ice)) +
    value('视频缓冲 P95', ms(r.buffer)) +
    (video ? value('最后画面 / 尺寸变化', number(v.width) + ' × ' + number(v.height) + ' / ' + number(v.resizes,' 次')) : '') +
    (video && v.independent === true ? value('扩展屏指针', '已独立同步') : '') +
    (timed ? value(v.fromCapture === true ? '取帧至预计显示 P95' : '发出至预计显示 P95',
      number(v.delay) + ' ± ' + ms(v.error)) : '') +
    (video && ok(v.present) ? value('收齐至预计显示 P95', ms(v.present)) : '') +
    (video && ok(v.callback95) ? value('动态视频回调间隔 P95', ms(v.callback95)) : '') +
    value('动态画面平均播放', number(r.fps, ' FPS')) +
    (video && ok(v.dropPct) ? value('动态画面播放丢帧率', number(v.dropPct, '%')) : '') +
    value('视频丢包率', number(r.loss, '%')) +
    value('首次出画', ms(r.first)) +
    value('浏览器记录的画面停顿', number(r.freezes,' 次')) +
    value('持续停画 / 通道重建', number(r.stalls,' 次') + ' / ' + number(r.changes,' 次')) +
    (hints.length ? '<p class="session-hint">' + hints.join('') + '</p>' : '') +
    '<p class="session-note">P95 表示 95% 的采样不超过这个值。往返不含画面显示时间。' +
    (h.path === 'direct-public' ? '公网直连指对端使用公网地址。同一网络内的 IPv6 直连也可能这样显示。' : '') +
    (timed ? '预计显示来自浏览器，± 为校时误差估计，不含屏幕扫描。' : '') +
    (video && ok(v.callback95) ? '回调间隔反映浏览器通知新画面的节奏，也受页面繁忙程度影响。' : '') +
    (insufficient ? '样本不足 20 次或浏览器未提供的 P95 显示为横线。' : '') +
    '统计只保存在本机，清空连接记录时删除。</p></section>', 'report')
}
