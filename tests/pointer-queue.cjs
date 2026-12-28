// Exercise the production scheduler against browser-style drain events and
// a deterministic clock. No connection, host input or network is involved.
'use strict'
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm')
const assert=require('node:assert/strict')
const source=fs.readFileSync(path.join(__dirname,process.argv[2]||'../web/pointer.js'),'utf8')
function run(drain,issue) {
  let now=0,seq=0,callbacks=0
  const events=[],tasks=new Map()
  const context=vm.createContext({
    performance:{now:()=>now},document:{querySelector:()=>({})},clamp:x=>x,
    setTimeout(fn,delay){tasks.set(++seq,{fn,due:now+delay});return seq},
    clearTimeout(id){tasks.delete(id)}
  })
  vm.runInContext(source,context)
  function advance(to) {
    while(tasks.size) {
      const [id,job]=[...tasks].sort((a,b)=>a[1].due-b[1].due)[0]
      if(job.due>to)break
      if(++callbacks>5000)throw Error('infinite retry')
      now=job.due;tasks.delete(id);job.fn()
    }
    now=to
  }
  function pipe(name){return {readyState:'open',bufferedAmount:300,
    send(raw){const b=new DataView(raw);events.push([name,now,b.getUint32(1)])}}}
  const s=context.live={seq:0,barrier:0,lastMotion:-Infinity,transport:'rtc',inputVersion:1,ready:true,
    lowDelay:true,rtt:7,rttWindow:[7,8,7,8,7],pointer:pipe('pointer'),control:pipe('control')}
  const move=()=>context.send({t:'move',x:0.4,y:0.3})
  if(issue==='loss'){
    s.control.bufferedAmount=s.pointer.bufferedAmount=0
    move();advance(100)
    assert.equal(events.length,2)
    return {repairMs:events[1][1]}
  }
  for(let i=0;i<1000;i++){advance(i);move()}
  advance(1001)
  const count=callbacks
  assert.equal(events.length,0)
  s[drain].bufferedAmount=0
  if(drain==='control')context.resumeCorrection(s)
  else if(context.resumeMotion)context.resumeMotion(s)
  else {context.clearTimeout(s.flushTimer);context.flushMotion(s)}
  advance(1038)
  assert.equal(events[0][2],1000)
  context.cancelMotion(s)
  assert.equal(tasks.size,0)
  return {callbacks:count,drainMs:events[0][1]-1001,sequence:events[0][2]}
}
const result={pointer:run('pointer'),control:run('control'),...run('pointer','loss')}
console.log(JSON.stringify(result))
if(!process.argv[2]) {
  for(const k of ['pointer','control']) {
    assert.ok(result[k].callbacks<=85)
    assert.equal(result[k].drainMs,0)
  }
  assert.ok(result.repairMs<=12)
}
