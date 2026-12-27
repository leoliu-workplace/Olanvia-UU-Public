// Deterministic clocks. No live peer, camera, display or saved frame.
const fs=require('node:fs'),vm=require('node:vm'),path=require('node:path')
const assert=require('node:assert/strict')
const win=vm.createContext({})
const read=file=>fs.readFileSync(path.join(__dirname,'../web',file),'utf8')
const viewer=read('viewer.js')
const code=viewer.slice(viewer.indexOf('function tailLatency('),viewer.indexOf('function mediaInterval('))
const Timing=vm.runInContext(code+read('timing.js')+'\nVideoTiming',win)
const t=new Timing()
t.clock(990,1010,1000000)
t.clock(998,1002,1000000)
assert.equal(t.best.error,3)
for(let n=0;n<44;n++){
  const at=1000+n*100
  const stamp=(0xfffffff0+n)>>>0
  const reveal=()=>t.display({rtpTimestamp:stamp,expectedDisplayTime:at+20,receiveTime:at+4})
  const report=()=>t.host([[stamp,at*1000,7400]],at+100)
  if(n%2){reveal();report()}else{report();reveal()}
}
let v=t.read(5600)
assert(v.full && v.count===44 && v.error===3 && v.present===16 && Math.abs(v.tail-27.4)<0.001)
assert.equal(t.read(13000).tail,null)
t.reset()
assert.equal(t.read(2000).count,0)
t.clock(500,601,1000)
t.host([[1,1000,100]],700)
assert.equal(t.marks.size,0,'no cross-device estimate with an imprecise clock')
t.clock(900,902,901000)
for(let i=0;i<500;i++){
  t.display({rtpTimestamp:i,expectedDisplayTime:1200+i,receiveTime:1190+i})
  t.host([[i+5000,1200000,-1]],1250)
}
assert(t.frames.size<=360 && t.marks.size<=40 && t.receive.length<=360)
t.reset()
t.clock(900,902,901000)
for(let i=0;i<40;i++){
  t.host([[i,(1000+i)*1000,-1]],1100)
  t.display({rtpTimestamp:i,expectedDisplayTime:1010+i})
}
v=t.read(1100)
assert(!v.full && v.present===null && v.tail===10 && v.count===40)
// A 60 FPS counter can hide 50 ms gaps on WebKit. Count an interval only
// once, and only for motion confirmed by surrounding reports from the host.
const cadence=new Timing()
const seen=[]
cadence.report={callbackInterval:g=>seen.push(g)}
cadence.cadence(100,60)
let at=120
for(let i=0;i<43;i++) {
  cadence.callback(at)
  at+=i%10===0?50:17
}
assert.equal(cadence.read(1100).gap,null)
cadence.cadence(1100,60)
assert.equal(cadence.read(1101).gap,50)
assert.equal(seen.length,42)
cadence.callback(1140)
cadence.cadence(2100,1)
assert.equal(cadence.read(2100).gap,null)
assert.equal(seen.length,42)
cadence.cadence(3100,60)
for(let i=0;i<3000;i++)cadence.callback(3150+i*.3)
assert(cadence.pendingGaps.length<=480)
cadence.reset()
cadence.cadence(5100,60)
assert.equal(cadence.read(5100).gap,null)
assert.equal(seen.length,42)
console.log('PASS dynamic callback intervals, no idle or background carryover, bounded memory')
console.log('PASS timestamp wrap, clock uncertainty, no missing-as-zero, bounded history and out-of-order marks')
