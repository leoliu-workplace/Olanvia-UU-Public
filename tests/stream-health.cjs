// Exercise the real viewer offline. Every navigation is intercepted and all
// media, transport and host statistics below are synthetic counters.
const { chromium, webkit } = require('../.tools/node_modules/playwright')
const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')

async function check(engine) {
  const edge = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
  const browser = await engine.launch({
    headless: true,
    ...(engine === chromium && fs.existsSync(edge) ? { executablePath: edge } : {}),
  })
  try {
    const p = await browser.newPage({
      hasTouch: true,
      viewport: { width: 820, height: 1180 },
      serviceWorkers: 'block',
    })
    const errors = []
    p.on('pageerror', (e) => errors.push(e.message))
    const origin = 'https://viewer.test'
    await p.route('**/*', async (route) => {
      const url = new URL(route.request().url())
      if (url.origin !== origin || !/^\/[\w.-]*$/.test(url.pathname)) return route.abort()
      if (url.pathname === '/api') {
        assert.equal(route.request().postDataJSON().Action, 'list')
        return route.fulfill({
          json: {
            Self: 'mac',
            Local: true,
            Devices: [
              {
                ID: 'win',
                OS: 'Windows',
                Name: 'Test',
                Online: true,
                width: 1920,
                height: 1080,
                input: true,
                screen: true,
              },
              {
                ID: 'mac',
                OS: 'macOS',
                Name: 'Local',
                Online: true,
                width: 1920,
                height: 1080,
                input: true,
                screen: true,
              },
            ],
          },
        })
      }
      return route.fulfill({ path: path.join(__dirname, '../web', url.pathname.slice(1) || 'index.html') })
    })
    await p.goto(origin)
    await p.waitForSelector('.card.win')
    await p.evaluate(async () => {
      function check(ok, name) {
        if (!ok) throw Error(name)
      }
      const base = {
        ssrc: 1,
        type: 'inbound-rtp',
        mediaType: 'video',
        framesDecoded: 30,
        bytesReceived: 500000,
        framesDropped: 0,
        packetsReceived: 500,
        packetsLost: 0,
        totalDecodeTime: 0.06,
        jitterBufferDelay: 0.3,
        jitterBufferEmittedCount: 30,
        freezeCount: 0,
      }
      const next = {
        ...base,
        framesDecoded: 90,
        bytesReceived: 2000000,
        packetsReceived: 1700,
        totalDecodeTime: 0.18,
        jitterBufferDelay: 0.9,
        jitterBufferEmittedCount: 90,
      }
      const metrics = {}
      check(!mediaInterval(metrics, base, 0), 'first sample')
      const sample = mediaInterval(metrics, next, 1000)
      check(
        sample.fps === 60 &&
          sample.bitrate === 12 &&
          sample.packets === 1200 &&
          Math.round(sample.buffer) === 10 &&
          Math.round(sample.decode) === 2,
        'interval metrics',
      )
      check(!mediaInterval(metrics, base, 2000), 'reset counters')
      check(!mediaInterval(metrics, { ...next, ssrc: 4 }, 3000), 'new stream')
      check(!mediaInterval(metrics, undefined, 4000) && !mediaInterval(metrics, base, 5000), 'missing report')
      check(!mediaInterval(metrics, next, 8500), 'background clock gap')
      const old = { framesDecoded: 0, bytesReceived: 0 }
      mediaInterval(metrics, old, 9000)
      const partial = mediaInterval(metrics, { framesDecoded: 60, bytesReceived: 6000 }, 10000)
      check(partial.loss === null && partial.decode === null && partial.buffer === null, 'partial stats')
      const host = { frames: 60, fps: 60, height: 1080, captureMs: 23 }
      const start = () => ({
        ready: 1,
        healthFrom: 0,
        rtt: 190,
        rttWindow: Array(22).fill(190),
        autoQuality: true,
        lowDelay: true,
        quality: profile(),
        bad: 0,
      })
      const loss = { ...sample, loss: 4 }
      const queued = { ...sample, buffer: 173 }
      const run = (input, changes = {}, source = host, playback = null) => {
        const s = { ...start(), ...changes }
        return Array.from({ length: 6 }, (_, i) => streamHealth(s, input, playback, source, 6000 + i * 1000))
      }
      for (const [name, rows] of Object.entries({
        longRoute: run(sample),
        rttSpike: run(sample, { rtt: 480 }),
        captureGap: run(sample, {}, { ...host, captureMs: 314 }),
        sparse: run({ ...queued, fps: 1, loss: 12 }, {}, { ...host, frames: 1 }),
        missing: run(null),
        noBytes: run({ ...loss, bitrate: 0 }),
        startupPreview: run(queued, {}, { ...host, frames: 8, encoder: 'GDI · 启动' }),
        smallSample: run({ ...loss, packets: 7 }),
        disabledHint: run(queued, { lowDelay: false }),
        manual: run(loss, { autoQuality: false }),
        alreadyReduced: run(loss, { quality: { Height: 720, FPS: 60 } }),
        lowSource: run(loss, {}, { ...host, height: 720 }),
        notReady: run(loss, { ready: 0 }),
        warming: run(loss, { healthFrom: 9000 }),
        minorDrops: run(sample, {}, host, { fps: 55, missed: 5 }),
      }))
        check(!rows.some((row) => row.reduce), name + ' false downgrade')
      for (const [rows, label] of [
        [run(loss), '网络丢包较多'],
        [run(queued), '视频缓冲偏高'],
        [run({ ...sample, fps: 32, decode: 26 }), '解码跟不上'],
        [run(sample, {}, host, { fps: 32, missed: 28 }), '播放掉帧较多'],
        [run({ ...sample, fps: 29, drops: 31 }), '接收端丢帧'],
      ])
        check(rows.findIndex((r) => r.reduce) === 3 && rows[3].state === label, label)
      const high = { ...host, fps: 144, frames: 144 }
      const decoded = { ...sample, fps: 143, buffer: 3 }
      const shown = { fps: 120, missed: 24 }
      const manual = { transport:'rtc', autoQuality:false, rtt:2, quality:{ Height:1080, FPS:144 } }
      const rates = run(decoded, manual, high, shown)
      check(rates[1].presentationRate === 0 && rates[2].presentationRate === 120 &&
        rates[5].state === '播放低于解码帧率' && !rates.some(r => r.reduce), 'presentation hint')
      const v = {...start(), ...manual}
      for (const input of [decoded,decoded,{...decoded,loss:4},decoded,decoded,null,decoded,decoded]) {
        check(!streamHealth(v,input,shown,high,8000).presentationRate,'stale presentation evidence')
      }
      for(const input of [{...decoded,loss:2},{...decoded,buffer:91},{...decoded,decode:10},
        {...decoded,freezes:1},{...decoded,loss:null}]) {
        check(!run(input,manual,high,shown).some(r=>r.presentationRate),'misleading refresh advice')
      }
      const preview = { ...host, frames: 8, encoder: 'GDI · 启动' }
      check(
        run(loss, {}, preview).every((r) => r.state === '等待硬件编码' && !r.reduce),
        'preview diagnosis',
      )
      const stalled = { ...loss, fps: 0, drops: 60 }
      const missingVideo = { ...stalled, bitrate: 0 }
      for (const [input, play, label] of [
        [missingVideo, null, '未收到视频'],
        [stalled, null, '解码停滞'],
        [sample, { fps: 0, missed: 0 }, '播放停滞'],
      ]) {
        const s = { ...start(), playbackSeen: true }
        for (let i = 0; i < 6; i++) {
          s.hostAt = 6000 + i * 1000
          const health = streamHealth(s, input, play, host, s.hostAt)
          check(!health.reduce && health.state === (i < 2 ? '等待画面更新' : label), label)
        }
        check(streamHealth(s, sample, null, host, 12000).state !== label && !s.stall, 'recovered ' + label)
      }
      const once = { ...start(), hostAt: 6000 }
      for (let i = 0; i < 5; i++) {
        const now = 6000 + i * 500
        check(streamHealth(once, stalled, null, host, now).state === '等待画面更新', 'reused host report')
      }
      check(
        streamHealth(once, missingVideo, null, host, 8500).state === '画面更新少' && !once.stall,
        'stale host',
      )
      for (const ignore of [null, sample, missingVideo]) {
        once.hostAt = 9000
        streamHealth(once, stalled, null, host, 9000)
        streamHealth(once, ignore, null, { ...host, frames: 0 }, 10000)
        check(!once.stall, 'idle desktop must reset stall samples')
      }
      const noPlaybackStats = start()
      for (let i = 0; i < 5; i++) {
        noPlaybackStats.hostAt = 6000 + i * 1000
        const status = streamHealth(
          noPlaybackStats,
          sample,
          { fps: 0, missed: 0 },
          host,
          noPlaybackStats.hostAt,
        )
        check(
          status.state !== '播放停滞' && !noPlaybackStats.stall,
          'WebKit with unsupported playback counters',
        )
      }
      const sn = start()
      for (const x of [loss, loss, loss, null, loss, loss, sample, loss, loss, queued, queued, loss, loss]) {
        check(!streamHealth(sn, x, null, host, 9000).reduce, 'separate bursts')
      }
      prefs.quality = 'custom'
      check(!run(loss).some((r) => r.reduce), 'manual profile selected during session')
      prefs.quality = 'auto'

      // A slow but stable path is not congestion. Never adapt a manual
      // profile, a paused page, a startup stream or an old host.
      const adaptive = (extra = {}) => ({
        ...start(), transport:'rtc', adaptiveRate:true, ...extra,
      })
      const starved = {...stalled,loss:38,bitrate:3.7,decode:null,buffer:null}
      const emergency = (s, t, x = starved, rate = 6, at = t) => {
        s.hostAt = 6000 + at * 1000
        const info = {...host,rate}
        const now = 6000 + t * 1000
        const h = streamHealth(s,x,null,info,now)
        const change = planRate(s,h,x,info,now)
        return {resize:h.reduce && !change?.hold,rate:change?.target}
      }
      const congested=adaptive({d:{ID:'mac'}})
      check(!emergency(congested,0).resize && emergency(congested,1).resize, 'stalled at Mac floor')
      const movingFloor=adaptive({d:{ID:'mac'}})
      emergency(movingFloor,0,starved,12)
      const firstRescue=emergency(movingFloor,1,starved,12)
      check(!firstRescue.resize && firstRescue.rate===6,'try rate before reconnecting')
      check(emergency(movingFloor,2).resize,'still stalled after rate cut')
      const repeated=adaptive({d:{ID:'mac'}})
      for(const n of [0,0.5,1,1.5,2]) check(!emergency(repeated,n,starved,6,0).resize,'single report')
      for (const [settings,x] of [
        [{adaptiveRate:false},starved],[{lowDelay:false},starved],[{transport:'ws'},starved],
        [{},stalled],[{},{...starved,packets:23}],[{},{...starved,bitrate:0}],
        [{},{...starved,loss:null}],[{},{...starved,loss:0}],
      ]) {
        const s=adaptive({d:{ID:'mac'},...settings})
        for(let n=0;n<6;n++) {
          const e=emergency(s,n,x)
          check(!e.resize && !e.rate,'no evidence of congestion')
        }
      }
      const intermittent=adaptive({d:{ID:'mac'}})
      for(let n=0;n<6;n++) check(!emergency(intermittent,n,n%2 ? stalled : starved).resize,'separate stalls')
      const alreadySmall=adaptive({quality:{Height:720,FPS:60,Rate:3}})
      emergency(alreadySmall,0,starved,3)
      const mobileRescue=emergency(alreadySmall,1,starved,3)
      check(mobileRescue.rate===2 && !mobileRescue.resize,'stay on 720p while cutting rate')
      const plan = (s, t, input = sample, rate = 12, info=host) => {
        const now = 6000 + t * 1000
        const reported = {...info,rate}
        const health = streamHealth(s, input, null, reported, now)
        return planRate(s, health, input, reported, now)
      }
      for (const [settings,input,rate,info] of [
        [{},sample], [{rtt:490}, sample], [{adaptiveRate:false},loss], [{lowDelay:false},loss],
        [{transport:'ws'},loss], [{},loss,0], [{},loss,99], [{},loss,12,{...host,frames:1}],
        [{},loss,12,{...host,encoder:'GDI · 启动'}], [{}, {...loss,decode:30}], [{},null],
        [{}, {...sample,loss:20,packets:4}], [{}, {...sample, fps:25,decode:35}],
      ]) {
        const s=adaptive(settings)
        for(let n=0;n<18;n++) check(!plan(s,n,input,rate,info)?.target, 'false rate change')
      }
      const a = adaptive()
      const steady = adaptive({stableDetail:true})
      const moderate = {...loss,loss:3.2,buffer:12}
      check(!plan(steady,0,moderate)?.target && !plan(steady,1,moderate)?.target,'ignore brief quality fluctuation')
      check(plan(steady,2,moderate)?.target===9,'persistent loss still reduces bitrate')
      const severe = adaptive({stableDetail:true})
      plan(severe,0,{...loss,loss:10})
      check(plan(severe,1,{...loss,loss:10})?.target===6,'do not delay a severe cut')
      const overtaken = adaptive({d:{ID:'mac'}})
      plan(overtaken,0,loss)
      check(plan(overtaken,1,loss)?.target===9,'request reduction')
      plan(overtaken,2,loss,6)
      check(!overtaken.ratePlan.pending && !overtaken.ratePlan.disabled,'faster host feedback')
      const winCut=adaptive({d:{ID:'win'}})
      plan(winCut,0,loss)
      check(!plan(winCut,1,queued,6)?.target,'native QSV response already lowered the target')
      check(!plan(winCut,2,sample,6)?.target,'recovered QSV path')
      const average = { ...sample,bitrate:2 }
      const vbr = { ...host,targetKbps:2000 }
      const qsv = adaptive({ d:{ID:'win'} })
      const unconfirmed = adaptive({ d:{ID:'win'} })
      const sparse = adaptive({ d:{ID:'win'} })
      for (let n=0;n<12;n++) {
        const step = plan(qsv,n,average,4,vbr)
        check((step?.target || null)===(n===11 ? 5 : null),'VBR did not probe after 12 active intervals')
        check(!plan(unconfirmed,n,average,4)?.target,'old encoder inferred from platform')
        check(!plan(sparse,n,{...average,bitrate:0.2},4,vbr)?.target,'VBR recovered on idle video')
      }
      const flex=adaptive({d:{ID:'mac'}})
      const roaming=adaptive({d:{ID:'mac'}})
      for(let n=0;n<17;n++){
        roaming.rtt=n>=11&&n<=13 ? 575 : 190
        check(!plan(roaming,n,sample,4)?.target,'upshift during a radio spike')
      }
      check(plan(roaming,17,sample,4)?.target===5,'isolated RTT spikes erased healthy playback')
      const damaged=adaptive({d:{ID:'mac'}})
      for(let n=0;n<19;n++) check(!plan(damaged,n,n===11?loss:sample,4)?.target,'ignored real video damage')
      const weak=adaptive({d:{ID:'win'},autoQuality:false,quality:{Height:720,FPS:60,Rate:3}})
      const busy={...sample,bitrate:1}
      const radio={ ...host,targetKbps:1000,estimateKbps:1000 }
      for(let n=0;n<26;n++) check(!plan(weak,n,busy,2,radio)?.target,'raised 50% into a full pipe')
      const roomy={...radio,estimateKbps:2050}
      check(!plan(weak,26,busy,2,roomy)?.target,'one optimistic estimate')
      check(!plan(weak,26.5,busy,2,roomy)?.target,'two optimistic estimates')
      check(plan(weak,27,busy,2,roomy)?.target===3,'clear QSV path failed to recover')
      plan(weak,28,loss,3,{...roomy,targetKbps:1500})
      check(plan(weak,29,loss,3,{...roomy,targetKbps:1500})?.target===2,'probe failed')
      plan(weak,30,busy,2,roomy)
      for(let n=31;n<74;n++) check(!plan(weak,n,busy,2,roomy)?.target,'client cut forgot backoff')
      check(plan(weak,74,busy,2,roomy)?.target===3,'client backoff never released')
      const limited=adaptive({d:{ID:'win'}})
      for(let n=0;n<59;n++) check(!plan(limited,n,busy,2,radio)?.target,'early blind rate probe')
      check(plan(limited,59,busy,2,radio)?.target===3,'application-limited estimate blocked recovery')
      const flexible={...host,resize:true}
      plan(flex,0,sample,12,flexible)
      plan(flex,1,loss,6,flexible)
      check(!plan(flex,2,loss,3,flexible)?.target,'single loss wave cut twice')
      for(let n=3;n<24;n++) check(!plan(flex,n,sample,3,flexible)?.target,'premature bandwidth probe')
      check(plan(flex,24,sample,3,flexible)?.target===4,'no recovery probe')
      plan(flex,25,sample,4,flexible)
      plan(flex,26,loss,2,flexible)
      for(let n=27;n<70;n++) check(!plan(flex,n,sample,2,flexible)?.target,'failed probe repeated')
      check(plan(flex,70,sample,2,flexible)?.target===3,'backoff never released')
      check(!plan(a,0,loss)?.target && !plan(a,1,sample)?.target,'transient loss')
      check(!plan(a,2,loss)?.target && plan(a,3,loss)?.target===9,'fast decrease')
      check(plan(a,4,loss)?.hold && !plan(a,5,loss)?.target,'do not stack rate requests')
      check(!plan(a,6,loss,9)?.target && plan(a,7,loss,9)?.target===6,'wait for confirmation')
      for(let n=8;n<19;n++)check(!plan(a,n,sample,6)?.target,'early upshift')
      check(plan(a,19,sample,6)?.target===7,'recover gradually')
      for(let n=20;n<36;n++)check(!plan(a,n,{...sample,bitrate:0.1},7)?.target,'static upshift')
      const refusal=adaptive()
      plan(refusal,0,queued)
      check(plan(refusal,1,queued)?.target===6,'heavy queue')
      check(!plan(refusal,5,queued)?.hold && refusal.ratePlan.disabled,'unsupported reset')
      const mobile=adaptive({autoQuality:false, quality:{Height:720,FPS:60,Rate:3}})
      plan(mobile,0,loss,3)
      check(plan(mobile,1,loss,3)?.target===2, 'cellular below three')
      for(let n=2;n<9;n++)check(!plan(mobile,n,loss,2)?.target,'respect floor')
      const keyboardEvent = (node, type = 'keydown') => {
        const ev = new KeyboardEvent(type,{code:'KeyA',bubbles:true,cancelable:true})
        node.dispatchEvent(ev)
        return ev.defaultPrevented
      }
      check(!keyboardEvent(document.body),'local keyboard outside viewer')
      const localEdit=document.createElement('input')
      document.body.appendChild(localEdit)
      live={ready:0,view:false}
      check(!keyboardEvent(document.body),'local keyboard during connect')
      live.ready=1
      check(!keyboardEvent(localEdit),'local input in viewer')
      live.view=true
      check(!keyboardEvent(document.body),'local keyboard in view only')
      const keyboardWire=[]
      live.view=false
      live.d=device('win')
      live.transport='rtc'
      live.control={readyState:'open',send:raw=>keyboardWire.push(JSON.parse(raw))}
      check(keyboardEvent(document.body) && live.remoteKeys?.has('KeyA'), 'active remote key')
      keyboardEvent(localEdit,'keyup')
      check(keyboardWire.length===2 && keyboardWire[0].down && !keyboardWire[1].down && !live.remoteKeys.size, 'release after focus change')
      keyboardEvent(document.body)
      dialog('Test','')
      check(!live.remoteKeys.size && keyboardWire.at(-1).t==='release','release on sheet open')
      check(!keyboardEvent(localEdit),'do not intercept sheet keyboard')
      document.body.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',code:'Escape',bubbles:true,cancelable:true}))
      check(keyboardWire.length===4 && $('#backdrop').hidden,'escape closed local sheet only')
      check(!keyboardEvent(document.body, 'keyup') && keyboardWire.length===4,'orphan key up')
      localEdit.remove()
      live=null

      // A full tick and actual restart must keep the selected extension, mode,
      // transport, user profile and connection retry allowance.
      const panel = { ID: 'extension', Primary: false }
      const opened = []
      const snapshots = []
      const initialPrefs = JSON.stringify(prefs)
      rtc = async (s) => {
        clearInterval(s.timer)
        opened.push([s.transport, s.panel?.ID, s.view, s.quality.Height, s.attempt])
        snapshots.push([s.peakRTT, s.lastRoute, s.rttWindow, s.iceRTT, s.sessionStart])
        s.ready = Date.now()
        s.first = 600
        s.healthFrom = performance.now() - 10000
        s.lastBeat = performance.now()
        s.rttWindow = Array(22).fill(190)
        s.rtt = 190
        s.pc = {
          connectionState: 'connected',
          getStats: async () => [{ ...next, packetsLost: 96, freezeCount: 2 }],
          close() {},
        }
        s.control = { readyState: 'open', send() {} }
      }
      await connect(device('win'), true, 'rtc', profile(), 0, panel)
      const firstStart = (live.ready = Date.now() - 60000)
      Object.defineProperty(video, 'getVideoPlaybackQuality', {
        configurable: true,
        value: () => ({ totalVideoFrames: 120, droppedVideoFrames: 8 }),
      })
      window.reportTick = async (older = false) => {
        const now = performance.now()
        live.mediaSample = { report: base, now: now - 1000 }
        live.playSnapshot = { total: 60, dropped: 4, now: now - 1000 }
        controlMsg(
          live,
          JSON.stringify({
            t: 'host',
            frames: 60,
            encoder: 'Intel QSV · GDI',
            ...(older ? {} : { captureMs: 202, pli: 3, nack: 25, sourceUs: 9780, encodeUs: 5670 }),
          }),
        )
        $('#stats').hidden = false
        await tick(live)
      }
      controlMsg(live, JSON.stringify({ t: 'host', ...preview, path: 'derp' }))
      live.bad = 3
      live.badCause = 'loss'
      live.mediaSample = { report: base, now: performance.now() - 1000 }
      controlMsg(live, JSON.stringify({ t: 'host', ...host, encoder: 'WGC · Intel QSV' }))
      check(
        !live.mediaSample && !live.bad && performance.now() - live.healthFrom < 1000,
        'fresh hardware window',
      )
      live.healthFrom = performance.now() - 10000
      for (let i = 0; i < 3; i++) await reportTick()
      check(live.bad === 3, 'first three valid reports')
      const savedWake=Object.getOwnPropertyDescriptor(navigator,'wakeLock')
      let wakeRequests=0,wakeReleases=0
      Object.defineProperty(navigator,'wakeLock',{configurable:true,value:{
        request:async type=>{
          check(type==='screen','unexpected wake request')
          wakeRequests++
          return {released:false,async release(){this.released=true;wakeReleases++}}
        }
      }})
      live.wake={released:true}
      Object.defineProperty(document, 'hidden', { configurable: true, value: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await reportTick()
      check(live.bad === 0 && wakeRequests===0, 'hidden page')
      delete document.hidden
      document.dispatchEvent(new Event('visibilitychange'))
      await keepScreenOn(live)
      await reportTick()
      check(live.bad === 0 && live.rttWindow.length === 0, 'resumed page')
      check(wakeRequests===1 && !live.wake.released && wakeReleases===0,'reacquire screen lock only once')
      await live.wake.release()
      live.wake=null
      if(savedWake)Object.defineProperty(navigator,'wakeLock',savedWake)
      else delete navigator.wakeLock
      live.healthFrom = performance.now() - 10000
      live.peakRTT = 273
      live.rttWindow = Array(22).fill(247)
      mouseHeld = true
      for (let i = 0; i < 5; i++) await reportTick()
      check(opened.length === 1 && live.bad >= 4, 'mouse drag interrupted')
      mouseHeld = false
      touches.set(1, [100, 50])
      await reportTick()
      check(opened.length === 1, 'touch drag interrupted')
      touches.clear()
      await reportTick()
      const [peak, path, windowRTT, ice, startTime] = snapshots[1]
      check(
        peak === 273 && path === 'derp' && !windowRTT && ice == null && startTime === firstStart,
        'logical session metadata',
      )
      for (let i = 0; i < 6; i++) await reportTick()
      check(
        JSON.stringify(opened) ===
          JSON.stringify([
            ['rtc', 'extension', true, 1080, 0],
            ['rtc', 'extension', true, 720, 0],
          ]),
        'exactly one restart, mode or display changed',
      )
      check(JSON.stringify(prefs) === initialPrefs, 'preferences modified')
      check(
        $('#stats').textContent.includes('网络丢包较多') &&
          $('#stats').textContent.includes('3 / 25 次') &&
          $('#stats').textContent.includes('190 / 190 ms') &&
          $('#stats').textContent.includes('2 次 / 8 帧'),
        'panel values',
      )
    })
    for (const [width, height] of [
      [820, 1180],
      [1180, 820],
      [440, 956],
      [956, 440],
      [320, 540],
    ]) {
      await p.setViewportSize({ width, height })
      const fit = await p.evaluate(async () => {
        applyViewport()
        await reportTick()
        const box = $('#stats'),
          r = box.getBoundingClientRect()
        box.scrollTop = box.scrollHeight
        return (
          r.left >= 0 &&
          r.right <= innerWidth + 1 &&
          r.top >= 0 &&
          r.bottom <= innerHeight + 1 &&
          box.scrollWidth <= box.clientWidth + 1 &&
          box.lastElementChild.getBoundingClientRect().bottom <= r.bottom + 1
        )
      })
      assert(fit, engine.name() + ' panel at ' + width + ' × ' + height)
    }
    const result = await p.evaluate(async () => {
      await reportTick(true)
      const older = !/NaN|undefined|主机最长帧间隔|重传请求/.test($('#stats').textContent)
      live.iceRTT = 123
      live.pc.getStats = async () => {
        throw Error('statistics unavailable')
      }
      await tick(live)
      if ($('#stats').textContent.includes('ICE 往返')) throw Error('stale ICE RTT after failed getStats')
      await disconnect()
      const saved = historyList[0]
      if (
        saved.peak !== 273 ||
        saved.p95 !== 190 ||
        saved.path !== 'derp' ||
        saved.seconds < 60 ||
        !saved.extended ||
        !saved.view
      )
        throw Error('lost history during downgrade')
      const openBefore = historyList.length
      const d=device('win')
      await connect(d,false,'rtc',profile())
      const cancelling=live
      const pending=restart(cancelling,'rtc',profile(),'')
      await liveAction('leave')
      await pending
      if(live || retrying || !$('#viewer').hidden || historyList.length!==openBefore+1)
        throw Error('cancel in-flight restart')
      await connect(d,false,'rtc',profile())
      live.control.send=()=>{throw new Error('channel just closed')}
      const setItem=Storage.prototype.setItem
      Storage.prototype.setItem=()=>{throw new DOMException('quota')}
      try {await disconnect()} finally {Storage.prototype.setItem=setItem}
      if(live || !$('#viewer').hidden || document.body.classList.contains('streaming'))
        throw Error('teardown after storage or channel failure')
      // An overloaded decoder must request only one resync in a burst.
      const sent = [],
        accepted = []
      negotiate = async () => ({ Ticket: 'test' })
      window.WebSocket = class {
        constructor() {
          this.readyState = 1
        }
        send(raw) {
          sent.push(JSON.parse(raw).t)
        }
      }
      const timestamps = []
      window.EncodedVideoChunk = class {
        constructor(info) {
          this.type = info.type
          this.timestamp = info.timestamp
        }
      }
      window.VideoDecoder = class {
        constructor(opts) {
          this.output = opts.output
          this.decodeQueueSize = 7
          this.state = 'configured'
        }
        decode(chunk) {
          accepted.push(chunk.type)
          timestamps.push(chunk.timestamp)
        }
      }
      const s = (live = { d: device('win'), transport: 'ws', view: true, ready: true, drops: 0, bytes: 0 })
      await fallback(s)
      clearTimeout(s.timeout)
      const packet = (type) =>
        s.ws.onmessage({ data: new Uint8Array([0, 0, 0, 1, type, 2, 3, 4, 5, 6, 7]).buffer })
      for (let i = 0; i < 22; i++) packet(1)
      s.decoder.decodeQueueSize = 0
      for (let i = 0; i < 8; i++) packet(1)
      s.keyRequestedAt -= 751
      packet(1)
      packet(5)
      packet(1)
      if (!(timestamps[1] > timestamps[0]) || s.presentAfter !== timestamps[0]) throw Error('non-monotonic resync')
      let closed = 0
      const old = { timestamp: timestamps[0] - 1, close() { closed++ } }
      s.decoder.output(old)
      if (s.drops !== 32 || closed !== 1) throw Error('discarded frame not released')
      live = null
      s.decoder.output(old)
      if (closed !== 2) throw Error('frame retained after disconnect')
      return { older, drops: s.drops, sent, accepted }
    })
    assert.deepEqual(result, { older: true, drops: 32, sent: ['idr', 'idr'], accepted: ['key', 'delta'] })
    assert.deepEqual(errors, [])
    console.log(
      engine.name(),
      'PASS · interval stats, idle and long RTT, preview, three stall paths, rate feedback and recovery, local keyboard, visibility, drag, one downgrade, history, five layouts, IDR recovery',
    )
  } finally {
    await browser.close()
  }
}
;(async () => {
  for (const engine of [chromium, webkit]) await check(engine)
})().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
