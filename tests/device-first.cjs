'use strict'
// No live hosts. Compare single-response and progressive status under the
// same slow peer. Split a multibyte character across transport chunks.
const {chromium,webkit}=require('../.tools/node_modules/playwright')
const assert=require('node:assert/strict')
const path=require('node:path')
const origin='https://list.invalid'
async function suite(engine) {
 const browser=await engine.launch({headless:true,...(engine===chromium&&process.platform==='win32'?{channel:'msedge'}:{})})
 try {
  const p=await browser.newPage({isMobile:true,hasTouch:true,viewport:{width:440,height:956},serviceWorkers:'block'})
  const errors=[]
  p.on('pageerror',e=>errors.push(e.message))
  await p.route('**/*',r=>{
   const u=new URL(r.request().url())
   if(u.origin!==origin||!/^\/[\w.-]*$/.test(u.pathname))return r.abort()
   return r.fulfill({path:path.join(__dirname,'../web',u.pathname.slice(1)||'index.html')})
  })
  await p.addInitScript(()=>{
   const original=fetch
   window.req=0
   const mode=location.search.slice(1)
   const row=(ID)=>({ID,Name:ID==='mac'?'慢速主机':'电脑',Host:ID+'.invalid',Online:true,screen:true,input:true,
     OS:ID==='mac'?'macOS':'Windows',Panels:[],width:1920,height:1080,hz:60})
   const result=pending=>({Self:'win',Local:false,KeyWake:true,Devices:[row('win'),pending?{...row('mac'),Pending:true,Online:false,screen:false,input:false}:row('mac')]})
   const wait=ms=>new Promise(r=>setTimeout(r,ms))
   window.fetch=async(url,opts)=>{
    if(url!=='/api')return original(url,opts)
    if(JSON.parse(opts.body).Action!=='list')throw Error('unexpected action')
    ++window.req
    if(window.req>1) return new Response(JSON.stringify({...result(false),Devices:[{...row('win'),Name:'已更新'},row('mac')]}))
    window.began=performance.now()
    if(mode==='legacy'){
     await wait(1600)
     return new Response(JSON.stringify(result(false)),{headers:{'Content-Type':'application/json'}})
    }
    if(!opts.headers.Accept?.includes('ndjson'))throw Error('missing progressive request')
    const enc=new TextEncoder()
    const bytes=row=>enc.encode(JSON.stringify(row)+'\n')
    const stream=new ReadableStream({async start(c){
     await wait(80)
     const first=bytes(result(true))
     const i=first.findIndex(b=>b>=128)+1
     c.enqueue(first.slice(0,i))
     c.enqueue(first.slice(i))
     if(mode==='slow')await wait(1520)
     else await new Promise(ok=>window.finishList=ok)
     if(mode!=='truncated')c.enqueue(bytes(result(false)))
     c.close()
    }})
    return new Response(stream,{headers:{'Content-Type':'application/x-ndjson'}})
   }
  })
  const ms={}
  for (const mode of ['legacy','slow','superseded','truncated']){
   await p.goto(origin+'/?'+mode)
   await p.waitForSelector('.card.win [data-do="connect:win"]',{timeout:4500})
   ms[mode]=await p.evaluate(()=>Math.round(performance.now()-began))
   if(mode!=='legacy'){
    assert((await p.locator('.card.mac').innerText()).includes('检测中'))
    assert.equal(await p.locator('.card.mac [data-do="boot"]').count(),0)
    assert.equal(await p.locator('.card.win h2').textContent(),'电脑')
   }
   if(mode==='superseded'){
    await p.evaluate(()=>network())
    assert((await p.locator('#sheet').innerText()).includes('检测中'))
    await p.evaluate(()=>refresh(true))
    assert(!(await p.locator('#sheet').innerText()).includes('检测中'))
    await p.evaluate(()=>finishList())
    await p.waitForTimeout(60)
    assert.equal(await p.locator('.card.win h2').textContent(),'已更新')
   }else if(mode==='truncated'){
    await p.evaluate(()=>displayList())
    assert((await p.locator('#sheet').innerText()).includes('检测中'))
    await p.evaluate(()=>finishList())
    await p.waitForFunction(()=>!refreshing)
    assert(await p.locator('#backdrop').isHidden())
    assert.equal(await p.locator('.card.mac [data-do="boot"]').count(),0)
    assert.equal(await p.locator('.card.win [data-do="connect:win"]').count(),0)
   }else{
    await p.waitForSelector('.card.mac [data-do="connect:mac"]',{timeout:3000})
    assert.equal(await p.evaluate(()=>req),1)
   }
  }
  assert.equal(errors.length,0)
  assert(ms.slow<ms.legacy-600)
  console.log(engine.name(),JSON.stringify(ms))
 }finally{await browser.close()}
}
;(async()=>{for(const engine of [chromium,webkit])await suite(engine)})().catch(e=>{console.error(e);process.exitCode=1})
