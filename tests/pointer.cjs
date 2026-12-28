// Run the actual viewer with isolated local browser channels. No desktop input.
const { chromium, webkit } = require('../.tools/node_modules/playwright')
const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')
const vm = require('node:vm')
const testHost = 'https://olanvia.test'

// Run the actual scheduler with a deterministic clock. No RTC, desktop, or
// real pointer is involved. Advancing the clock also checks for stale timers.
function checkMotionClock() {
  let now = 0,
    timer = 0,
    wire = []
  const jobs = new Map()
  function advance(ms) {
    const end = now + ms
    for (;;) {
      const [id, next] = [...jobs].sort((a, b) => a[1].at - b[1].at)[0] || []
      if (!next || next.at > end) break
      jobs.delete(id)
      now = next.at
      next.fn()
    }
    now = end
  }
  function channel(name) {
    return {
      readyState: 'open',
      bufferedAmount: 0,
      send(b) {
        const d = typeof b === 'string' ? null : new DataView(b)
        wire.push({
          channel: name,
          at: now,
          ...(d ? { t: 'move', seq: d.getUint32(1), after: d.getUint32(5) } : JSON.parse(b)),
        })
      },
    }
  }
  const context = vm.createContext({
    performance: { now: () => now },
    document: { querySelector: () => ({}) },
    clamp: (x) => x,
    setTimeout(fn, ms) {
      jobs.set(++timer, { fn, at: now + ms })
      return timer
    },
    clearTimeout(id) {
      jobs.delete(id)
    },
  })
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/pointer.js'), 'utf8'), context)
  function start(version = 1, view = false) {
    if (context.live) context.cancelMotion(context.live)
    assert.equal(jobs.size, 0)
    wire = []
    now = 0
    return (context.live = {
      ready: true,
      view,
      transport: 'rtc',
      inputVersion: version,
      seq: 0,
      barrier: 0,
      lastMotion: -Infinity,
      pointer: channel('pointer'),
      control: channel('control'),
    })
  }
  const sample = {seq:0xffffffff,after:0x12345678,x:0.25,y:0.75}
  const primary=start()
  const first=context.positionPacket(primary,sample)
  assert.equal(first.byteLength,13)
  const saved=new DataView(first.slice(0))
  const secondary=context.positionPacket(primary,{...sample,seq:1,side:true})
  assert.equal(saved.getUint8(0),0x4d)
  assert.equal(saved.getUint32(1),0xffffffff)
  assert.equal(saved.getUint32(5),0x12345678)
  assert.equal(saved.getUint16(9),16384)
  assert.equal(saved.getUint16(11),49151)
  assert.equal(secondary,first)
  assert.equal(new DataView(secondary).getUint8(0),0x58)
  assert.notEqual(context.positionPacket(start(),sample),first)
  primary.transport='ws'
  assert.notEqual(context.positionPacket(primary,sample),context.positionPacket(primary,sample))
  const send = context.send
  const move = () => send({ t: 'move', x: 0.2, y: 0.3 })
  let s = start()
  s.pointer.bufferedAmount = 4096
  move()
  advance(500)
  s.pointer.bufferedAmount = 0
  advance(100)
  const last = wire.find((e) => e.channel === 'control')
  console.log('500 ms pointer blockage, idle control. Final correction at', last?.at, 'ms')
  assert.equal(last?.at, 36)
  assert.equal(wire.length, 1)
  assert.equal(jobs.size, 0)

  for (const [rtt,delay] of [[7,8],[24,8],[45,36],[320,36]]) {
    s=start()
    s.lowDelay=true
    s.rtt=rtt
    s.pointer.bufferedAmount=4096
    move()
    advance(90)
    assert.equal(wire.length,1)
    assert.equal(wire[0].at,delay)
    assert.equal(jobs.size,0)
  }
  s=start()
  s.lowDelay=true
  s.rtt=42
  s.rttWindow=[41,38,53,45,42]
  assert.equal(context.motionDeadline(s),24)
  s.rttWindow[2]=135
  assert.equal(context.motionDeadline(s),36)
  s.rtt=9
  assert.equal(context.motionDeadline(s),16)
  s.rttWindow=[7,8,7,10,9]
  assert.equal(context.motionDeadline(s),12)
  s.pointer.readyState='connecting'
  for(let i=0;i<105;i++){move();advance(1)}
  advance(50)
  assert.equal(wire[0].at,0)
  assert.equal(wire.at(-1).seq,105)
  assert(wire.every((e,i)=>e.channel==='control'&&(!i||e.at-wire[i-1].at>=16)))
  assert.equal(jobs.size,0)
  s=start()
  s.lowDelay=true
  s.rtt=12
  s.pointer.bufferedAmount=200
  move()
  advance(5)
  s.pointer.bufferedAmount=0
  advance(8)
  assert.equal(wire.length,1)
  assert.equal(wire[0].channel,'pointer')
  advance(20)
  assert.equal(wire.length,2)
  assert.equal(wire[1].at,16)
  s=start()
  s.lowDelay=true
  s.rtt=16
  s.control.bufferedAmount=300
  s.pointer.bufferedAmount=200
  move()
  advance(37)
  assert.equal(wire.length,0)
  s.control.bufferedAmount=0
  context.resumeCorrection(s)
  advance(100)
  assert.equal(wire.length,1)
  assert.equal(wire[0].at,37)
  // A continuous drag receives the latest position, not the entire backlog.
  s = start()
  send({ t: 'button', down: true, b: 0, x: 0.2, y: 0.3 })
  s.pointer.bufferedAmount = 4096
  for (let i = 0; i < 500; i++) {
    move()
    advance(1)
  }
  advance(50)
  const emergency = wire.filter((e) => e.t === 'move')
  for (const [i, e] of emergency.entries()) {
    assert.equal(e.channel, 'control')
    assert.equal(e.after, 1)
    assert.equal(e.seq, Math.min(e.at, 500) + 1)
    assert(e.at - (emergency[i - 1]?.at || 0) >= 36)
  }
  assert(emergency.length >= 10 && emergency.length <= 14)
  assert.equal(emergency.at(-1).seq, 501)
  console.log(
    '500 moves during blocked drag, reliable packets',
    emergency.length,
    'last sequence',
    emergency.at(-1).seq,
  )
  // A button transition cancels both scheduled paths even when congested.
  move()
  send({ t: 'button', down: false, b: 0, x: 0.8, y: 0.3 })
  s.pointer.bufferedAmount = 0
  advance(80)
  assert.equal(wire.at(-1).down, false)
  assert.equal(jobs.size, 0)

  s = start()
  s.pointer.readyState = 'connecting'
  for (let i = 0; i < 100; i++) {
    move()
    advance(1)
  }
  advance(60)
  assert.deepEqual(
    wire.map((e) => [e.channel, e.seq]),
    [
      ['control', 36],
      ['control', 72],
      ['control', 100],
    ],
  )

  s = start()
  s.pointer.bufferedAmount = 400
  s.control.send = (msg) => {
    s.control.bufferedAmount = msg.byteLength
    wire.push({ at: now, seq: new DataView(msg).getUint32(1) })
  }
  for (let i = 0; i < 500; i++) {
    move()
    advance(1)
  }
  advance(30)
  assert.deepEqual(wire, [{ at: 36, seq: 36 }])
  s.control.bufferedAmount = 0
  advance(40)
  assert.deepEqual(
    wire.map((e) => e.seq),
    [36, 500],
  )
  assert.equal(jobs.size, 0)

  s = start()
  s.pointer.bufferedAmount = 200
  s.control.bufferedAmount = 1
  for (let i = 0; i < 500; i++) {
    move()
    advance(1)
  }
  advance(300)
  assert.equal(wire.length, 0)
  s.control.bufferedAmount = 0
  advance(50)
  assert.equal(wire.length, 1)
  assert.equal(wire[0].seq, 500)
  s.control.bufferedAmount = 1024
  move()
  advance(50)
  send({ t: 'release' })
  s.control.bufferedAmount = 0
  s.pointer.bufferedAmount = 0
  advance(60)
  assert.deepEqual(
    wire.map((e) => e.t),
    ['move', 'release'],
  )
  assert.equal(jobs.size, 0)

  s = start()
  for (let i = 0; i < 10; i++) {
    move()
    advance(1)
  }
  advance(75)
  assert.deepEqual(
    wire.map((e) => [e.channel, e.at, e.seq]),
    [
      ['pointer', 0, 1],
      ['pointer', 4, 4],
      ['pointer', 8, 8],
      ['pointer', 12, 10],
      ['control', 45, 10],
    ],
  )
  // Supersede a correction while the reliable channel has its own backlog.
  s = start()
  s.control.bufferedAmount = 120
  move()
  advance(80)
  move()
  s.control.bufferedAmount = 0
  advance(70)
  assert.deepEqual(
    wire.filter((e) => e.channel === 'control').map((e) => e.seq),
    [2],
  )
  s = start(0)
  s.pointer.bufferedAmount = 4096
  move()
  advance(120)
  assert.equal(wire.length, 0)
  s.pointer.bufferedAmount = 0
  advance(60)
  assert.deepEqual(
    wire.map((e) => [e.channel, e.seq]),
    [['pointer', undefined]],
  )

  s = start()
  for (let i = 0; i < 100; i++) send({ t: 'wheel', dx: -0.1, dy: 0.63 })
  const sum = (k) => wire.reduce((total, r) => total + r[k], 0)
  assert(wire.every((e) => Number.isInteger(e.dx) && Number.isInteger(e.dy) && (e.dx || e.dy)))
  assert.equal(sum('dy'), 63)
  assert.equal(sum('dx'), -10)
  console.log('100 fractional wheel events delivered', sum('dx'), sum('dy'), 'integer units')
  send({ t: 'wheel', dx: 0.7, dy: -0.8 })
  send({ t: 'release' })
  send({ t: 'wheel', dx: 0.7, dy: -0.8 })
  assert.equal(wire.at(-1).t, 'release')
  start(1, true)
  send({ t: 'wheel', dx: 8, dy: 8 })
  move()
  advance(90)
  assert.equal(wire.length, 0)
}
async function check(engine) {
  const chrome = 'C:/Program Files/Google/Chrome/Application/chrome.exe'
  const browser = await engine.launch(
    engine === chromium
      ? {
          ...(process.platform === 'win32' && fs.existsSync(chrome) ? { executablePath: chrome } : {}),
          headless: true,
          args: ['--no-proxy-server'],
        }
      : { headless: true, timeout: 20000 },
  )
  try {
    const p = await browser.newPage({ viewport: { width: 1220, height: 850 }, serviceWorkers: 'block' })
    const errors = []
    p.on('pageerror', (e) => errors.push(e.message))
    await p.route('**/*', async (route) => {
      const u = new URL(route.request().url())
      if (u.origin !== testHost) return route.abort()
      if (u.pathname === '/api')
        return route.fulfill({
          json: {
            Self: 'win',
            Local: true,
            Devices: [
              {
                ID: 'win',
                OS: 'Windows',
                Name: 'Test',
                Online: true,
                screen: true,
                input: true,
                width: 1280,
                height: 720,
              },
              {
                ID: 'mac',
                OS: 'macOS',
                Name: 'Office Mac',
                Online: true,
                screen: true,
                input: true,
                width: 1920,
                height: 1080,
              },
            ],
          },
        })
      return route.fulfill({
        path: path.join(__dirname, '../web', u.pathname === '/' ? 'index.html' : u.pathname.slice(1)),
      })
    })
    await p.goto(testHost)
    await p.waitForSelector('.card.mac', { timeout: 8000 })
    await p.locator('button[data-do=touch]').click()
    for (const key of ['localCursor', 'remap'])
      assert(await p.locator('[data-setting="' + key + '"]').isChecked())
    await p.locator('[data-do=close]').first().click()
    await p.locator('button[data-do=quality]').click()
    assert(await p.locator('[data-setting="lowDelay"]').isChecked())
    await p.locator('[data-do=close]').first().click()
    await p.evaluate(() => {
      window.wire = []
      const record = (channel, msg) => {
        if (typeof msg === 'string') return window.wire.push({ ...JSON.parse(msg), channel })
        const d = new DataView(msg)
        window.wire.push({
          channel,
          t: 'move',
          seq: d.getUint32(1),
          after: d.getUint32(5),
          x: d.getUint16(9) / 65535,
          y: d.getUint16(11) / 65535,
          length: d.byteLength,
          tag: d.getUint8(0),
        })
      }
      window.startTest = async (version = 1, view = false, transport = 'rtc') => {
        if (live) cancelMotion(live)
        window.wire = []
        document.body.classList.add('streaming')
        $('#viewer').hidden = false
        $('#waiting').hidden = true
        prefs.mode = 'touch'
        live = {
          ready: Date.now(),
          view,
          transport,
          seq: 0,
          barrier: 0,
          lastMotion: -Infinity,
          d: device('mac'),
          quality: profile(),
          control: { readyState: 'open', bufferedAmount: 0, send: (m) => record('control', m) },
          pointer: { readyState: 'open', bufferedAmount: 0, send: (m) => record('pointer', m) },
          ws: { readyState: 1, bufferedAmount: 0, send: (m) => record('ws', m) },
        }
        const original = api
        api = async (_, q) => ({
          Session: 'test',
          InputVersion: version,
          LocalCursor: !!version && q.LocalCursor,
        })
        await negotiate(live, {})
        api = original
        zoom = 1
        px = py = 0
        pos = { x: 0.5, y: 0.5 }
        drawDock()
        resizeScreen()
      }
      return window.startTest()
    })
    await p.waitForTimeout(160)
    const playback = await p.evaluate(() => {
      const s = {}
      const read = (totalVideoFrames, droppedVideoFrames, now, hidden = false) =>
        playbackStats(s, { totalVideoFrames, droppedVideoFrames }, now, hidden)
      const rtts = Array.from({ length: 40 }, (_, i) => i + 1).reverse()
      return [
        read(0, 0, 0),
        read(60, 4, 1000),
        read(120, 7, 2000),
        read(180, 67, 3000),
        read(220, 90, 4000, true),
        read(250, 90, 5000),
        read(4, 0, 6000),
        read(34, 1, 6500),
        tailLatency(rtts),
        tailLatency(rtts.slice(0, 19)),
        rtts[0],
      ]
    })
    assert.deepEqual(playback, [
      null,
      null,
      { fps: 57, missed: 3, kept: 57, dropped: 7 },
      { fps: 0, missed: 60, kept: 0, dropped: 67 },
      null,
      null,
      null,
      { fps: 58, missed: 1, kept: 29, dropped: 1 },
      38,
      null,
      40,
    ])
    const cursor = () =>
      p.evaluate(() => ({ native: getComputedStyle(stage).cursor, overlay: !touchCursor.hidden }))
    assert.match((await cursor()).native, /cursor\.svg\?v=mac1.*3 3,\s*default/)
    assert.equal((await cursor()).overlay, false)
    await p.mouse.move(390, 300)
    await p.mouse.down()
    await p.mouse.move(795, 502, { steps: 16 })
    await p.mouse.up()
    await p.waitForTimeout(75)
    let events = await p.evaluate(() => wire)
    let buttons = events.filter((e) => e.t === 'button')
    assert.deepEqual(
      buttons.map((e) => e.down),
      [true, false],
    )
    assert(buttons.every((e) => e.channel === 'control'))
    assert(events.some((e) => e.channel === 'pointer' && e.length === 13 && e.tag === 77))
    assert(events.some((e) => e.t === 'move' && e.after === buttons[0].seq))
    assert.equal(events.at(-1).down, false)
    await p.mouse.move(900, 550)
    await p.waitForTimeout(90)
    events = await p.evaluate(() => wire)
    assert.equal(events.at(-1).channel, 'control')
    assert.equal(events.at(-1).seq, events.at(-2).seq)
    assert.equal(events.at(-1).after, buttons[1].seq)
    const check = await p.evaluate(async () => {
      await startTest()
      live.pointer.bufferedAmount = 4096
      for (let i = 0; i < 1000; i++) send({ t: 'move', x: i / 1000, y: 0.7 })
      const pending = live.pending.x,
        before = wire.length
      live.pointer.bufferedAmount = 0
      const end = performance.now() + 650
      while (wire.length < 2 && performance.now() < end) await delay(12)
      const after = wire.splice(0)
      live.pointer.bufferedAmount = 2000
      send({ t: 'move', x: 0.5, y: 0.5 })
      release()
      live.pointer.bufferedAmount = 0
      await delay(55)
      return { pending, before, after, released: wire }
    })
    assert.equal(check.before, 0)
    assert.equal(check.pending, 0.999)
    assert.equal(check.after.length, 2)
    assert(check.after.every((e) => Math.abs(e.x - 0.999) < 0.00002 && e.seq === 1000))
    assert.deepEqual(
      check.released.map((e) => e.t),
      ['release'],
    )
    const blocked = await p.evaluate(async () => {
      await startTest()
      const s = live
      const first = performance.now()
      let delivered
      const record = s.control.send
      s.control.send = (msg) => {
        delivered = performance.now() - first
        record(msg)
      }
      s.pointer.bufferedAmount = 4096
      send({ t: 'move', x: 0.75, y: 0.125 })
      await delay(500)
      s.pointer.bufferedAmount = 0
      await delay(50)
      return { delivered, wire }
    })
    assert.deepEqual(
      blocked.wire.map((e) => [e.channel, e.seq]),
      [['control', 1]],
    )
    assert(blocked.delivered >= 35 && blocked.delivered < 500)
    console.log(
      engine.name(),
      'simulated 500 ms pointer blockage, control send',
      blocked.delivered.toFixed(1),
      'ms',
    )
    const result = await p.evaluate(async () => {
      await startTest()
      zoom = 2
      px = 75
      py = 31
      resizeScreen()
      const r = video.getBoundingClientRect()
      absolute(r.x + r.width * 0.32, r.y + r.height * 0.47)
      const point = { ...pos }
      prefs.mode = 'pad'
      paintPointer(live)
      const overlay = !touchCursor.hidden
      const dispatch = stage.setPointerCapture
      stage.setPointerCapture = () => {}
      const touch = (type, x, y) =>
        stage.dispatchEvent(
          new PointerEvent(type, { clientX: x, clientY: y, pointerType: 'touch', pointerId: 2 }),
        )
      touch('pointerdown', 350, 250)
      touch('pointermove', 353, 250)
      touch('pointerup', 353, 250)
      stage.setPointerCapture = dispatch
      return { point, overlay, dx: pos.x - point.x, pressed: wire.some((e) => e.t === 'button') }
    })
    assert(Math.abs(result.point.x - 0.32) < 0.0001 && Math.abs(result.point.y - 0.47) < 0.0001)
    assert(result.overlay && result.dx > 0 && !result.pressed)
    await p.evaluate(() => startTest(1, true))
    await p.mouse.move(530, 380)
    await p.mouse.click(531, 381)
    assert.equal((await p.evaluate(() => wire)).length, 0)
    assert.deepEqual(await cursor(), { native: 'none', overlay: false })
    await p.evaluate(() => startTest(0))
    await p.mouse.move(525, 390)
    await p.waitForTimeout(30)
    assert.equal((await p.evaluate(() => wire)).at(-1).seq, undefined)
    assert.deepEqual(await cursor(), { native: 'none', overlay: false })
    await p.evaluate(() => startTest(1, false, 'ws'))
    await p.mouse.move(561, 372)
    await p.waitForTimeout(50)
    assert((await p.evaluate(() => wire)).some((e) => e.channel === 'ws' && e.length === 13))
    // Exercise selection and downgrade without a real remote connection.
    const paths = await p.evaluate(async () => {
      cancelMotion(live)
      live = null
      const out = []
      const oldPeer = window.RTCPeerConnection,
        oldAPI = api,
        oldFallback = fallback
      const oldDecoder = window.VideoDecoder
      let legacy = true
      try {
        window.VideoDecoder ||= function () {}
        window.RTCPeerConnection = class {
          addTransceiver() {
            return { receiver: {}, setCodecPreferences() {} }
          }
          createDataChannel() {
            return { readyState: 'open', send() {} }
          }
          async createOffer() {
            return { sdp: 'fake' }
          }
          async setLocalDescription() {}
          async setRemoteDescription() {}
          close() {}
        }
        fallback = async (s) => {
          await negotiate(s, {})
          s.ready = Date.now()
        }
        api = async (action, req) => {
          if (action === 'start')
            return { Session: 'localtest', SDP: 'fake', InputVersion: legacy ? 0 : 1, LocalCursor: !legacy }
          return action === 'list' ? data : {}
        }
        const test = async (name, via, view = false) => {
          prefs.transport = via
          await connect(device('mac'), view)
          out.push([name, live?.transport, !!live?.localCursor])
        }
        await test('old', 'auto')
        live.ready = 0
        await failed(live, 'simulated')
        out.push(['ws failed', live.transport, !!live.localCursor])
        await disconnect()
        await test('explicit', 'rtc')
        await disconnect()
        await test('watch', 'auto', true)
        await disconnect()
        legacy = false
        await test('new', 'auto')
        await disconnect()
        return out
      } finally {
        window.RTCPeerConnection = oldPeer
        window.VideoDecoder = oldDecoder
        api = oldAPI
        fallback = oldFallback
      }
    })
    assert.deepEqual(paths, [
      ['old', 'ws', false],
      ['ws failed', 'rtc', false],
      ['explicit', 'rtc', false],
      ['watch', 'rtc', false],
      ['new', 'rtc', true],
    ])
    assert.deepEqual(errors, [])
    console.log(
      engine.name(),
      'PASS native pointer, drag, reliable final, congestion, cancel, zoom, touchpad, read only, legacy, WebSocket and automatic fallback',
    )
  } finally {
    await browser.close()
  }
}
;(async () => {
  checkMotionClock()
  if (process.argv.includes('--clock-only')) return
  for (const engine of [chromium, webkit]) await check(engine)
})().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
