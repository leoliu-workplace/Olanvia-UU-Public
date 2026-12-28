// No host access. Exercise the shipped picker and its API requests on both
// engines, including iOS-style fixed portrait screen dimensions.
const { chromium, webkit } = require('../.tools/node_modules/playwright')
const assert = require('node:assert/strict')
const fs = require('node:fs'), path = require('node:path')
const origin='https://display.test'
async function test(engine) {
  const edge='C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
  const browser=await engine.launch({headless:true,...(engine===chromium && fs.existsSync(edge)?{executablePath:edge}:{})})
  try {
    const page=await browser.newPage({viewport:{width:440,height:780},hasTouch:true,isMobile:true,serviceWorkers:'block'})
    const errors=[],sent=[]
    page.on('pageerror',e=>errors.push(e.message))
    page.setDefaultTimeout(5500)
    const base={ID:'main',Width:1920,Height:1080,Primary:true,Hz:60}
    const hosts=['mac','win'].map(ID=>({ID,Name:ID==='mac'?'Office Mac':'Office PC',OS:ID==='mac'?'macOS':'Windows',
      Online:true,screen:true,input:true,Panels:[base],Extendable:true,AutoFit:true,Sessions:0,Managed:false,width:1920,height:1080,hz:60}))
    await page.addInitScript(()=>{
      window.sim={width:440,height:956,dpr:3,type:'portrait-primary'}
      Object.defineProperty(navigator,'platform',{value:'MacIntel'})
      Object.defineProperty(navigator,'maxTouchPoints',{value:5})
      for(const key of ['height','width']) Object.defineProperty(screen,key,{get:()=>sim[key]})
      Object.defineProperty(window,'devicePixelRatio',{get:()=>sim.dpr})
      Object.defineProperty(screen,'orientation',{get:()=>({type:sim.type})})
    })
    await page.route('**/*',r=>{
      const req=r.request(),url=new URL(req.url())
      assert.equal(url.origin,origin)
      if(url.pathname==='/api') {
        const q=req.postDataJSON()
        if(q.Action==='list')return r.fulfill({json:{Self:'win',Local:false,Devices:hosts}})
        assert(['extend','unextend'].includes(q.Action))
        sent.push(q)
        const d=hosts.find(d=>d.ID===q.Target)
        const response=q.Fit ? {...d,Managed:true,ManagedID:'tablet',
          Panels:[base,{ID:'tablet',Primary:false,Hz:60,...q.Fit}]} : d
        return r.fulfill({json:{Device:response}})
      }
      assert(/^\/[\w.-]*$/.test(url.pathname))
      return r.fulfill({path:path.join(__dirname,'../web',url.pathname.slice(1)||'index.html')})
    })
    await page.goto(origin)
    await page.waitForSelector('.card.mac')
    const preview=page.locator('#fitPreview')
    const select=page.locator('#displayFit')
    for (const [host,short,long,dpr,landscape] of [
      ['mac',440,956,3,false],['win',440,956,3,true],['mac',820,1180,2,true],['win',820,1180,2,false]]) {
      const w=(landscape?long:short)*dpr,h=(landscape?short:long)*dpr
      await page.setViewportSize({width:w/dpr,height:Math.max(340,h/dpr-94)})
      await page.evaluate(([host,short,long,dpr,landscape])=>{
        hideDialog()
        Object.assign(sim,{width:short,height:long,dpr,type:landscape?'landscape-primary':'portrait-primary'})
        panels(host)
      },[host,short,long,dpr,landscape])
      assert.equal(await select.inputValue(),'auto')
      assert.equal(await page.locator('#displayFit option[value="lightPhone"]').count(),host==='win'?1:0)
      assert((await preview.innerText()).includes(w+' × '+h))
      assert.equal(await page.locator('#sheet [data-do^="extendNow:"]').first().getAttribute('data-do'),'extendNow:'+host+':view')
      assert(await page.evaluate(()=>{const el=$('#sheet');return el.scrollWidth<=el.clientWidth+1 && document.documentElement.scrollWidth<=innerWidth+1}))
      await page.evaluate(()=>{window.startArgs=[];window.connect=async(d,watch,via,quality,attempt,panel)=>{window.startArgs.push({watch,id:panel.ID})}})
      const old=sent.length
      await page.locator('#sheet [data-do="extendNow:'+host+':view"]').click()
      await page.waitForFunction(()=>window.startArgs?.length===1)
      assert.deepEqual(await page.evaluate(()=>window.startArgs[0]),{watch:true,id:'tablet'})
      assert.equal(sent.length,old+1)
      assert.deepEqual(sent.at(-1).Fit,{Width:w,Height:h})
      await page.evaluate(async host=>{await refresh(true);panels(host)},host)
    }
    await page.evaluate(()=>{sim.type='landscape-primary';applyViewport()})
    assert((await preview.innerText()).includes('2360 × 1640'))
    await page.setViewportSize({width:820,height:428})
    await page.evaluate(()=>applyViewport())
    assert((await preview.innerText()).includes('2360 × 1640'))
    await select.selectOption('phoneV')
    await page.evaluate(()=>{sim.type='portrait-primary';panels('win',true);applyViewport()})
    assert.equal(await select.inputValue(),'phoneV')
    assert((await preview.innerText()).includes('1320 × 2868'))
    await select.selectOption('lightPhoneV')
    assert((await preview.innerText()).includes('880 × 1912'))
    // The app refreshes its device list periodically. Keep the simulated
    // host's reply consistent during the entire legacy-host scenario.
    hosts.find(d=>d.ID==='win').AutoFit=false
    await page.evaluate(async()=>{await refresh(true);panels('win',true)})
    assert.equal(await select.count(),0)
    await page.locator('#sheet [data-do="extendNow:win:view"]').click()
    await page.waitForFunction(()=>modal==='screens')
    assert(!('Fit' in sent.at(-1)))
    const layout=await page.evaluate(()=>{
      const d=device('mac')
      hideDialog()
      d.Managed=true;d.ManagedID='side'
      d.Panels.push({ID:'side',Primary:false,Width:1640,Height:2360,Hz:60})
      panels('mac')
      const ok=!!$('#sheet [data-do="viewPanel:mac:side"]') && !!$('#sheet [data-do="openPanel:mac:side"]')
      d.Controlled=true;panels('mac')
      const busy=!!$('#sheet [data-do="viewPanel:mac:side"]') && !$('#sheet [data-do^="openPanel:"]')
      hideDialog();data.Local=true;d.Controlled=false;device('win').AutoFit=true;panels('win')
      return {ok,busy,desktop:$('#displayFit')?.value}
    })
    assert.deepEqual(layout,{ok:true,busy:true,desktop:'pad'})
    const ok=await page.evaluate(()=>{
      for(const [a,b] of [[0,0],[1366,768],[768,1024],[1024,1024],[540,2800],[4320,7680],[240,260],[1112,834]]) {
        for(const scale of [1,1.25,2,3,4]) {
          const {Width:w,Height:h}=fitPixels(a,b,scale,a>b)
          if(Math.min(w,h)<1080 || Math.max(w,h)>3072 || w*h>4200000 || w%4 || h%4 ||
            Math.max(w,h)>2.5*Math.min(w,h))return false
        }
      }
      return true
    })
    assert(ok)
    assert.deepEqual(errors,[])
    console.log(engine.name(),'PASS display shape, rotation, toolbar, mobile display-only, manual, legacy, busy and bounds')
  }finally {await browser.close()}
}
;(async()=>{for(const e of [chromium,webkit])await test(e)})().catch(e=>{console.error(e);process.exitCode=1})
