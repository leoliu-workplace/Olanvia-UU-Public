// All host and input endpoints are simulated. The browser owns only this test page.
const { chromium, webkit } = require('../.tools/node_modules/playwright')
const assert = require('node:assert/strict')
const fs=require('node:fs'),path=require('node:path')
const address='https://desktop.invalid'
function init() {
  const primary={ID:'base',Primary:true,Width:1920,Height:1080,PointWidth:1920,PointHeight:1080,Left:0,Top:0,Hz:60}
  const side={ID:'side',Primary:false,Width:2360,Height:1640,PointWidth:1180,PointHeight:820,Left:1920,Top:0,Hz:60}
  const mac={ID:'mac',Name:'Office Mac',OS:'macOS',Online:true,screen:true,input:true,
    Managed:true,ManagedID:'side',Headless:true,Panels:[side,primary],width:1920,height:1080,hz:60}
  window.lab={mac,primary,side,events:[],starts:[],legacy:false}
  const reply=value=>new Response(JSON.stringify(value),{headers:{'Content-Type':'application/json'}})
  window.fetch=async(url,o)=>{
    if(url!=='/api')throw Error('unexpected URL')
    const q=JSON.parse(o.body)
    if(q.Action==='list')return reply({Self:'win',Devices:[mac],Local:true,KeyWake:false})
    if(q.Action==='stop')return reply({})
    if(q.Action==='start'){
      lab.starts.push(q)
      return reply({Session:'test',SDP:'mock',InputVersion:q.InputVersion,LocalCursor:q.LocalCursor,
        PanelCursor:q.PanelCursor,CrossPanel:q.CrossPanel&&!lab.legacy?side:undefined})
    }
    throw Error('unexpected action')
  }
  Object.defineProperty(navigator,'wakeLock',{value:undefined})
  window.RTCPeerConnection=class {
    constructor(){this.connectionState='connected'}
    addTransceiver(){return {receiver:{},setCodecPreferences(){}}}
    createDataChannel(label){return {readyState:'open',bufferedAmount:0,send(v){
      if(typeof v==='string'){lab.events.push(JSON.parse(v));return}
      const d=new DataView(v)
      lab.events.push({t:'move',side:d.getUint8(0)===0x58,seq:d.getUint32(1),after:d.getUint32(5),x:d.getUint16(9)/65535,y:d.getUint16(11)/65535,label})
    }}}
    async createOffer(){return {sdp:'offer'}}
    async setLocalDescription(){}
    async setRemoteDescription(){
      Object.defineProperties(video,{videoWidth:{value:1920,configurable:true},videoHeight:{value:1080,configurable:true}})
      clearInterval(live.timer)
      seen(live)
    }
    close(){}
  }
}
async function run(engine){
  const edge='C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
  const browser=await engine.launch({headless:true,...(engine===chromium && fs.existsSync(edge)?{executablePath:edge}:{})})
  try{
    const p=await browser.newPage({viewport:{width:1320,height:820},serviceWorkers:'block'})
    const errors=[]
    p.setDefaultTimeout(7000)
    p.on('pageerror',e=>errors.push(e.message))
    await p.addInitScript(init)
    await p.route('**/*',r=>{
      const u=new URL(r.request().url())
      assert.equal(u.origin,address)
      assert(/^\/[\w.-]*$/.test(u.pathname))
      return r.fulfill({path:path.resolve(__dirname,'../web',u.pathname.slice(1)||'index.html')})
    })
    await p.goto(address)
    await p.waitForSelector('.card.mac')
    const connectPrimary=async()=>{
      await p.evaluate(()=>connect(device('mac'),false,'rtc',profile(),0,lab.primary))
      await p.waitForFunction(()=>live?.ready)
    }
    await connectPrimary()
    assert.equal(await p.evaluate(()=>lab.starts.at(-1).CrossPanel),'side')
    assert(await p.isVisible('#dock [data-do=crossMouse]'))
    const geometry=await p.evaluate(()=>{
      const {primary:a,side:b}=lab
      const r=crossGeometry(a,b)
      r.x=1910;r.y=1000
      const one=crossStep(r,25,0),two=crossStep(r,4000,-100),three=crossStep(r,-1320,30)
      const left=crossGeometry(a,{...b,Left:-1180,Top:130})
      left.x=2;left.y=295
      const four=crossStep(left,-27,-5)
      const single=crossGeometry(a,{...b,Left:2000})
      return [one,two,three,four,single,left.side]
    })
    assert.equal(geometry[0].y,1)
    assert(Math.abs(geometry[0].x-15/1179)<1e-8)
    assert.equal(geometry[1].x,1)
    assert(Math.abs(geometry[2].x-1779/1919)<1e-8)
    assert(Math.abs(geometry[3].x-1155/1179)<1e-8)
    assert.equal(geometry[4],null)
    assert(geometry[5])
    if(engine===chromium) {
      await p.click('#dock [data-do=crossMouse]')
      await p.waitForFunction(()=>live.cross.mode)
      assert.equal(await p.evaluate(()=>live.cross.mode),'locked','a user gesture should capture mouse movement')
      assert(await p.evaluate(()=>document.pointerLockElement===stage))
      const result=await p.evaluate(async()=>{
        const delta=(x,y)=>stage.dispatchEvent(new MouseEvent('mousemove',{bubbles:true,movementX:x,movementY:y,buttons:1}))
        const button=(down)=>stage.dispatchEvent(new MouseEvent(down?'mousedown':'mouseup',{bubbles:true,button:0}))
        lab.events=[]
        button(true)
        delta(1000,0)
        await delay(18)
        const side=[live.cross.side,touchCursor.hidden]
        button(false)
        delta(-1000,0)
        await delay(18)
        const back=[live.cross.side,touchCursor.hidden]
        button(true)
        delta(1200,-40)
        await delay(15)
        return {side,back}
      })
      assert.deepEqual(result,{side:[true,true],back:[false,false]})
      await p.evaluate(()=>document.exitPointerLock())
      await p.waitForFunction(()=>!live.cross.mode)
      const received=await p.evaluate(()=>lab.events)
      assert(received.some(e=>e.t==='button'&&e.down&&!e.side))
      assert(received.some(e=>e.t==='move'&&e.side&&e.label==='pointer'))
      assert(received.some(e=>e.t==='button'&&!e.down&&e.side))
      assert(received.some(e=>e.t==='move'&&!e.side))
      assert.equal(received.at(-1).t,'release')
      assert(await p.evaluate(()=>!mouseHeld&&!heldButtons.size&&!document.pointerLockElement))
    }
    await p.evaluate(()=>{Object.defineProperty(stage,'requestPointerLock',{value:undefined,configurable:true})})
    await p.click('#dock [data-do=crossMouse]')
    assert.equal(await p.evaluate(()=>live.cross.mode),'mapped')
    await p.mouse.click(650,370)
    assert(await p.evaluate(()=>lab.events.some(e=>e.t==='button'&&e.down&&e.side)))
    await p.keyboard.press('Escape')
    assert(await p.evaluate(()=>!live.cross.mode && !lab.events.some(e=>e.t==='key'&&e.code==='Escape')))
    await p.evaluate(()=>Object.defineProperty(stage,'requestPointerLock',{value:()=>undefined,configurable:true}))
    await p.click('#dock [data-do=crossMouse]')
    await p.waitForFunction(()=>live.cross.mode==='mapped')
    await p.keyboard.press('Escape')
    assert(await p.evaluate(()=>!live.cross.mode && !live.cross.pending))
    await p.evaluate(async()=>{await disconnect();lab.legacy=true})
    await connectPrimary()
    assert.equal(await p.locator('#dock [data-do=crossMouse]').count(),0)
    await p.evaluate(async()=>{
      await disconnect()
      lab.legacy=false
      await connect(device('mac'),true,'rtc',profile(),0,lab.side)
    })
    await p.waitForFunction(()=>live?.ready)
    assert(await p.evaluate(()=>live.panelCursor && !live.cross && !lab.starts.at(-1).CrossPanel))
    assert.equal(await p.locator('#dock [data-do=crossMouse]').count(),0)
    await p.evaluate(()=>disconnect())
    assert.deepEqual(errors,[])
    console.log(engine.name(),'PASS · authorized crossing, left/right HiDPI, drag, release, mapped mode, old hosts and view-only')
  } finally {await browser.close()}
}
;(async()=>{for(const engine of [chromium,webkit])await run(engine)})().catch(e=>{console.error(e);process.exitCode=1})
