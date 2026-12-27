'use strict'
// Sample the video compositor without copying pixels or reading back a canvas.
// An RTP timestamp matches one host access unit to one displayed frame.
// Missing WebKit metadata is unknown, never zero and never used for adaptation.
class VideoTiming {
  constructor() {
    this.frames = new Map()
    this.marks = new Map()
    this.delays = []
    this.receive = []
    this.clocks = []
    this.gaps = []
    this.pendingGaps = []
    this.resizes = 0
  }
  // WebKit may count decoded frames as kept even during very uneven
  // compositor callbacks. Track their timing independently, never use it
  // as a physical refresh count or as a signal to lower resolution.
  callback(now) {
    if (!this.activeAt || !Number.isFinite(now)) return
    const gap = now - this.lastCallback
    if (gap > 0 && gap <= 2400 && this.pendingGaps.length < 480)
      this.pendingGaps.push(gap)
    this.lastCallback = now
  }
  cadence(now, frames) {
    const active = Number.isFinite(now) && frames >= 12
    const span = now - this.activeAt
    if (active && this.activeAt && span >= 450 && span < 2400) {
      if (this.pendingGaps.length) {
        for (const gap of this.pendingGaps) this.report?.callbackInterval(gap)
        this.gaps.push([now, this.pendingGaps])
        if (this.gaps.length > 7) this.gaps.shift()
      }
    } else {
      this.gaps.length = 0
      this.lastCallback = undefined
    }
    this.activeAt = active ? now : undefined
    this.pendingGaps = []
  }
  clock(sent, received, micros) {
    if (!Number.isSafeInteger(micros) || micros < 0 || !Number.isFinite(sent) || !Number.isFinite(received) ||
        sent > received || received - sent > 2000) return
    const error = (received - sent) / 2 + 1
    this.clocks.push({at:received, error, offset:(sent + received) / 2 - micros / 1000})
    if (this.clocks.length > 16) this.clocks.shift()
    this.best = this.clocks.filter(c => received - c.at < 12000).reduce((a,b) => a.error <= b.error ? a : b)
  }
  host(rows, now) {
    if (!Array.isArray(rows) || rows.length > 12 || !this.best || this.best.error > 16 ||
        now - this.best.at > 12000) return
    for (const row of rows) {
      if (!Array.isArray(row) || row.length !== 3 || !row.every(Number.isSafeInteger)) continue
      const [stamp, send, work] = row
      if (stamp < 0 || stamp > 0xffffffff || send < 0 || work < -1 || work > 5000000) continue
      const at = send / 1000 + this.best.offset
      if (now - at > 4000 || at - now > this.best.error) continue
      this.marks.set(stamp,{at, work, error:this.best.error})
      if (this.marks.size > 40) this.marks.delete(this.marks.keys().next().value)
      if (this.frames.has(stamp)) this.match(stamp)
    }
  }
  display(meta) {
    const at = meta.expectedDisplayTime
    if (!Number.isFinite(at)) return
    if (Number.isFinite(meta.receiveTime) && meta.receiveTime > 0 && at >= meta.receiveTime &&
        at - meta.receiveTime < 5000) {
      this.receive.push([at, at-meta.receiveTime])
      this.report?.receivedFrame(at-meta.receiveTime)
      if (this.receive.length > 360) this.receive.shift()
    }
    const stamp=meta.rtpTimestamp
    if (!Number.isInteger(stamp) || stamp < 0 || stamp > 0xffffffff) return
    this.frames.set(stamp,at)
    if (this.frames.size > 360) this.frames.delete(this.frames.keys().next().value)
    if (this.marks.has(stamp)) this.match(stamp)
  }
  match(stamp) {
    const at=this.frames.get(stamp), m=this.marks.get(stamp)
    this.frames.delete(stamp)
    this.marks.delete(stamp)
    const flight=at-m.at
    if (flight<0 || flight>5000) return
    const full=m.work<0 ? null : flight+m.work/1000
    this.delays.push([at,flight,full,m.error])
    this.report?.matchedFrame(flight,full,m.error)
    if (this.delays.length>120) this.delays.shift()
  }
  read(now) {
    const recent=this.delays.filter(r=>now-r[0]<6500)
    const present=this.receive.filter(r=>now-r[0]<6500).map(r=>r[1])
    const gaps=this.gaps.filter(r=>now-r[0]<6500).flatMap(r=>r[1])
    const all=recent.map(r=>r[2]).filter(Number.isFinite)
    const supported=all.length>=20
    return {
      present:tailLatency(present), gap:tailLatency(gaps), tail:tailLatency(supported?all:recent.map(r=>r[1])),
      full:supported, count:supported?all.length:recent.length,
      error:recent.length?Math.ceil(Math.max(...recent.map(r=>r[3]))):null,
    }
  }
  reset() {
    this.frames.clear()
    this.marks.clear()
    this.best=null
    this.activeAt=this.lastCallback=undefined
    this.gaps.length=this.pendingGaps.length=0
    this.clocks.length=this.delays.length=this.receive.length=0
  }
}
function observeFrames(s) {
  if (s.videoTiming || s.transport!=='rtc' || !s.pc) return
  const timing=s.videoTiming=new VideoTiming()
  timing.report=s.report
  const onFrame=(now,meta)=>{
    if (s!==live || video.srcObject!==source) return
    if (!document.hidden && s.ready) {
      timing.callback(now)
      timing.display(meta)
    }
    s.frameTicket=video.requestVideoFrameCallback(onFrame)
  }
  const source=video.srcObject
  if (typeof video.requestVideoFrameCallback==='function') s.frameTicket=video.requestVideoFrameCallback(onFrame)
}
function playbackMeters(s, sample, playback, now) {
  const timing=s.videoTiming
  if (!timing || !video.videoWidth || !video.videoHeight) return
  const round=(v,k=1)=>Number.isFinite(v) && v>=0 ? Math.round(v*k) : -1
  const dims=video.videoWidth+'x'+video.videoHeight
  if (timing.dims && dims!==timing.dims) timing.resizes++
  timing.dims=dims
  const m=s.videoDelay=timing.read(now)
  s.meters={
    Width:video.videoWidth,Height:video.videoHeight,Played:round(playback?.fps),Decoded:round(sample?.fps),
    RTT:round(s.rtt),ICE:round(s.iceRTT),Buffer:round(sample?.buffer),Decode:round(sample?.decode),
    Present:round(m.present),Tail:round(m.tail),ClockError:round(m.error),Matches:m.count,Callback95:round(m.gap),
    LossBP:round(sample?.loss,100),Freeze:round(sample?.freezes),RateKbps:round(sample?.bitrate,1000),
    Resize:timing.resizes,
  }
  if (m.full) s.meters.Full=true
}
