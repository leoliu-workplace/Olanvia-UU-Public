// Browser-only overload test of the WebSocket decoder, with generated
// Annex B frames. No network access, camera or desktop capture.
'use strict'
const fs = require('node:fs')
const assert = require('node:assert/strict')
const path = require('node:path')
const { chromium } = require('../.tools/node_modules/playwright')
const source = fs.readFileSync(path.join(__dirname, process.argv[2] || '../web/viewer.js'), 'utf8')
const start = source.indexOf('function nals(')
const end = source.indexOf('// Count frames the video element', start)
assert.ok(start >= 0 && end > start)
;(async () => {
  const browser = await chromium.launch(process.platform === 'win32' ? {channel:'msedge'} : {})
  try {
    const page = await browser.newPage({ serviceWorkers: 'block' })
    await page.route('**/*', r => r.request().url() === 'https://playout.invalid/' ?
        r.fulfill({contentType:'text/html',body:'<!doctype html><title>Local decoder test</title>'}) : r.abort())
    await page.goto('https://playout.invalid/')
    await page.addScriptTag({content:source.slice(start, end)})
    const result = await page.evaluate(async () => {
      const encoded = [], errors = []
      const input = document.createElement('canvas')
      input.width=1920; input.height=1080
      const paint = input.getContext('2d',{alpha:false})
      const config = {codec:'avc1.64002a', width:1920, height:1080, bitrate:6e6,
        framerate:60, latencyMode:'realtime', avc:{format:'annexb'}}
      const encoder = new VideoEncoder({
        output(chunk) {
          const data = new Uint8Array(chunk.byteLength)
          chunk.copyTo(data)
          encoded.push({key:chunk.type==='key', data})
        },
        error(err) { errors.push(err.name) },
      })
      if (!(await VideoEncoder.isConfigSupported(config)).supported) throw Error('No synthetic H.264 encoder')
      encoder.configure(config)
      for(let i=0; i<31; i++) {
        paint.fillStyle=i===30?'#ffffff':'#121218'
        paint.fillRect(0,0,input.width,input.height)
        paint.fillStyle='#c0c0de'
        paint.fillRect(40+i*24,80,220,720)
        const f = new VideoFrame(input,{timestamp:i*16667})
        encoder.encode(f,{keyFrame:i===0 || i===30})
        f.close()
        if (i%4===3) await new Promise(r=>setTimeout(r,10))
      }
      await encoder.flush()
      encoder.close()
      if (encoded.length !== 31 || !encoded[0].key || !encoded[30].key) throw Error('Generated sequence incomplete: '+encoded.length)
      window.data={Self:'test'}
      window.negotiate=async()=>({Ticket:'synthetic'})
      window.WebSocket=class {}
      window.resizeScreen=()=>{}
      window.failed=(_s,e)=>errors.push(e)
      window.send=()=>{}
      const output=document.createElement('canvas')
      const ctx=output.getContext('2d',{alpha:false,desynchronized:true})
      window.canvas=output
      const draw = ctx.drawImage.bind(ctx)
      const summary=[]
      for(const burst of [false,true,true,false,true,true]) {
        const s=window.live={d:{ID:'test'},transport:'ws',bytes:0,decoded:0,drops:0}
        window.seen=()=>{s.ready=true}
        let renders=0, submitted=0, idrs=0
        window.send=e=>{if(e.t==='idr')idrs++}
        ctx.drawImage=(...args)=>{renders++;draw(...args)}
        await fallback(s)
        clearTimeout(s.timeout)
        const packet = (i) => {submitted++;s.ws.onmessage({data:encoded[i].data.slice().buffer})}
        packet(0)
        await s.decoder.flush()
        if(!s.ready)throw Error('Decoder failed to warm up')
        renders=0; submitted=0
        const t=performance.now()
        for(let i=0;i<encoded.length;i++) {
          packet(i)
          if(!burst) await new Promise(resolve=>setTimeout(resolve,16))
        }
        await s.decoder.flush()
        const ms=performance.now()-t
        s.decoder.close()
        const white=ctx.getImageData(0,0,1,1).data[0]>200
        summary.push({burst,renders,submitted,ms:+ms.toFixed(1),drops:s.drops,idrs,white})
      }
      return {summary,errors}
    })
    console.log(JSON.stringify(result))
    assert.deepEqual(result.errors,[])
    for(const row of result.summary){
      assert.equal(row.white,true)
      if(!row.burst) assert.equal(row.renders,row.submitted)
      if(row.burst && !process.argv[2]){
        assert.equal(row.idrs,1)
        assert.ok(row.drops>0)
        assert.equal(row.renders,1)
      }
    }
  } finally {await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1})
