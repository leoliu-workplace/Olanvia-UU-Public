import AppKit
import WebKit
import ScreenCaptureKit
import VideoToolbox
import Foundation
import ApplicationServices

let mainID = (CommandLine.arguments.count>5 && CommandLine.arguments[1]=="--stream") ? (UInt32(CommandLine.arguments[5]) ?? CGMainDisplayID()) : CGMainDisplayID()
let bounds = CGDisplayBounds(mainID)
let sideID:CGDirectDisplayID? = {
    let args = CommandLine.arguments
    guard let flag = args.firstIndex(of:"--side-screen"), flag+1 < args.count,
          let id = UInt32(args[flag+1]), id != mainID, CGDisplayIsActive(id) != 0 else { return nil }
    return id
}()
let sideBounds = sideID.map { CGDisplayBounds($0) }
let timedFrames = CommandLine.arguments.contains("--pts")
let separatePointer = CommandLine.arguments.contains("--panel-cursor")
let includePointer = !separatePointer && !CommandLine.arguments.contains("--local-cursor")
let interactiveRTC = CommandLine.arguments.contains("--interactive-rtc")
func err(_ message: String) { FileHandle.standardError.write(Data((message + "\n").utf8)) }
func check(_ result: OSStatus, _ what: String) {
    if result != noErr { err("\(what) \(result)"); exit(2) }
}
let keyMap: [String:Int] = [
    "KeyA":0,"KeyS":1,"KeyD":2,"KeyF":3,"KeyH":4,"KeyG":5,"KeyZ":6,"KeyX":7,"KeyC":8,"KeyV":9,
    "KeyB":11,"KeyQ":12,"KeyW":13,"KeyE":14,"KeyR":15,"KeyY":16,"KeyT":17,"Digit1":18,"Digit2":19,
    "Digit3":20,"Digit4":21,"Digit6":22,"Digit5":23,"Equal":24,"Digit9":25,"Digit7":26,"Minus":27,"Digit8":28,
    "Digit0":29,"BracketRight":30,"KeyO":31,"KeyU":32,"BracketLeft":33,"KeyI":34,"KeyP":35,"Enter":36,
    "KeyL":37,"KeyJ":38,"Quote":39,"KeyK":40,"Semicolon":41,"Backslash":42,"Comma":43,"Slash":44,"KeyN":45,
    "KeyM":46,"Period":47,"Tab":48,"Space":49,"Backquote":50,"Backspace":51,"Escape":53,"MetaRight":54,
    "MetaLeft":55,"ShiftLeft":56,"CapsLock":57,"AltLeft":58,"ControlLeft":59,"ShiftRight":60,"AltRight":61,"ControlRight":62,
    "F1":122,"F2":120,"F3":99,"F4":118,"F5":96,"F6":97,"F7":98,"F8":100,"F9":101,"F10":109,"F11":103,"F12":111,
    "Home":115,"PageUp":116,"Delete":117,"End":119,"PageDown":121,"ArrowLeft":123,"ArrowRight":124,"ArrowDown":125,"ArrowUp":126
]
struct Event: Decodable { let t:String; var x,y,dy,dx:Double?; var b:Int?; var code,text:String?; var down:Bool?; var rate:Int?; var side:Bool? }
var buttons = Set<Int>()
var pressed = Set<String>()
private var lastClick = (time: -1.0, point: CGPoint.zero, button: -1, count: Int64(0))
private var clickCounts = [Int:Int64]()
private var lastPoint: CGPoint?
var modifiers: CGEventFlags {
    var m: CGEventFlags = []
    for k in pressed {
        if k.hasPrefix("Shift") { m.insert(.maskShift) }
        if k.hasPrefix("Meta") { m.insert(.maskCommand) }
        if k.hasPrefix("Alt") { m.insert(.maskAlternate) }
        if k.hasPrefix("Control") { m.insert(.maskControl) }
    }
    return m
}
func post(_ e:CGEvent?) { e?.flags = modifiers; e?.post(tap:.cghidEventTap) }
func input(_ e:Event) {
    switch e.t {
    case "key":
        guard let code=e.code, let k=keyMap[code] else {return}
        let down = e.down == true
        if down { pressed.insert(code) } else if pressed.remove(code) == nil { return }
        post(CGEvent(keyboardEventSource:nil, virtualKey:CGKeyCode(k), keyDown:down))
    case "text":
        for ch in (e.text ?? "").prefix(1024) {
            let u = Array(String(ch).utf16)
            for down in [true,false] {
                let ev=CGEvent(keyboardEventSource:nil,virtualKey:0,keyDown:down)
                ev?.keyboardSetUnicodeString(stringLength:u.count,unicodeString:u)
                post(ev)
            }
        }
    case "wheel":
        post(CGEvent(scrollWheelEvent2Source:nil,units:.pixel,wheelCount:2,
                     wheel1:Int32(-(e.dy ?? 0)),wheel2:Int32(-(e.dx ?? 0)),wheel3:0))
    case "move","button":
        let p:CGPoint
        if e.t == "button" && e.down == false && e.x == nil && e.y == nil {
            // A disconnect during a drag must release where the pointer was,
            // even when that location belongs to the second screen.
            p = lastPoint ?? CGEvent(source:nil)?.location ?? .zero
        } else {
            var target = bounds
            if e.side == true {
                guard let id=sideID, let other=sideBounds, !other.isEmpty,
                      CGDisplayIsActive(id) != 0, CGDisplayBounds(id) == other else {
                    if !buttons.isEmpty { input(Event(t:"release")) }
                    return
                }
                target=other
            }
            p = CGPoint(x:target.minX+(target.width-1)*min(1,max(0,e.x ?? 0)),
                        y:target.minY+(target.height-1)*min(1,max(0,e.y ?? 0)))
        }
        let b = e.t == "move" ? (buttons.first ?? 0) : (e.b ?? 0)
        let mb:CGMouseButton = b==2 ? .right : b==1 ? .center : .left
        var kind:CGEventType = .mouseMoved
        if e.t=="button" {
            if e.down == true { buttons.insert(b); kind=b==2 ? .rightMouseDown : b==1 ? .otherMouseDown : .leftMouseDown }
            else {
                guard buttons.remove(b) != nil else {return}
                kind=b==2 ? .rightMouseUp : b==1 ? .otherMouseUp : .leftMouseUp
            }
        } else if !buttons.isEmpty { kind=b==2 ? .rightMouseDragged : b==1 ? .otherMouseDragged : .leftMouseDragged }
        let mouse = CGEvent(mouseEventSource:nil,mouseType:kind,mouseCursorPosition:p,mouseButton:mb)
        if let old=lastPoint {
            mouse?.setIntegerValueField(.mouseEventDeltaX, value:Int64((p.x-old.x).rounded()))
            mouse?.setIntegerValueField(.mouseEventDeltaY, value:Int64((p.y-old.y).rounded()))
        }
        lastPoint=p
        if e.t=="button" && e.down==true {
            let now = ProcessInfo.processInfo.systemUptime
            let same = b == lastClick.button && now-lastClick.time <= NSEvent.doubleClickInterval &&
                hypot(p.x-lastClick.point.x,p.y-lastClick.point.y)<4
            lastClick=(now,p,b,same ? lastClick.count+1 : 1)
            clickCounts[b]=lastClick.count
        }
        if let clicks=clickCounts[b] {
            mouse?.setIntegerValueField(.mouseEventClickState,value:clicks)
            if e.t=="button" && e.down != true {clickCounts.removeValue(forKey:b)}
        }
        post(mouse)
    case "release":
        for k in Array(pressed) { input(Event(t:"key",code:k,down:false)) }
        for b in Array(buttons) { input(Event(t:"button",b:b,down:false)) }
        lastPoint=nil
        lastClick.time = -1
    default:break
    }
}
func emit(_ sb: CMSampleBuffer) {
    guard let desc = sb.formatDescription, let bb = sb.dataBuffer else { return }
    let base = rateFeedback ? 12 : timedFrames ? 8 : 4
    let headerSize = base + (frameTimes == nil ? 0 : 8)
    let timing = frameTimes?.finish(sb.presentationTimeStamp)
    let bytes=CMBlockBufferGetDataLength(bb)
    guard bytes > 4, bytes <= 16 << 20 else {return}
    var frame=Data(capacity:bytes+headerSize+128)
    frame.count=headerSize
    let start:[UInt8] = [0,0,0,1]
    let atts = CMSampleBufferGetSampleAttachmentsArray(sb, createIfNecessary:false) as? [[CFString:Any]]
    if atts?.first?[kCMSampleAttachmentKey_NotSync] as? Bool != true {
        for i in 0..<2 {
            var block:UnsafePointer<UInt8>?; var n = 0
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(desc,parameterSetIndex:i,parameterSetPointerOut:&block,parameterSetSizeOut:&n,parameterSetCountOut:nil,nalUnitHeaderLengthOut:nil) == noErr, let block=block {
                frame.append(contentsOf:start); frame.append(block,count:n)
            }
        }
    }
    guard appendAVC(bb,to:&frame) else {return}
    guard frame.count>headerSize else {return}
    let size=UInt32(frame.count-headerSize).bigEndian
    let pts=CMTimeConvertScale(sb.presentationTimeStamp,timescale:90000,method:.roundHalfAwayFromZero)
    frame.withUnsafeMutableBytes { (ptr:UnsafeMutableRawBufferPointer) in
        ptr.storeBytes(of:size,as:UInt32.self)
        if timedFrames {ptr.storeBytes(of:UInt32(truncatingIfNeeded:pts.value).bigEndian,toByteOffset:4,as:UInt32.self)}
        if rateFeedback {
            // The low word remains the acknowledged bitrate. Only a helper
            // launched with --adaptive-size advertises in-stream resizing.
            let info = bitrateState.feedback(UInt32(CMVideoFormatDescriptionGetDimensions(desc).height))
            ptr.storeBytes(of:info.bigEndian,toByteOffset:8,as:UInt32.self)
        }
        if let (age,work)=timing {
            ptr.storeBytes(of:age.bigEndian,toByteOffset:base,as:UInt32.self)
            ptr.storeBytes(of:work.bigEndian,toByteOffset:base+4,as:UInt32.self)
        }
    }
    FileHandle.standardOutput.write(frame)
}
// CoreMedia's total length can span multiple allocations. Only read a
// pointer through its contiguous range. Convert the length words in the
// destination, leaving the VideoToolbox sample unchanged.
func appendAVC(_ bb:CMBlockBuffer, to frame:inout Data) -> Bool {
    let n=CMBlockBufferGetDataLength(bb)
    guard n > 4, n <= 16 << 20 else {return false}
    let base=frame.count
    var span=0
    var data:UnsafeMutablePointer<Int8>?
    if CMBlockBufferGetDataPointer(bb,atOffset:0,lengthAtOffsetOut:&span,totalLengthOut:nil,dataPointerOut:&data)==noErr,
       let data=data, span >= n {
        let raw=UnsafeRawPointer(data)
        if Int(UInt32(bigEndian:raw.loadUnaligned(as:UInt32.self))) == n-4 {
            frame.append(contentsOf:[0,0,0,1])
            frame.append(raw.advanced(by:4).assumingMemoryBound(to:UInt8.self),count:n-4)
            return true
        }
        frame.append(raw.assumingMemoryBound(to:UInt8.self),count:n)
    } else {
        frame.count=base+n
        let copied=frame.withUnsafeMutableBytes { (p:UnsafeMutableRawBufferPointer) in
            CMBlockBufferCopyDataBytes(bb,atOffset:0,dataLength:n,destination:p.baseAddress!.advanced(by:base))
        }
        guard copied == noErr else {return false}
    }
    return frame.withUnsafeMutableBytes { (raw:UnsafeMutableRawBufferPointer) -> Bool in
        var off=base
        while off+4 <= raw.count {
            let length=Int(UInt32(bigEndian:raw.loadUnaligned(fromByteOffset:off,as:UInt32.self)))
            guard length > 0, length <= raw.count-off-4 else {return false}
            raw.storeBytes(of:UInt32(1).bigEndian,toByteOffset:off,as:UInt32.self)
            off += 4+length
        }
        return off==raw.count
    }
}
// The callback runs on a VideoToolbox queue. Publish only a rate actually
// accepted by the active encoder, and never queue another encoded picture.
let rateFeedback = timedFrames && CommandLine.arguments.contains("--rate-feedback")
// Match on PTS, but measure both intervals with a single monotonic clock.
// Display metadata can be missing or refer to a future scanout.
// A replay, dropped sample or unknown clock never counts as fresh work.
final class NativeFrameTimes {
    private let lock=NSLock()
    private var samples:[Int64:(UInt32,UInt64)]=[:]
    private func key(_ pts:CMTime) -> Int64 {
        CMTimeConvertScale(pts,timescale:90000,method:.roundHalfAwayFromZero).value
    }
    func begin(_ pts:CMTime,received:UInt64) {
        let now=DispatchTime.now().uptimeNanoseconds
        guard received>0, received<=now, now-received<=2_000_000_000 else {return}
        lock.lock();defer {lock.unlock()}
        if samples.count>=32 {samples.removeAll(keepingCapacity:true)}
        samples[key(pts)]=(UInt32((now-received)/1000),now)
    }
    func finish(_ pts:CMTime) -> (UInt32,UInt32) {
        let now=DispatchTime.now().uptimeNanoseconds
        lock.lock();defer {lock.unlock()}
        guard let (age,start)=samples.removeValue(forKey:key(pts)), now>start,
              now-start<=2_000_000_000 else {return (0,0)}
        return (age,UInt32((now-start)/1000))
    }
}
let frameTimes = timedFrames && CommandLine.arguments.contains("--frame-timing") ? NativeFrameTimes() : nil
let adaptiveSize = rateFeedback && CommandLine.arguments.contains("--adaptive-size")
let steadyDetail = adaptiveSize && CommandLine.arguments.contains("--steady-detail")
final class BitrateState {
    private let lock = NSLock()
    private var applied: Int = 0
    private var resizeAvailable = adaptiveSize
    func read() -> Int {lock.lock();defer {lock.unlock()};return applied}
    func feedback(_ height:UInt32) -> UInt32 {
        lock.lock();defer {lock.unlock()}
        return (resizeAvailable ? height << 16 : 0) | UInt32(applied)
    }
    func reset(disableResize:Bool=false) {
        lock.lock();applied=0
        if disableResize {resizeAvailable=false}
        lock.unlock()
    }
    func change(_ session:VTCompressionSession, _ mbps:Int, limit:Int) {
        guard rateFeedback, mbps>=2, mbps<=limit, mbps != read() else {return}
        let key = kVTCompressionPropertyKey_AverageBitRate
        let value = mbps * 1_000_000
        guard VTSessionSetProperty(session,key:key,value:value as CFTypeRef) == noErr else {return}
        // VTSessionCopyProperty exposes an untyped pointer with +1 ownership.
        var result: Unmanaged<CFTypeRef>?
        let status=withUnsafeMutablePointer(to:&result) {
            VTSessionCopyProperty(session,key:key,allocator:nil,valueOut:UnsafeMutableRawPointer($0))
        }
        guard status==noErr, (result?.takeRetainedValue() as? NSNumber)?.intValue == value else {return}
        lock.lock();applied=mbps;lock.unlock()
    }
}
let bitrateState=BitrateState()
// A last isolated desktop change must not depend on the next mouse event
// or on the idle heartbeat to advance the receiver. Only real content can
// arm the one extra inter frame. Replays never arm further fast replays.
struct RefreshCadence {
    let interactive: Bool
    let tailDelay: Double
    private(set) var warmup = 3
    private(set) var tailPending = false
    init(interactive: Bool, fps: Int) {
        self.interactive = interactive
        tailDelay = max(0.038, 2.1 / Double(max(1,fps)))
    }
    mutating func sent(content: Bool) {
        warmup = max(0,warmup-1)
        tailPending = interactive && content
    }
    func delay(forceKey: Bool) -> Double {
        if forceKey {return 0.025}
        if warmup > 0 {return 0.030}
        return tailPending ? tailDelay : 0.900
    }
}
final class Capture: NSObject, SCStreamOutput, SCStreamDelegate {
    var session:VTCompressionSession?
    var stream:SCStream?
    let queue=DispatchQueue(label:"remote.frames",qos:.userInteractive)
    // The capture callback may arrive while VideoToolbox is changing rate
    // or waiting for a surface. Keep just the most recent *raw* frame. Never
    // discard a predictive frame after H.264 encoding.
    private let sourceQueue=DispatchQueue(label:"remote.capture",qos:.userInteractive)
    private let pendingLock=NSLock()
    private var pending:(CVPixelBuffer,CMTime,UInt64)?
    private func drainLatest() {
        pendingLock.lock()
        let frame=pending
        pending=nil
        pendingLock.unlock()
        if let (buffer,pts,received)=frame {
            lastBuffer=buffer
            encode(buffer,pts,content:true,received:received)
        }
    }
    // Large IDRs on an otherwise static desktop can fill the Wi-Fi queue.
    // RTCP recovery still requests an immediate fresh frame independently.
    private let keySeconds = interactiveRTC ? 3 : 1
    var lastIDR = -10.0
    var forceKey = false
    private var lastBuffer: CVPixelBuffer?
    private var encodedAt = -1.0
    private var lastTimestamp = CMTime.invalid
    private var heartbeat: DispatchSourceTimer?
    private var cadence = RefreshCadence(interactive:false,fps:60)
    func requestRate(_ rate:Int) {
        queue.async {
            if self.applyRate(rate) {
                self.forceKey=true
                self.keepAlive()
            }
        }
    }
    private func armRefresh(_ delay:Double) {
        // Re-arm one existing timer. An active desktop keeps moving the
        // deadline forward without creating work items or retaining frames.
        heartbeat?.schedule(deadline:.now()+max(0,delay),leeway:.milliseconds(delay>0.1 ? 8 : 2))
    }
    // A desktop can stay entirely still when the pointer is rendered locally.
    // Refresh the decoder on startup, when it asks for an IDR, and at low rate
    // during idle. Retain just one surface; never queue unbounded old frames.
    private func keepAlive() {
        guard let buffer=lastBuffer, lastTimestamp.isValid else {return}
        pendingLock.lock()
        let fresh=pending != nil
        pendingLock.unlock()
        if fresh {return}
        let age=ProcessInfo.processInfo.systemUptime-encodedAt
        let need = cadence.delay(forceKey:forceKey)
        if age < need {armRefresh(need-age);return}
        let t=lastTimestamp+CMTime(seconds:age,preferredTimescale:90000)
        encode(buffer,t,content:false)
    }
    func requestKey() {
        queue.async {
            self.forceKey=true
            self.keepAlive()
        }
    }
    private var sourceWidth=0, sourceHeight=0, sourceFPS=0, outputHeight=0, rateLimit=0
    private var canResize=true
    private var rollback:(session:VTCompressionSession,height:Int)?
    func encoder(_ width:Int, _ height:Int, _ fps:Int, _ mbps:Int) {
        sourceWidth=width;sourceHeight=height;sourceFPS=fps;rateLimit=mbps;outputHeight=height
        guard let first=makeEncoder(width,height,fps,mbps) else {err("VideoToolbox 初始化失败");exit(2)}
        session=first
        bitrateState.change(first,mbps,limit:mbps)
    }
    private func makeEncoder(_ width:Int, _ height:Int, _ fps:Int, _ mbps:Int) -> VTCompressionSession? {
        var session:VTCompressionSession?
        let spec = [kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder:true,
                    kVTVideoEncoderSpecification_EnableLowLatencyRateControl:true] as CFDictionary
        guard VTCompressionSessionCreate(allocator:nil,width:Int32(width),height:Int32(height),codecType:kCMVideoCodecType_H264,
              encoderSpecification:spec,imageBufferAttributes:nil,compressedDataAllocator:nil,
              outputCallback:{ _,_,s,_,sb in if s==noErr, let sb=sb { emit(sb) } },refcon:nil,compressionSessionOut:&session)==noErr,
              session != nil else {return nil}
        let settings:[CFString:Any] = [kVTCompressionPropertyKey_RealTime:true,kVTCompressionPropertyKey_AllowFrameReordering:false,
            kVTCompressionPropertyKey_ProfileLevel:kVTProfileLevel_H264_High_AutoLevel,
            kVTCompressionPropertyKey_ExpectedFrameRate:fps,kVTCompressionPropertyKey_AverageBitRate:mbps*1000000,
            kVTCompressionPropertyKey_MaxKeyFrameInterval:fps*keySeconds,
            kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration:Double(keySeconds)]
        for (key,value) in settings { let s=VTSessionSetProperty(session!,key:key,value:value as CFTypeRef); if s != 0 {err("\(key) \(s)")} }
        // In the 60 Hz motion test the default controller drops every other
        // frame at 720p / 2 Mb/s. This is a ceiling, not a fixed QP. At
        // normal bitrates the encoder remains free to use a lower value.
        if steadyDetail && fps >= 60 {
            let status=VTSessionSetProperty(session!,key:kVTCompressionPropertyKey_MaxAllowedFrameQP,
                                            value:46 as CFNumber)
            if status != noErr { err("Frame QP limit unsupported: \(status)") }
        }
        guard VTCompressionSessionPrepareToEncodeFrames(session!)==noErr else {
            VTCompressionSessionInvalidate(session!)
            return nil
        }
        return session
    }
    // Serialized with frame submission. Keep capture, the input
    // channel and the RTP clock alive. VT scales the original NV12 surface.
    // Prepare the replacement first, drain callbacks before changing the
    // header, and retain the working encoder if hardware is unavailable.
    @discardableResult func applyRate(_ rate:Int) -> Bool {
        guard let old=session, rollback==nil, rateFeedback, rate>=2, rate<=rateLimit else {return false}
        var height=sourceHeight
        // One safety step for sustained congestion, with no repeated
        // 540/720/1080 rescaling of text as the available bitrate fluctuates.
        if steadyDetail { height=rate<=3 ? min(outputHeight,720) : outputHeight }
        else if rate<=2 {height=min(height,540)}
        else if rate<=3 || (outputHeight<sourceHeight && rate<6) {height=min(height,720)}
        if adaptiveSize && canResize && outputHeight != height {
            let width = max(2,(sourceWidth*height/sourceHeight) & ~1)
            if let next=makeEncoder(width,height,sourceFPS,rate) {
                VTCompressionSessionCompleteFrames(old,untilPresentationTimeStamp:.invalid)
                bitrateState.reset()
                bitrateState.change(next,rate,limit:rateLimit)
                if bitrateState.read()==rate {
                    rollback=(old,outputHeight)
                    session=next;outputHeight=height
                    return true
                }
                VTCompressionSessionInvalidate(next)
            }
            canResize=false
            bitrateState.reset(disableResize:true)
        }
        bitrateState.change(old,rate,limit:rateLimit)
        return false
    }
    // A successfully prepared encoder may still reject the source surface.
    // Retain only the drained former session, and only until first submission.
    func submit(_ buffer:CVPixelBuffer, _ t:CMTime, _ opts:CFDictionary?) {
        func writeFrame(_ dst:VTCompressionSession, _ options:CFDictionary?) -> OSStatus {
            VTCompressionSessionEncodeFrame(dst,imageBuffer:buffer,presentationTimeStamp:t,duration:.invalid,
                frameProperties:options,sourceFrameRefcon:nil,infoFlagsOut:nil)
        }
        let status=writeFrame(session!,opts)
        guard let old=rollback else {check(status,"Encode");return}
        rollback=nil
        if status==noErr {
            VTCompressionSessionInvalidate(old.session)
            return
        }
        VTCompressionSessionInvalidate(session!)
        let rate=bitrateState.read()
        session=old.session;outputHeight=old.height;canResize=false
        bitrateState.reset(disableResize:true)
        bitrateState.change(old.session,rate,limit:rateLimit)
        let key=[kVTEncodeFrameOptionKey_ForceKeyFrame:true] as CFDictionary
        check(writeFrame(old.session,key),"Restore encoder")
    }
    func start(_ h:Int,_ fps:Int,_ mbps:Int) async throws {
        let list=try await SCShareableContent.excludingDesktopWindows(false,onScreenWindowsOnly:true)
        guard let display=list.displays.first(where:{$0.displayID==mainID}) else {err("所选显示器已断开");exit(1)}
        let filter=SCContentFilter(display:display,excludingWindows:[])
        let config=SCStreamConfiguration()
        let mode=CGDisplayCopyDisplayMode(mainID)
        let height=min(h,mode?.pixelHeight ?? display.height) & ~1
        let width=Int(Double(height)*bounds.width/bounds.height) & ~1
        config.width=width; config.height=height
        config.queueDepth=3; config.showsCursor=includePointer
        config.pixelFormat=kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
        // Only use compositor timing when the physical display already caps
        // the requested rate. Keep the explicit cap on unknown/fast displays.
        let hz = mode?.refreshRate ?? 0
        config.minimumFrameInterval = interactiveRTC && hz > 0 && hz <= Double(fps)
            ? .zero : CMTime(value:1,timescale:Int32(fps))
        encoder(width,height,fps,mbps)
        cadence=RefreshCadence(interactive:interactiveRTC,fps:fps)
        let timer=DispatchSource.makeTimerSource(queue:queue)
        timer.schedule(deadline:.distantFuture)
        timer.setEventHandler { [weak self] in self?.keepAlive() }
        self.heartbeat=timer
        timer.resume()
        stream=SCStream(filter:filter,configuration:config,delegate:self)
        try stream!.addStreamOutput(self,type:.screen,sampleHandlerQueue:interactiveRTC ? sourceQueue : queue)
        try await stream!.startCapture()
    }
    func stream(_ stream:SCStream,didStopWithError error:Error){err(error.localizedDescription);exit(1)}
    func stream(_ stream:SCStream,didOutputSampleBuffer sb:CMSampleBuffer,of type:SCStreamOutputType) {
        let received=DispatchTime.now().uptimeNanoseconds
        guard let buffer=sb.imageBuffer, sb.isValid,
          let info=(CMSampleBufferGetSampleAttachmentsArray(sb,createIfNecessary:false) as? [[SCStreamFrameInfo:Any]])?.first,
          (info[.status] as? Int)==SCFrameStatus.complete.rawValue else {return}
        let pts=sb.presentationTimeStamp
        guard pts.isValid else {return}
        if interactiveRTC {
            pendingLock.lock()
            let schedule=pending == nil
            pending=(buffer,pts,received)
            pendingLock.unlock()
            if schedule {queue.async { [weak self] in self?.drainLatest() }}
        } else {
            lastBuffer=buffer
            encode(buffer,pts,content:true,received:received)
        }
    }
    private func encode(_ buffer:CVPixelBuffer,_ timestamp:CMTime,content:Bool,received:UInt64=0) {
        guard timestamp.isValid else {return}
        let t=lastTimestamp.isValid && timestamp<=lastTimestamp ? lastTimestamp+CMTime(value:1,timescale:90000) : timestamp
        lastTimestamp=t
        encodedAt=ProcessInfo.processInfo.systemUptime
        cadence.sent(content:content)
        let key = forceKey || t.seconds-lastIDR >= Double(keySeconds)
        if key {lastIDR=t.seconds;forceKey=false}
        let opts = key ? [kVTEncodeFrameOptionKey_ForceKeyFrame:true] as CFDictionary : nil
        if content {frameTimes?.begin(t,received:received)}
        submit(buffer,t,opts)
        armRefresh(cadence.delay(forceKey:false))
    }
}
// A dedicated pipe lets the receiving display move its pointer even while
// ScreenCaptureKit has no new video frames. Never send global coordinates.
final class PanelPointer {
    private let timer = DispatchSource.makeTimerSource(queue:DispatchQueue(label:"remote.pointer",qos:.userInteractive))
    private var previous:UInt64?
    private var changedAt = 0.0
    private var sentAt = 0.0
    private var slow = false
    private func read() -> UInt64 {
        guard CGDisplayIsActive(mainID) != 0, CGDisplayBounds(mainID) == bounds,
              let pt=CGEvent(source:nil)?.location, bounds.contains(pt) else {return 0}
        func unit(_ v:CGFloat,_ size:CGFloat) -> UInt64 {
            UInt64(min(65535,max(0,(v*65535/max(1,size-1)).rounded())))
        }
        return 1<<32 | unit(pt.x-bounds.minX,bounds.width)<<16 | unit(pt.y-bounds.minY,bounds.height)
    }
    private func sample() {
        let now=ProcessInfo.processInfo.systemUptime, v=read()
        if previous != v { changedAt=now }
        let idle=now-changedAt>0.6
        if idle != slow {
            slow=idle
            timer.schedule(deadline:.now() + .milliseconds(idle ? 8 : 4),repeating:.milliseconds(idle ? 8 : 4),leeway:.milliseconds(1))
        }
        if previous==v && (v==0 || now-sentAt<0.5) {return}
        var be=v.bigEndian
        let written=withUnsafeBytes(of:&be){ p in Darwin.write(3,p.baseAddress!.advanced(by:3),5) }
        if written==5 {previous=v;sentAt=now}
        else if errno != EINTR && errno != EAGAIN {timer.cancel()}
    }
    func start() {
        _ = fcntl(3,F_SETFL,O_NONBLOCK)
        timer.schedule(deadline:.now(),repeating:.milliseconds(4),leeway:.milliseconds(1))
        timer.setEventHandler { [weak self] in self?.sample() }
        timer.resume()
    }
}
let panelPointer = separatePointer ? PanelPointer() : nil
let args=CommandLine.arguments
let mode = args.dropFirst().first ?? ""
if mode=="--probe" {
    let display = CGDisplayCopyDisplayMode(mainID)
    var screens=[CGDirectDisplayID](repeating:0,count:16)
    var count:UInt32=0
    CGGetActiveDisplayList(UInt32(screens.count),&screens,&count)
    var panels=[[String:Any]]()
    for id in screens.prefix(Int(count)) {
        let b=CGDisplayBounds(id), m=CGDisplayCopyDisplayMode(id)
        if b.isEmpty || (id != mainID && CGDisplayIsInMirrorSet(id) != 0) { continue }
        panels.append(["ID":String(id),"Width":m?.pixelWidth ?? Int(b.width),"Height":m?.pixelHeight ?? Int(b.height),
            "Hz":Int(m?.refreshRate ?? 0),"Left":Int(b.minX),"Top":Int(b.minY),"Primary":id==mainID,
            "PointWidth":Int(b.width),"PointHeight":Int(b.height)])
    }
    let fallback = CGDisplayModelNumber(mainID) == 0x76697274 && CGDisplayVendorNumber(mainID) == 0x756e6b6e
    let state:[String:Any]=["Panels":panels,"Headless":fallback,"screen":CGPreflightScreenCaptureAccess(),"input":AXIsProcessTrusted(),
        "width":display?.pixelWidth ?? Int(bounds.width),"height":display?.pixelHeight ?? Int(bounds.height),
        "hz":Int(display?.refreshRate ?? 0)]
    FileHandle.standardOutput.write(try! JSONSerialization.data(withJSONObject:state)); exit(0)
}
if mode=="--test" {
    let c=Capture(); c.encoder(1920,1080,60,12)
    var image:CVPixelBuffer?
    check(CVPixelBufferCreate(nil,1920,1080,kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,[kCVPixelBufferIOSurfacePropertiesKey:[:]] as CFDictionary,&image),"Create buffer")
    for n in 0..<120 {check(VTCompressionSessionEncodeFrame(c.session!,imageBuffer:image!,presentationTimeStamp:CMTime(value:Int64(n),timescale:60),duration:.invalid,frameProperties:nil,sourceFrameRefcon:nil,infoFlagsOut:nil),"Test")}
    VTCompressionSessionCompleteFrames(c.session!,untilPresentationTimeStamp:.invalid);exit(0)
}
if mode=="--stream" {
    let c=Capture()
    panelPointer?.start()
    Task {
        do {try await c.start(Int(args[2])!,Int(args[3])!,Int(args[4])!)}
        catch {err(error.localizedDescription);exit(1)}
    }
    DispatchQueue.global(qos:.userInteractive).async {
        let decoder=JSONDecoder()
        while let line=readLine() {
            if let e=try? decoder.decode(Event.self,from:Data(line.utf8)) {
                if e.t=="idr" { c.requestKey() }
                else if e.t=="rate", let rate=e.rate { c.requestRate(rate) }
                else {input(e)}
            }
        }
        input(Event(t:"release"));exit(0)
    }
    dispatchMain()
}
final class App: NSObject, NSApplicationDelegate, WKScriptMessageHandler {
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        let url=message.frameInfo.request.url
        guard message.frameInfo.isMainFrame,url?.scheme=="http",url?.host=="127.0.0.1",
              url?.port==9462,url?.path=="/",url?.user==nil,url?.password==nil else {return}
        if message.name=="permissions" {authorize();return}
        if message.name=="keywake", let name=message.body as? String,
           name.range(of:"^[a-zA-Z][a-zA-Z0-9_]{1,28}[bB][oO][tT]\\z",options:.regularExpression) != nil,
           let link=URL(string:"https://t.me/"+name) {NSWorkspace.shared.open(link)}
    }
    var item:NSStatusItem!
    var win:NSWindow?
    var server:Process?
    var preflight:Timer?
    var lastStatus = ""
    let checkLabel=NSTextField(labelWithString:"正在检查系统授权…")
    var preflightWindow: NSWindow?
    var checking=false
    // The signed candidate can obtain consent in its own GUI session without
    // binding the service ports or disturbing an older, running version.
    func upgrade() {
        if mode=="--check-access" {
            storeStatus(CGPreflightScreenCaptureAccess(), AXIsProcessTrusted())
            NSApp.terminate(nil)
            return
        }
        let w=NSWindow(contentRect:NSRect(x:0,y:0,width:460,height:238),styleMask:[.titled,.closable],backing:.buffered,defer:false)
        w.title="Olanvia UU · 低延迟更新"
        w.isReleasedWhenClosed=false
        let title=NSTextField(labelWithString:"允许 Mac 接受远程控制")
        title.font = .systemFont(ofSize:21,weight:.semibold)
        title.frame=NSRect(x:26,y:182,width:415,height:31)
        let text=NSTextField(wrappingLabelWithString:"新版本使用本机开发签名。请在“隐私与安全”里允许下方两项权限。旧版会继续运行，直到新版本准备就绪。")
        text.textColor = .secondaryLabelColor
        text.frame=NSRect(x:26,y:117,width:406,height:56)
        checkLabel.font = .systemFont(ofSize:13,weight:.medium)
        checkLabel.frame=NSRect(x:26,y:85,width:410,height:25)
        for v in [title,text,checkLabel] {w.contentView?.addSubview(v)}
        let screen=NSButton(title:"录屏与系统录音",target:self,action:#selector(screenAsk))
        let controls=NSButton(title:"设备控制和数据访问",target:self,action:#selector(inputAsk))
        screen.frame=NSRect(x:20,y:29,width:189,height:35)
        controls.frame=NSRect(x:212,y:29,width:228,height:35)
        w.contentView?.addSubview(screen);w.contentView?.addSubview(controls)
        preflightWindow=w
        w.center(); NSApp.activate(ignoringOtherApps:true);w.makeKeyAndOrderFront(nil)
        NotificationCenter.default.addObserver(forName:NSWindow.willCloseNotification,object:w,queue:.main){_ in NSApp.terminate(nil)}
        preflight=Timer.scheduledTimer(withTimeInterval:2,repeats:true){[weak self] _ in self?.probeStatus()}
        probeStatus()
    }
    func storeStatus(_ screen:Bool, _ inputOK:Bool) {
        let status = (screen ? "1":"0") + (inputOK ? "1":"0")
        if status == lastStatus {return}
        lastStatus=status
        let target=FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Caches/OlanviaBuild/permissions-v2.txt")
        try? status.write(to:target, atomically:true,encoding:.utf8)
        checkLabel.stringValue="录屏  " + (screen ? "已允许" : "等待授权") + "       ·       键鼠控制  " + (inputOK ? "已允许" : "等待授权")
    }
    func probeStatus(){
        if checking {return}
        checking=true
        let child=Process(),output=Pipe()
        child.executableURL=Bundle.main.executableURL
        child.arguments=["--probe"];child.standardOutput=output
        child.terminationHandler={ [weak self] _ in
            let bytes=output.fileHandleForReading.readDataToEndOfFile()
            DispatchQueue.main.async {
                self?.checking=false
                guard let d=try? JSONSerialization.jsonObject(with:bytes) as? [String:Any],
                      let sc=d["screen"] as? Bool, let ax=d["input"] as? Bool else {return}
                self?.storeStatus(sc,ax)
                if sc && ax {self?.preflight?.invalidate(); DispatchQueue.main.asyncAfter(deadline:.now()+0.8){NSApp.terminate(nil)}}
            }
        }
        do {try child.run()} catch {checking=false}
    }
    @objc func screenAsk() {
        if !CGPreflightScreenCaptureAccess(){_ = CGRequestScreenCaptureAccess()}
        if !CGPreflightScreenCaptureAccess(),let u=URL(string:"x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"){NSWorkspace.shared.open(u)}
    }
    @objc func inputAsk() {
        let options=[kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String:true] as CFDictionary
        if !AXIsProcessTrustedWithOptions(options),let u=URL(string:"x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"){NSWorkspace.shared.open(u)}
    }
    func applicationDidFinishLaunching(_ notification:Notification) {
        let staged=Bundle.main.bundleURL.deletingLastPathComponent().path.hasSuffix("/OlanviaBuild/staged")
        if mode == "--authorize-update" || mode=="--check-access" || (mode.isEmpty && staged) { upgrade();return }
        item=NSStatusBar.system.statusItem(withLength:NSStatusItem.squareLength)
        let statusImage=(NSApp.applicationIconImage.copy() as? NSImage)
        statusImage?.size=NSSize(width:20,height:20)
        item.button?.image=statusImage;item.button?.toolTip="Olanvia UU"
        let menu=NSMenu()
        menu.addItem(withTitle:"打开 Olanvia UU",action:#selector(show),keyEquivalent:"o").target=self
        menu.addItem(withTitle:"授权录屏和设备控制",action:#selector(authorize),keyEquivalent:"").target=self
        menu.addItem(.separator())
        menu.addItem(withTitle:"退出并停止远程",action:#selector(quit),keyEquivalent:"q").target=self
        item.menu=menu
        let p=Process(); p.executableURL=Bundle.main.url(forAuxiliaryExecutable:"OlanviaCore")
        p.terminationHandler={_ in DispatchQueue.main.async {NSApp.terminate(nil)}}
        do {try p.run();server=p} catch {err(error.localizedDescription);NSApp.terminate(nil)}
        if mode != "--background" { DispatchQueue.main.asyncAfter(deadline:.now()+0.65){self.show()} }
        if mode == "--setup" {authorize()}
        NotificationCenter.default.addObserver(forName:NSWindow.willCloseNotification,object:nil,queue:.main){ [weak self] n in
            guard let w=n.object as? NSWindow,w==self?.win else {return}
            (w.contentView as? WKWebView)?.evaluateJavaScript("if(live)disconnect()")
        }
    }
    @objc func authorize() {
        if !CGPreflightScreenCaptureAccess() {CGRequestScreenCaptureAccess()}
        let o=["AXTrustedCheckOptionPrompt":true] as CFDictionary
        _=AXIsProcessTrustedWithOptions(o)
    }
    func applicationShouldHandleReopen(_ sender:NSApplication, hasVisibleWindows flag:Bool)->Bool {
        if let w=preflightWindow {NSApp.activate(ignoringOtherApps:true);w.makeKeyAndOrderFront(nil)}
        else {show()}
        return true
    }
    @objc func show() {
        if win==nil {
            let w=NSWindow(contentRect:NSRect(x:0,y:0,width:1100,height:750),styleMask:[.titled,.closable,.miniaturizable,.resizable],backing:.buffered,defer:false)
            w.title="Olanvia UU";w.minSize=NSSize(width:420,height:500);w.center();w.isReleasedWhenClosed=false
            let config=WKWebViewConfiguration();config.mediaTypesRequiringUserActionForPlayback=[]
            config.userContentController.add(self,name:"permissions")
            config.userContentController.add(self,name:"keywake")
            let view=WKWebView(frame:w.contentView!.bounds,configuration:config)
            w.contentView=view;win=w
            view.load(URLRequest(url:URL(string:"http://127.0.0.1:9462/")!))
        }
        NSApp.activate(ignoringOtherApps:true);win?.makeKeyAndOrderFront(nil)
    }
    @objc func quit(){NSApp.terminate(nil)}
    func applicationWillTerminate(_ notification:Notification){if server?.isRunning==true {server?.terminate()}}
}
let app=NSApplication.shared
let delegate=App()
app.setActivationPolicy(.accessory);app.delegate=delegate;app.run()
