// Render only synthetic device data. Never open a real device, network or pairing session.
const fs = require('node:fs')
const path = require('node:path')
const assert = require('node:assert/strict')
const { chromium, webkit } = require('../.tools/node_modules/playwright')
const desktop = {width: 1280, height: 820}
const root = path.join(__dirname, '../web')
const base = 'http://demo.invalid'
const devices = {
  win: {ID:'win', Name:'Studio PC', OS:'Windows', width:2560, height:1440, hz:120},
  mac: {ID:'mac', Name:'Office Mac', OS:'macOS', width:1920, height:1080, hz:60},
}
async function test(engine) {
  const options={headless:true}
  if (engine === chromium && process.platform === 'win32') {
    const chrome='C:/Program Files/Google/Chrome/Application/chrome.exe'
    if (fs.existsSync(chrome)) options.executablePath=chrome
  }
  const b=await engine.launch(options)
  try{
    const p=await b.newPage({viewport:desktop,serviceWorkers:'block',locale:'zh-CN'})
    const errors=[]
    p.on('pageerror',e=>errors.push(e.message))
    p.setDefaultTimeout(6500)
    let ids=['win','mac']
    await p.route('**/*', async route=>{
      const req=route.request(),u=new URL(req.url())
      if(u.origin!==base || !/^\/[\w.-]*$/.test(u.pathname)) {
        errors.push('non-fixture request');return route.abort()
      }
      if(u.pathname==='/api'){
        assert.equal(req.postDataJSON().Action,'list')
        return route.fulfill({json:{Self:ids[0],Local:true,KeyWake:false,Devices:ids.map(id=>({
          ...devices[id],Online:true,screen:true,input:true,Extendable:id==='mac',Headless:id==='mac',
          Panels:[{ID:'primary',Primary:true,Width:devices[id].width,Height:devices[id].height,Hz:devices[id].hz}],
          Host:id+'.example.ts.net:9460'
        }))}})
      }
      return route.fulfill({path:path.join(root,u.pathname==='/'?'index.html':u.pathname.slice(1))})
    })
    for (const group of [['win','mac'],['mac'],['win']]){
      ids=group
      for (const viewport of [desktop,{width:820,height:1180},{width:440,height:956},{width:390,height:740}]) {
        await p.setViewportSize(viewport)
        await p.goto(base+'/')
        await p.waitForSelector('.card')
        await p.evaluate(()=>document.fonts.ready)
        assert.equal(await p.locator('.card').count(),group.length)
        assert(await p.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
        assert.equal(await p.locator('[data-do=boot]').count(),0)
        assert.equal(await p.locator('.mac .panel-entry').count(),group.includes('mac')?1:0)
        if (group.includes('mac')) {
          const entry=p.locator('.mac .panel-entry')
          assert.match(await entry.innerText(),/创建扩展屏/)
          await entry.click()
          const code=group[0]==='mac'?'extend:mac':'extendNow:mac'
          assert(await p.locator('#sheet [data-do="'+code+'"]').isVisible())
          assert.match(await p.locator('#sheet').innerText(), /2360 × 1640/)
          await p.locator('#sheet [data-do="close"]').click()
        }
        if(process.argv.includes('--preview') && group.length===2 && viewport===desktop && engine===chromium){
          fs.mkdirSync(path.join(__dirname,'output'),{recursive:true})
          await p.screenshot({path:path.join(__dirname,'output','community-preview.png'),animations:'disabled',fullPage:true})
        }
        await p.evaluate(()=>{tab='settings';render()})
        assert.equal(await p.locator('[data-do=boot]').count(),0)
        assert.equal(await p.locator('[data-do=pairing]').count(),1)
        await p.evaluate(()=>{tab='home';render();details(data.Self)})
        assert((await p.locator('#sheet').textContent()).includes(devices[group[0]].Name))
      }
    }
    assert.deepEqual(errors,[])
    console.log(engine.name(),'PASS · 12 single/dual-host desktop and mobile layouts')
  }finally{await b.close()}
}
;(async()=>{for(const engine of [chromium,webkit])await test(engine)})().catch(e=>{console.error(e.message);process.exitCode=1})
