'use strict'
// Local static fixture. Never read an installed cookie jar, contact a real
// device or grant the service worker access to any production origin.
const { chromium, webkit } = require('../.tools/node_modules/playwright')
const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')
const http = require('node:http')
const mime = {
  '.js':'text/javascript', '.css':'text/css', '.png':'image/png', '.svg':'image/svg+xml',
  '.html':'text/html; charset=utf-8', '.webmanifest':'application/manifest+json',
}
async function run(engine) {
  const edge = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
  const root = path.join(__dirname, '../web')
  const observed = []
  let offline = false, forbidden = false, revoked = false
  const service = http.createServer((req,res) => {
    const u = new URL(req.url,'http://127.0.0.1')
    res.setHeader('Cache-Control', 'no-store')
    if (offline) return req.socket.destroy()
    if (forbidden) { res.writeHead(403); return res.end('denied') }
    if (u.pathname === '/sw.js' && u.search === '?fixture=previous') {
      res.setHeader('Content-Type',mime['.js'])
      // The previous release served unversioned scripts from its own cache.
      // Make that stale resource observable while the old worker still owns '/'.
      return res.end(`
        self.addEventListener('install', e => e.waitUntil(self.skipWaiting()))
        self.addEventListener('activate', e => e.waitUntil(self.clients.claim()))
        self.addEventListener('fetch', e => {
          const u=new URL(e.request.url)
          if (!u.search && u.pathname==='/app.js') e.respondWith(new Response(
            'globalThis.__previousShell=true', {headers:{'Content-Type':'text/javascript'}}))
        })
      `)
    }
    if (u.pathname === '/api') {
      let body = ''
      req.on('data', b => body += b)
      req.on('end', () => {
        const q = JSON.parse(body)
        observed.push(q.Action)
        res.writeHead(revoked ? 401 : 200, {'Content-Type':'application/json'})
        res.end(JSON.stringify(revoked ? { Error: 'expired' } : {
          Local: false, Self: 'mac',
          Devices: ['win','mac'].map(ID => ({
            ID, OS: ID === 'mac' ? 'macOS' : 'Windows', Name: 'Fixture '+ID,
            Host: ID+'.example.ts.net:9460', Online: true, screen: true, input: true,
            width:1920,height:1080,hz:60,Panels:[],
          })),
        }))
      })
      return
    }
    if (req.method !== 'GET' || !/^\/[\w.-]*$/.test(u.pathname)) { res.writeHead(404); return res.end() }
    const f = (u.pathname === '/' ? 'index.html' : u.pathname.slice(1))
    const file = path.join(root,f)
    if (!mime[path.extname(f)] || !fs.existsSync(file)) { res.writeHead(404); return res.end() }
    res.setHeader('Content-Type',mime[path.extname(f)])
    res.end(fs.readFileSync(file))
  })
  await new Promise(resolve => service.listen(0,'127.0.0.1',resolve))
  const origin = 'http://127.0.0.1:'+service.address().port
  let browser
  try {
    browser = await engine.launch({headless:true,...(engine===chromium&&fs.existsSync(edge)?{executablePath:edge}:{})})
    const p = await browser.newPage({hasTouch:true,viewport:{width:440,height:956}})
    const errors=[]
    p.on('pageerror',e => errors.push(e.message))
    p.setDefaultTimeout(10000)
    await p.addInitScript(() => Object.defineProperty(navigator,'standalone',{value:true}))
    await p.goto(origin)
    await p.waitForSelector('.card.win')
    if (!(await p.evaluate(() => 'serviceWorker' in navigator && 'caches' in window))) {
      if (engine===chromium) throw Error('No Chromium service worker')
      return console.log(engine.name(),'SKIP: service worker unavailable in this build')
    }
    // Loopback is a secure context. The actual app only auto-registers on HTTPS.
    await p.evaluate(()=>navigator.serviceWorker.register('/sw.js?fixture=previous',{scope:'/'}).then(()=>true))
    await p.waitForFunction(()=>navigator.serviceWorker.controller?.scriptURL.endsWith('?fixture=previous'))
    assert(await p.evaluate(async ()=>(await (await fetch('/app.js')).text()).includes('__previousShell')))
    await p.reload()
    await p.waitForSelector('.card.win')
    assert.equal(await p.evaluate(()=>!!window.__previousShell),false)
    const shell=await p.evaluate(()=>[...document.querySelectorAll('script[src],link[rel=stylesheet]')]
      .map(n=>new URL(n.src||n.href)).map(u=>u.pathname+u.search))
    assert(shell.length >= 12 && shell.every(s=>/\?v=[\d.-]+$/.test(s)))
    await p.evaluate(async () => {
      await caches.open('olanvia-ui-obsolete-fixture')
      await caches.open('unrelated')
      await navigator.serviceWorker.register('/sw.js',{scope:'/',updateViaCache:'none'})
    })
    // During an upgrade the controller can switch before activate.waitUntil()
    // has finished deleting the previous revision.
    await p.waitForFunction(() => navigator.serviceWorker.controller?.scriptURL.endsWith('/sw.js') &&
      navigator.serviceWorker.controller.state === 'activated')
    const files=await p.evaluate(async () => {
      const keys=await caches.keys()
      const c=await caches.open(keys.find(k=>k.startsWith('olanvia-ui-')))
      const paths=(await c.keys()).map(r=>new URL(r.url))
      return {keys,files:paths.map(u=>u.pathname),urls:paths.map(u=>u.pathname+u.search)}
    })
    assert(!files.keys.includes('olanvia-ui-obsolete-fixture'))
    assert(files.keys.includes('unrelated'))
    for (const entry of shell) assert(files.urls.includes(entry),'mismatched HTML and cache version for '+entry)
    for (const file of ['/','/unlock.js','/app.js','/report.js','/glass.css','/viewer.js','/keyboard.js','/keyboard.css',
      '/cursor.svg','/cursor-win.svg','/app.webmanifest'])
      assert(files.files.includes(file),'missing '+file)
    for (const asset of ['/cursor.svg?v=mac1','/cursor-win.svg?v=win1'])
      assert(files.urls.includes(asset),'stale cursor asset '+asset)
    assert(!files.files.some(f=>/^\/(api|rpc|stream)/.test(f)))
    offline=true
    await p.reload()
    assert(await p.locator('html.installed').count(), 'standalone layout missing on initial load')
    await p.waitForSelector('.empty [data-do="boot"]')
    assert(await p.locator('html.installed').count())
    assert.equal(await p.getAttribute('.empty a','href'),'https://win.example.ts.net:9460/')
    await p.locator('.empty [data-do="boot"]').click()
    await p.waitForSelector('.wake[data-state=offline]')
    assert.equal(await p.locator('#wakePIN').count(),0)
    assert.equal(await p.locator('[data-do="wakeSend"]').count(),0)
    await p.locator('#sheet [data-do=close]').click()
    offline=false
    await p.locator('.empty [data-do=refresh]').click()
    await p.waitForSelector('.card.win')
    assert.equal(await p.locator('#offlineJump').count(),0)
    revoked=true
    await p.evaluate(() => refresh(true))
    await p.waitForSelector('#pairForm')
    assert.equal(await p.locator('.card').count(),0)
    forbidden=true
    const denied = await p.reload()
    assert.equal(denied.status(),403)
    assert.equal((await p.textContent('body')).trim(),'denied')
    assert.deepEqual([...new Set(observed)],['list'])
    assert.deepEqual(errors,[])
    console.log(engine.name(),'PASS · upgrade from a stale worker, installed shell, offline and reconnect, no cached API, expired pairing, HTTP 403')
  } finally {
    if (browser) await browser.close()
    service.closeAllConnections?.()
    await new Promise(resolve=>service.close(resolve))
  }
}
;(async()=>{for (const e of [chromium,webkit]) await run(e)})().catch(e=>{console.error(e);process.exitCode=1})
