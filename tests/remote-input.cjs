'use strict'
// A completely synthetic control session. The sandbox never loads a host,
// user profile or desktop. Only app-authored controls may be previewed.
const {chromium,webkit}=require('../.tools/node_modules/playwright')
const assert=require('node:assert/strict'), path=require('node:path'), fs=require('node:fs')
const origin='https://input.invalid'
function fixture(){
  const vv=new EventTarget()
  window.resizeRemote=(height,top=0)=>{
    Object.assign(vv,{height,offsetTop:top,scale:1,width:innerWidth})
    vv.dispatchEvent(new Event('resize'))
    window.dispatchEvent(new Event('resize'))
  }
  Object.defineProperty(window,'visualViewport',{value:vv})
  Object.defineProperty(navigator,'platform',{get:()=>Math.min(screen.width,screen.height)<600?'iPhone':'MacIntel'})
  Object.defineProperty(navigator,'maxTouchPoints',{value:5})
  Object.defineProperty(navigator,'standalone',{value:true})
  resizeRemote(innerHeight)
  window.fetch=async(url,options)=>{
    if(url!=='/api') throw Error('unexpected request')
    const act=JSON.parse(options.body).Action
    if(act==='stop')return new Response('{}')
    if(act!=='list')throw Error('unexpected action '+act)
    return new Response(JSON.stringify({Self:'win',Local:false,KeyWake:false,
      Devices:['mac','win'].map(ID=>({ID,Name:ID==='win'?'Office PC':'Office Mac',
        OS:ID==='win'?'Windows':'macOS',Online:true,screen:true,input:true,width:1920,height:1080}))}))
  }
  window.controlHost=(id,view=false)=>{
    if(live)throw Error('close previous fixture')
    window.packets=[]
    const channel={readyState:'open',bufferedAmount:0,send(raw){
      if(typeof raw==='string')packets.push(JSON.parse(raw))
    }}
    live={d:device(id),ready:Date.now(),view,mouse:false,touchActive:true,quality:profile(),seq:0,barrier:0,
      localCursor:!view,inputVersion:1,control:channel,pointer:channel,transport:'rtc',lastMotion:-Infinity}
    document.body.classList.add('streaming')
    $('#viewer').hidden=false
    $('#waiting').hidden=true
    $('#stage').style.background='linear-gradient(125deg,#314054,#6a84ac)'
    document.documentElement.style.setProperty('--sat','48px')
    document.documentElement.style.setProperty('--sab','34px')
    pos={x:.36,y:.46};zoom=1;px=py=0;folded=false
    drawDock();resizeScreen()
  }
  window.drain=()=>packets.splice(0).map(p=>p.t==='key'? (p.down?'+':'-')+p.code:p.t==='text'?p.text:p.t)
  window.typeInput=(value,kind='insertText',isComposing=false)=>{
    ime.value=caretAnchor+value
    ime.dispatchEvent(new InputEvent('input',{data:value,bubbles:true,isComposing,inputType:kind}))
  }
  window.compose=(word,finalInput)=>{
    ime.dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true}))
    typeInput('pin', 'insertCompositionText', true)
    ime.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',isComposing:true,bubbles:true}))
    ime.dispatchEvent(new CompositionEvent('compositionend',{data:word,bubbles:true}))
    if(finalInput)typeInput(word,'insertFromComposition')
  }
  window.geometry=()=>{
    const b=keyBar.getBoundingClientRect(),c=$('#keyHide').getBoundingClientRect()
    const v=visualViewport
    const e=document.elementFromPoint(c.x+c.width/2,c.y+c.height/2)
    return {height:b.height,width:b.width,x:c.x,y:c.y,button:c.width,buttonHeight:c.height,
      hit:e?.closest('button')?.id==='keyHide',inside:c.right<=innerWidth&&c.x>=0&&b.bottom<=v.height+v.offsetTop+1&&b.top>=v.offsetTop,
      clear:stage.getBoundingClientRect().bottom<=b.top+1,active:document.activeElement===ime,
      scrollable:keyRail.scrollWidth>keyRail.clientWidth+1,
      tabs:$('#keyGroups').scrollWidth<=$('#keyGroups').clientWidth+1}
  }
}
async function inspectCursor(p,id) {
  const info=await p.evaluate(async()=>{
    const style=getComputedStyle(touchCursor)
    const img=new Image()
    img.src=style.backgroundImage.match(/url\(["']?([^"')]+)/)[1]
    await img.decode()
    const cv=document.createElement('canvas')
    cv.width=img.naturalWidth*3;cv.height=img.naturalHeight*3
    const ctx=cv.getContext('2d',{willReadFrequently:true})
    ctx.drawImage(img,0,0,cv.width,cv.height)
    const data=ctx.getImageData(0,0,cv.width,cv.height).data
    let dark=0,light=0,top=cv.height,left=cv.width,right=0,bottom=0
    for(let y=0;y<cv.height;y++)for(let x=0;x<cv.width;x++){
      let k=(y*cv.width+x)*4
      if(data[k+3]>127) {
        if(data[k]<70)dark++
        if(data[k]>200)light++
        top=Math.min(top,y);left=Math.min(left,x);right=Math.max(right,x);bottom=Math.max(bottom,y)
      }
    }
    const err=(obj,pt,hot)=>{
      const b=obj.getBoundingClientRect(),r=live.bounds
      return Math.max(Math.abs(b.x+hot[0]-(r.x+pt.x*r.width)),Math.abs(b.y+hot[1]-(r.y+pt.y*r.height)))
    }
    const native=getComputedStyle(stage).cursor
    const values=[err(touchCursor,pos,arrowHot)]
    const width=touchCursor.getBoundingClientRect().width
    zoom=2.4;resizeScreen();values.push(err(touchCursor,pos,arrowHot))
    const sameWidth=touchCursor.getBoundingClientRect().width===width
    live.view=true;live.panelCursor=true;live.localCursor=false
    const panel=(seq,shape)=>{
      const b=new DataView(new ArrayBuffer(10))
      b.setUint8(0,0x50);b.setUint8(1,shape);b.setUint32(2,seq);b.setUint16(6,31223);b.setUint16(8,35567)
      panelMessage(live,b.buffer)
    }
    panel(1,1)
    const watchdog=live.panelExpiry
    const same=touchCursor.hidden&&!live.panelTip.hidden&&getComputedStyle(live.panelTip).backgroundImage===style.backgroundImage
    values.push(err(live.panelTip,live.remotePoint,live.hot))
    panel(2,9)
    const hand=live.panelTip.querySelector('svg')?.getAttribute('fill')
    panel(3,11)
    const wait=live.panelTip.matches('.waiting:not(.arrow)')
    panel(4,12)
    const busy=live.panelTip.matches('.waiting.arrow')
    panel(5,1)
    const reset=live.panelTip.matches('.arrow:not(.waiting)')&&!live.panelTip.firstChild
    const previous=live.remotePoint
    panel(6,1)
    if(!watchdog || watchdog!==live.panelExpiry || live.remotePoint!==previous)
      throw Error('duplicate cursor rearmed the watchdog or redrew the same point')
    panel(5,0)
    if(live.panelTip.hidden) throw Error('out-of-order cursor update')
    panel(7,0)
    const hide=live.panelTip.hidden&&live.panelExpiry===null
    live.view=false;live.panelCursor=false;live.localCursor=true;live.mouse=false
    live.cross={mode:'locked',side:false};paintPointer(live)
    const cross=!touchCursor.hidden&&getComputedStyle(stage).cursor==='none'
    live.cross.side=true;paintPointer(live)
    const leftPrimary=touchCursor.hidden
    live.cross=null;live.touchActive=true;zoom=1;paintPointer(live);resizeScreen()
    return {native,same,sameWidth,reset,hide,hand,cross,leftPrimary,wait,busy,hotspot:Math.max(...values),
      width:(right-left+1)/3,height:(bottom-top+1)/3,dark,light}
  })
  console.log('cursor',id,JSON.stringify(info))
  assert(info.same&&info.sameWidth&&info.reset&&info.hide&&info.cross&&info.leftPrimary)
  assert(info.hotspot<.2)
  assert(info.native.includes(id==='mac'?'cursor.svg?v=mac1':'cursor-win.svg?v=win1'))
  assert(info.height>15&&info.height<19.5&&info.width>=9&&info.width<13.5)
  assert(info.dark>30&&info.light>30)
  if(id==='mac')assert(info.dark>info.light)
  else {assert(info.light>info.dark&&info.wait&&info.busy);assert.equal(info.hand,'#fff')}
}
async function mobileCommitChecks(p, input) {
  const actual=await p.evaluate(async()=>{
    const results=[]
    const run=async (action)=>{
      armIME()
      action()
      await new Promise(resolve=>setTimeout(resolve,26))
      results.push(drain())
    }
    const marked=()=>{
      ime.dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true}))
      typeInput('pin','insertCompositionText',true)
    }
    const end=data=>ime.dispatchEvent(new CompositionEvent('compositionend',{bubbles:true,data}))
    const before=(data,cancelable=true)=>ime.dispatchEvent(new InputEvent('beforeinput',
      {bubbles:true,cancelable,inputType:'insertText',data}))
    await run(()=>ime.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertText',data:'a'})))
    await run(()=>before('b'))
    await run(()=>{before('c');typeInput('c');before('c')})
    await run(()=>{before('d',false);typeInput('d')})
    await run(()=>{marked();end('');typeInput('拼','insertFromComposition')})
    await run(()=>{marked();typeInput('拼','insertFromComposition');end('')})
    await run(()=>{marked();end('')})
    await run(()=>{marked();end('拼');setTimeout(()=>typeInput('拼','insertFromComposition'),8)})
    await run(()=>{typeInput('a');typeInput('a')})
    await run(()=>{marked();end('我');marked();end('我')})
    await run(()=>{typeInput('语音和文字','insertReplacementText')})
    return results
  })
  assert.deepEqual(actual,[['a'],['b'],['c','c'],['d'],['拼'],['拼'],[],['拼'],['a','a'],['我','我'],['语音和文字']])
  const loc=p.locator('#ime')
  await loc.tap()
  assert(await p.evaluate(()=>document.activeElement===ime && ime.offsetWidth>=100 &&
    getComputedStyle(ime).opacity==='1' && !ime.readOnly))
  await p.keyboard.insertText('直接输入')
  assert.deepEqual(await input(),['直接输入'])
}

async function mobileFeedbackChecks(p, tap, input, preview) {
  await p.evaluate(()=>{live.keyboardV1=true})
  const ack=async(id,ok)=>p.evaluate(([inputID,ok])=>controlMsg(live,JSON.stringify({t:'input',inputID,ok})),[id,ok])
  const take=()=>p.evaluate(()=>packets.splice(0))
  await p.evaluate(()=>typeInput('确认'))
  let sent=await take()
  assert.deepEqual(sent,[{t:'text',text:'确认',inputID:1}])
  await ack(99,true)
  assert(await p.evaluate(()=>live.keyReceipts.size===1))
  await ack(1,true)
  assert(await p.evaluate(()=>live.keyReceipts.size===0&&$('#imeStatus').dataset.state==='ok'))
  await preview('win-confirmed')
  await tap('keyGroup:edit')
  await tap('keyShortcut:1')
  assert.deepEqual(await take(),[{t:'tap',code:'KeyC',mods:1,inputID:2}])
  await ack(2,true)
  await tap('keyGroup:main')
  await tap('key:ShiftLeft')
  await tap('key:ControlLeft')
  await tap('keyGroup:nav')
  await tap('key:ArrowRight')
  assert.deepEqual(await take(),[{t:'tap',code:'ArrowRight',mods:3,inputID:3}])
  await ack(3,false)
  assert(await p.evaluate(()=>!mods.size && $('#imeStatus').dataset.state==='error'))
  await tap('keyGroup:main')
  await p.evaluate(()=>{live.control.readyState='connecting'; typeInput('禁止重放'); live.control.readyState='open'})
  assert.deepEqual(await input(),[])
  await p.locator('#imeWhole').tap()
  assert.deepEqual(await input(),['release'])
  assert(await p.evaluate(()=>keyBar.hidden && document.activeElement===$('#message') && modal==='compose'))
  await p.locator('#message').fill('编辑好再输入，别回车')
  assert.deepEqual(await input(),[])
  await tap('sendText')
  sent=await take()
  assert.deepEqual(sent,[{t:'text',text:'编辑好再输入，别回车',inputID:4}])
  await p.evaluate(()=>sendComposedText())
  assert.deepEqual(await input(),[])
  await ack(4,false)
  assert(await p.evaluate(()=>$('#message').value==='编辑好再输入，别回车'&&!$('#message').readOnly&&!$('#messageResult').hidden))
  await tap('sendText')
  await ack(5,true)
  assert(await p.evaluate(()=>!$('#message') && $('#backdrop').hidden))
  assert.deepEqual(await input(),['编辑好再输入，别回车'])
  await tap('keyboard')
  await p.evaluate(()=>{live.keyboardV1=false})
}

async function run(engine){
  const edge='C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
  const b=await engine.launch({headless:true,...(engine===chromium&&fs.existsSync(edge)?{executablePath:edge}:{})})
  const errors=[]
  try {
    const p=await b.newPage({viewport:{width:440,height:956},isMobile:true,hasTouch:true,deviceScaleFactor:3,locale:'zh-CN',serviceWorkers:'block'})
    p.setDefaultTimeout(5500)
    p.on('pageerror',e=>errors.push(e.message))
    await p.addInitScript(fixture)
    await p.route('**/*',r=>{
      const u=new URL(r.request().url())
      if(u.origin!==origin||!/^\/[\w.-]*$/.test(u.pathname))return r.abort()
      return r.fulfill({path:path.join(__dirname,'../web',u.pathname.slice(1)||'index.html')})
    })
    await p.goto(origin)
    await p.waitForSelector('.card.mac')
    const input=async()=>p.evaluate(()=>drain())
    const tap=async action=>p.locator('[data-do="'+action+'"]').tap()
    const open=async()=>{
      await tap('keyboard')
      await p.waitForFunction(()=>!keyBar.hidden&&document.activeElement===ime)
    }
    const preview=async name=>{
      if(!process.argv.includes('--preview')||engine!==webkit)return
      const dest=path.join(__dirname,'output')
      fs.mkdirSync(dest,{recursive:true})
      await p.locator('#keys').screenshot({path:path.join(dest,'keys-'+name+'.png'),animations:'disabled',scale:'css'})
    }
    const layout=async (w,h,visible,top,save)=>{
      await p.setViewportSize({width:w,height:h})
      await p.evaluate(([height,top])=>{
        for(const [key,value] of Object.entries({sat:innerWidth>innerHeight?0:48,sab:34,sal:innerWidth>innerHeight?56:0,sar:innerWidth>innerHeight?56:0}))
          document.documentElement.style.setProperty('--'+key,value+'px')
        resizeRemote(height,top)
      },[visible,top])
      await p.waitForFunction(([h,t])=>parseFloat(root.style.getPropertyValue('--visible-height'))===h&&
        parseFloat(root.style.getPropertyValue('--visible-top'))===t,[visible,top])
      await p.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>resolve())))
      const r=await p.evaluate(()=>geometry())
      const pc=await p.evaluate(()=>keyboardState?.pc === true)
      assert(r.hit&&r.tabs&&r.inside&&r.active!==pc&&r.clear&&r.button>=44&&r.buttonHeight>=44,JSON.stringify({w,h,visible,top,r}))
      if(save)await preview(save)
      return r
    }
    for(const id of ['mac','win']){
      await p.evaluate(id=>controlHost(id),id)
      await inspectCursor(p,id)
      await open()
      const before=await layout(440,956,531,14,id+'-phone')
      await tap('keyGroup:fn')
      await p.evaluate(()=>{keyRail.scrollLeft=keyRail.scrollWidth})
      await p.waitForTimeout(75)
      const scrolled=await p.evaluate(()=>geometry())
      assert(scrolled.scrollable&&scrolled.hit&&scrolled.x===before.x)
      await tap('key:F12')
      assert.deepEqual(await input(),['+F12','-F12'])
      await tap('keyGroup:edit')
      await preview(id+'-edit')
      await tap('keyShortcut:1')
      await tap('keyShortcut:2')
      await tap('keyShortcut:4')
      const mod=id==='mac'?'MetaLeft':'ControlLeft'
      const combo=letter=>['+'+mod,'+Key'+letter,'-Key'+letter,'-'+mod]
      assert.deepEqual(await input(),[...combo('C'),...combo('V'),...(id==='mac'?['+MetaLeft','+ShiftLeft','+KeyZ','-KeyZ','-ShiftLeft','-MetaLeft']:combo('Y'))])
      await tap('keyGroup:main')
      await tap('key:'+mod)
      assert.deepEqual(await input(),[])
      await p.evaluate(()=>typeInput('a'))
      assert.deepEqual(await input(),combo('A'))
      await tap('key:'+mod)
      await p.evaluate(()=>typeInput('/'))
      assert.deepEqual(await input(),['+'+mod,'+Slash','-Slash','-'+mod])
      await tap('key:'+mod)
      await p.locator('#stage').tap()
      assert.deepEqual(await input(),['+'+mod,'button','button','-'+mod])
      assert(await p.evaluate(()=>document.activeElement===ime&&!mods.size))
      await tap('key:ShiftLeft')
      await tap('keyGroup:nav')
      await tap('key:ArrowLeft')
      assert.deepEqual(await input(),['+ShiftLeft','+ArrowLeft','-ArrowLeft','-ShiftLeft'])
      await tap('keyGroup:main')
      await p.evaluate(()=>compose('拼写',true))
      await p.waitForTimeout(35)
      await p.evaluate(()=>compose('候选',false))
      await p.waitForTimeout(35)
      await p.evaluate(()=>{typeInput('🚀');typeInput('你好');typeInput('a');typeInput('a')})
      assert.deepEqual(await input(),['拼写','候选','🚀','你好','a','a'])
      await p.evaluate(()=>{compose('连续',false);compose('输入',false);typeInput('!');compose('',false)})
      await p.waitForTimeout(30)
      assert.deepEqual(await input(),['连续','输入','!'])
      await p.keyboard.insertText('中文输入法')
      await p.keyboard.press('Enter')
      await p.keyboard.press('Backspace')
      assert.deepEqual(await input(),['中文输入法','+Enter','-Enter','+Backspace','-Backspace'])
      await mobileCommitChecks(p,input)
      if(id==='win')await mobileFeedbackChecks(p,tap,input,preview)
      const content='a'.repeat(999)+'🧭'+'结束'
      await p.evaluate(text=>typeInput(text,'insertFromPaste'),content)
      const pieces=await input()
      assert.equal(pieces.join(''),content)
      assert(pieces.every(part=>part.length<=1000&&!/[\uD800-\uDBFF]$/.test(part)))
      await p.evaluate(()=>{
        ime.dispatchEvent(new KeyboardEvent('keydown',{key:'Backspace',code:'Unidentified',bubbles:true,cancelable:true}))
        ime.dispatchEvent(new InputEvent('beforeinput',{inputType:'deleteContentBackward',bubbles:true,cancelable:true}))
        ime.dispatchEvent(new InputEvent('beforeinput',{inputType:'insertLineBreak',bubbles:true,cancelable:true}))
        typeInput('','deleteContentForward')
      })
      assert.deepEqual(await input(),['+Backspace','-Backspace','+Enter','-Enter','+Delete','-Delete'])
      await tap('key:Escape')
      assert.deepEqual(await input(),['+Escape','-Escape'])
      assert(await p.evaluate(()=>typingActive() && document.activeElement===ime))
      await tap('key:Enter')
      assert.deepEqual(await input(),['+Enter','-Enter'])
      if(id==='mac'){
        const back=await p.locator('[data-do="key:Backspace"]').boundingBox()
        await p.mouse.move(back.x+back.width/2,back.y+back.height/2)
        await p.mouse.down()
        await p.waitForFunction(()=>packets.length>=4,null,{timeout:2000})
        await p.mouse.up()
        const repeated=await input()
        assert(repeated.length>=4&&repeated.every((e,i)=>e===(i%2?'-':'+')+'Backspace'))
        await p.waitForTimeout(185)
        assert.deepEqual(await input(),[])
      }
      await tap('keyHide')
      assert.deepEqual(await input(),['release'])
      assert(await p.evaluate(()=>live.ready&&ime.value===''&&keyBar.hidden&&document.activeElement!==ime&&$('#dock').offsetHeight>0))
      await p.evaluate(()=>resizeRemote(innerHeight))
      await p.waitForTimeout(70)
      await open()
      await layout(440,956,512,0)
      await tap('keyMode')
      const pcCheck=async (w,h,save)=>{
        await layout(w,h,h,0,save)
        const details=await p.evaluate(()=>{
          const r=$('#pcKeys').getBoundingClientRect()
          const keys=Array.from(document.querySelectorAll('#pcKeys button'))
          return {count:keys.length,covered:keys.filter(b=>{
            const q=b.getBoundingClientRect()
            return q.x<r.left-1||q.right>r.right+1||q.top<r.top-1||q.bottom>r.bottom+1||
              q.height<21||document.elementFromPoint(q.left+q.width/2,q.top+q.height/2)?.closest('button')!==b
          }).map(b=>b.textContent),phoneHidden:ime.readOnly&&document.activeElement!==ime, over:$('#keys').scrollWidth-$('#keys').clientWidth}
        })
        assert(details.phoneHidden&&details.count>=40&&details.over<=1&&!details.covered.length,JSON.stringify({w,h,details}))
      }
      await pcCheck(440,956,id+'-pc')
      for (const code of ['Backspace','Enter','ShiftLeft','ArrowUp','ArrowDown','ArrowRight','ArrowLeft'])
        assert.equal(await p.locator('#keys [data-do="key:'+code+'"]').count(),1)
      await tap('key:ArrowUp')
      assert.deepEqual(await input(),['+ArrowUp','-ArrowUp'])
      const pcKey=code=>p.locator('#pcKeys [data-do="key:'+code+'"]').tap()
      await pcKey('ShiftLeft')
      assert.equal(await p.locator('#pcKeys [data-do="key:KeyQ"]').innerText(),'Q')
      await pcKey('KeyQ')
      await pcKey('Space')
      await tap('key:'+mod)
      await pcKey('KeyC')
      await pcKey('symbols')
      await pcKey('ShiftLeft')
      assert.equal(await p.locator('#pcKeys [data-do="key:Digit2"]').innerText(),'@')
      await pcKey('Digit2')
      await pcKey('Slash')
      await pcKey('symbols')
      assert.deepEqual(await input(),['+ShiftLeft','+KeyQ','-KeyQ','-ShiftLeft','+Space','-Space',...combo('C'),
        '+ShiftLeft','+Digit2','-Digit2','-ShiftLeft','+Slash','-Slash'])
      await pcCheck(956,337,id+'-pc-wide')
      await pcCheck(820,1180)
      await pcCheck(375,680)
      await pcCheck(320,600)
      await tap('keyMode')
      assert(await p.evaluate(()=>!keyboardState.pc&&document.activeElement===ime&&$('#pcKeys').hidden))
      await p.keyboard.insertText('中文')
      assert.deepEqual(await input(),['中文'])
      await tap('keyMode')
      await tap('keyHide')
      assert(await p.evaluate(()=>keyBar.hidden&&$('#pcKeys').hidden&&!!live?.ready))
      assert.deepEqual(await input(),['release'])
      await open()
      await layout(956,440,186,12,id+'-landscape')
      await layout(820,1180,710,3,id+'-tablet')
      await layout(1180,820,394,0)
      await layout(375,812,445,0)
      await layout(320,680,315,7)
      await layout(440,956,516,0)
      await p.keyboard.press('Escape')
      assert.deepEqual(await input(),['release'])
      assert(await p.evaluate(()=>keyBar.hidden&&!!live))
      await open()
      await p.evaluate(()=>resizeRemote(innerHeight))
      await p.waitForFunction(()=>keyBar.hidden)
      assert.deepEqual(await input(),['release'])
      await open()
      await tap('key:'+mod)
      await p.evaluate(()=>window.dispatchEvent(new Event('blur')))
      assert(await p.evaluate(()=>!mods.size&&keyBar.hidden&&ime.readOnly))
      assert.deepEqual(await input(),['release'])
      await open()
      await p.evaluate(()=>{compose('不要跨会话发送',false);closeKeyboard(false)})
      await p.waitForTimeout(50)
      assert.deepEqual(await input(),[])
      await p.evaluate(()=>disconnect())
      await p.evaluate(()=>controlHost('mac',true))
      await p.evaluate(async()=>{await liveAction('keyboard');await liveAction('key','Enter');typeInput('ignored')})
      assert.deepEqual(await input(),[])
      assert(await p.evaluate(()=>keyBar.hidden))
      await p.evaluate(()=>disconnect())
    }
    assert.deepEqual(errors,[])
    console.log(engine.name(),'PASS both hosts, DPI, hotspot, cross-display, pinned dismissal, groups, IME, modifiers, focus, view-only, rotation and safe areas')
  }finally{await b.close()}
}
;(async()=>{for(const engine of [chromium,webkit])await run(engine)})().catch(e=>{console.error(e);process.exitCode=1})
