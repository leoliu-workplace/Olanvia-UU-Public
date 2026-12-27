// Exercise the actual decision code, with no browser or host needed. The first
// three rows use rounded 1 s samples from an overloaded 60 Hz test stream.
// Packet loss is deliberately zero to also exercise delayed packets repaired
// before getStats(). A lone slow counter must not degrade the picture.
const fs = require('node:fs')
const vm = require('node:vm')
const path = require('node:path')
const assert = require('node:assert/strict')
const src = fs.readFileSync(path.join(__dirname,'../web/viewer.js'),'utf8')
const fragment = src.slice(src.indexOf('function stallStatus('),src.indexOf('async function tick('))
const ctx = vm.createContext({document:{hidden:false},prefs:{quality:'auto'},previewEncoder:'preview'})
const [health,plan] = vm.runInContext(fragment+'\n;[streamHealth,planRate]',ctx)
const trace = [
  [71,38,5.6,5464], [96,42,6.3,4686], [54,43,5.9,4426],
  [19,38,6.4,4706], [45,43,6.5,4731], [135,33,5.3,4185],
]
function replay(modify=()=>{}, levels=trace) {
  const s={d:{ID:'win'},transport:'rtc',quality:{Height:1080,Rate:12,FPS:60},ready:1,healthFrom:0,
    adaptiveRate:true,autoQuality:true,stableDetail:true,playbackSeen:true,bad:0,rttWindow:Array(20).fill(11),lowDelay:true}
  const rows=[]
  let rate=12
  for(const [n,[rtt,fps,mbps,estimate]] of levels.entries()){
    const t=5000+n*1000
    s.rtt=rtt
    s.hostAt=t
    const host={frames:60,rate,fps:60,height:1080,estimateKbps:estimate,targetKbps:rate*500}
    const media={loss:0,packets:620,bitrate:mbps,seconds:1,fps:60,buffer:12,decode:2,drops:0,freezes:0}
    const display={fps,missed:60-fps,kept:fps}
    modify({s,host,media,display,n})
    const h=health(s,media,display,host,t)
    const step=plan(s,h,media,host,t)
    rows.push({rate:step?.target,resize:h.reduce && !step?.hold})
    if(step?.target)rate=step.target
  }
  return rows
}
const actions=replay()
assert.deepEqual(actions.map(r=>r.rate||0),[0,0,9,0,0,0])
assert(!actions.some(r=>r.resize))
for(const [label,adjust] of Object.entries({
  quiet:({host})=>{host.frames=2},
  spare:({host})=>{host.estimateKbps=11000},
  noEstimate:({host})=>{delete host.estimateKbps},
  noDecode:({media})=>{media.decode=null},
  slowDecode:({media})=>{media.decode=22},
  cleanPlayback:({display})=>{display.missed=1;display.fps=59},
  quietPicture:({media})=>{media.bitrate=.75},
  longStableRoute:({s})=>{s.rttWindow.fill(210);s.rtt=221},
  brief:({s,n})=>{if(n%3===2)s.rtt=10},
  fixed:({s})=>{s.adaptiveRate=false},
  unknownEncoder:({host})=>{delete host.targetKbps},
  differentHost:({s})=>{s.d.ID='mac'},
  compatibility:({s})=>{s.transport='ws'},
  inactive:({s})=>{s.playbackSeen=false},
})){
  assert(!replay(adjust).some(r=>r.rate),label+' changed bitrate')
}
const burst=[[36,39,6.2,5146],[90,41,6.1,5134],[32,39,6.2,5623],[20,35,5.7,5508],[11,38,6,5200]]
assert(!replay(()=>{},burst).some(r=>r.rate || r.resize),'timely decode caused a reconnect')
assert(replay(({media})=>{media.decode=22},burst)[3].resize,'real decoder pressure must be handled')
assert(replay(({display})=>{display.fps=15;display.missed=45},burst)[3].resize,'prolonged near-stall must be handled')
assert(replay(({s})=>{s.stableDetail=false},burst)[3].resize,'regular adaptation unexpectedly disabled')
console.log('PASS mixed network pressure, delayed playback with fast decode, real overload, legacy mode and brief spikes')
