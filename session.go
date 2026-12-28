package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

type Session struct {
	ctx                            context.Context
	cancel                         context.CancelFunc
	opt                            Request
	panel                          Panel
	cross                          *Panel // negotiated adjacent desktop, never a client-provided rectangle
	cursorEvents                   chan panelPoint
	remoteCursor                   chan panelPoint // optional local forwarding to a display-only viewer
	id, ticket                     string
	once                           sync.Once
	started                        atomic.Bool
	encoder                        atomic.Value
	last                           atomic.Int64
	inMu                           sync.Mutex
	control                        func(Event)
	inputDone                      <-chan struct{} // Windows releases held input before a new controller can enter
	motion                         inputOrder
	heldAt                         time.Time // protected by inMu, refreshed by the ordered channel
	playout                        atomic.Bool
	cursorLink                     atomic.Pointer[webrtc.DataChannel]
	timing                         *frameTiming
	route                          atomic.Value // diagnostic enum only, never a peer address
	pli, nack                      atomic.Uint64
	rate                           atomic.Int32 // last rate applied by this session's encoder, Mbps
	videoHeight                    atomic.Int32 // confirmed by a size-adaptive encoder, zero on older helpers
	estimator                      atomic.Pointer[gcc.SendSideBWE]
	resumeAt                       atomic.Pointer[time.Time]
	lastPicture                    atomic.Uint64
	retired                        atomic.Pointer[repairBoundary]
	omittedRepairs                 atomic.Uint64
	lastRate                       time.Time // guarded by inMu
	lastRaisedTo                   int       // inMu, zero after a decrease
	lastIDR                        time.Time
	encodeUS, queuedUS, superseded atomic.Uint32
}
type Event struct {
	T         string  `json:"t"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	B         int     `json:"b"`
	DX        float64 `json:"dx"`
	DY        float64 `json:"dy"`
	Code      string  `json:"code"`
	Text      string  `json:"text"`
	Down      bool    `json:"down"`
	Seq       uint32  `json:"seq,omitempty"`
	After     uint32  `json:"after,omitempty"`
	Side      bool    `json:"side,omitempty"`
	Rate      int     `json:"rate,omitempty"`
	InputID   uint32  `json:"inputID,omitempty"`
	Modifiers uint8   `json:"mods,omitempty"`
	receipt   *inputReceipt
	urgent    bool // only set by the local RTCP reader
	delivered int  // recent transport feedback, never accepted from a client command
}

// A receipt confirms OS submission only. Never echo or log the key, the
// text, the active window or the contents of another application.
type inputReceipt struct {
	id    uint32
	reply func([]byte)
}

func (e Event) confirm(ok bool) {
	if e.receipt == nil {
		return
	}
	b, _ := json.Marshal(struct {
		T  string `json:"t"`
		ID uint32 `json:"inputID"`
		OK bool   `json:"ok"`
	}{"input", e.receipt.id, ok})
	e.receipt.reply(b)
}

func (s *Session) getEncoder() string      { v, _ := s.encoder.Load().(string); return v }
func (s *Session) setInput(fn func(Event)) { s.inMu.Lock(); defer s.inMu.Unlock(); s.control = fn }
func (s *Session) push(e Event) {
	s.inMu.Lock()
	if s.ctx.Err() != nil || s.opt.View && e.T != "idr" && e.T != "rate" {
		s.inMu.Unlock()
		return
	}
	if s.control == nil {
		s.inMu.Unlock()
		e.confirm(false)
		return
	}
	defer s.inMu.Unlock()
	// Media feedback is scoped to this one stream, including a view-only one.
	// Never forward any input fields supplied alongside a feedback command.
	if e.T == "rate" {
		current := int(s.rate.Load())
		interval := time.Second
		if e.urgent && (s.videoHeight.Load() > 0 || me.ID == "win") && e.Rate < current {
			interval = recoveryInterval(current, s.estimatedBPS(), e.delivered, s.lastRaisedTo, me.ID == "win")
		}
		if !s.opt.Adaptive || s.opt.Transport != "rtc" || current == 0 ||
			e.Rate < 2 || e.Rate > s.opt.Rate || time.Since(s.lastRate) < interval {
			return
		}
		s.lastRate = time.Now()
		s.lastRaisedTo = 0
		if e.Rate > current {
			s.lastRaisedTo = e.Rate
		}
		if e.urgent && e.Rate < current {
			s.beginRecovery()
		}
		s.control(Event{T: "rate", Rate: e.Rate})
		return
	}
	if e.T == "idr" {
		if time.Since(s.lastIDR) < 120*time.Millisecond {
			return
		}
		s.lastIDR = time.Now()
		s.control(Event{T: "idr"})
		return
	}
	s.motion.deliver(e, s.deliverInput)
}

// A missing key-up must not leave the host keyboard or a drag held until
// the full session times out. Only release this stream's own injected state.
// Never let unordered motion or encoder feedback extend a modifier hold.
func (s *Session) deliverInput(e Event) {
	switch e.T {
	case "key", "button":
		if e.Down {
			s.heldAt = time.Now()
		}
	case "release":
		s.heldAt = time.Time{}
	}
	s.control(e)
}

const inputSilenceLimit = 3500 * time.Millisecond

func (s *Session) releaseSilentInput(now time.Time, disconnected bool) {
	if s.opt.View {
		return
	}
	s.inMu.Lock()
	defer s.inMu.Unlock()
	if s.ctx.Err() == nil && s.control != nil && !s.heldAt.IsZero() &&
		(disconnected || now.Sub(s.heldAt) >= inputSilenceLimit) {
		s.motion.future = Event{}
		s.deliverInput(Event{T: "release"})
	}
}
func (s *Session) close() {
	s.once.Do(func() {
		s.inMu.Lock()
		if s.control != nil && s.inputDone == nil {
			s.control(Event{T: "release"})
		}
		s.cancel()
		done := s.inputDone
		s.inMu.Unlock()
		if done != nil {
			<-done
		}
		state.Lock()
		if s.panel.Primary {
			state.lastPrimaryEnd = time.Now()
		} else {
			state.lastExtraEnd = time.Now()
		}
		delete(state.active, s.id)
		state.Unlock()
		log.Printf("session closed %s", s.opt.Transport)
	})
}
func (s *Session) receive(b []byte, reply func([]byte)) {
	s.receiveChannel(b, reply, true)
}
func (s *Session) receiveChannel(b []byte, reply func([]byte), ordered bool) {
	if len(b) > 8192 {
		return
	}
	var e Event
	if len(b) == moveSize && (b[0] == moveTag || b[0] == sideMoveTag) && s.opt.InputVersion == 1 {
		e = unpackMove(b)
		if e.Seq == 0 {
			return
		}
	} else {
		// json.Unmarshal makes its destination escape. Keep that allocation
		// out of the high-rate binary motion path.
		var decoded Event
		if json.Unmarshal(b, &decoded) != nil {
			return
		}
		e = decoded
	}
	if !ordered && e.T != "move" {
		return
	}
	if e.Side && (s.cross == nil || s.opt.View || e.Seq == 0 ||
		(e.T != "move" && e.T != "button")) {
		return
	}
	s.last.Store(time.Now().Unix())
	if e.T == "ping" {
		if s.timing != nil {
			b = s.timing.ping(b, time.Now())
		}
		reply(b)
		if !s.opt.View {
			s.inMu.Lock()
			if !s.heldAt.IsZero() {
				s.heldAt = time.Now()
			}
			s.inMu.Unlock()
		}
		return
	}
	if e.T == "bye" {
		go s.close()
		return
	}
	switch e.T {
	case "button", "key", "text", "move", "wheel", "release", "idr", "rate":
	case "tap":
		if s.opt.Keyboard != 1 || s.opt.View || e.InputID == 0 || e.Modifiers > 15 ||
			e.Code == "" || e.Text != "" || e.Down || e.Seq != 0 {
			return
		}
	default:
		return
	}
	if e.X < 0 || e.X > 1 || e.Y < 0 || e.Y > 1 || e.B < 0 || e.B > 2 || e.DX < -4000 || e.DX > 4000 || e.DY < -4000 || e.DY > 4000 || len(e.Text) > 4096 || len(e.Code) > 30 {
		return
	}
	if (e.T == "tap" || e.T == "text") && s.opt.Keyboard == 1 && !s.opt.View && e.InputID != 0 && reply != nil {
		e.receipt = &inputReceipt{id: e.InputID, reply: reply}
	}
	s.push(e)
}

// Synchronize the display snapshot and session registration with display
// changes. Existing streams do not hold the lock while sending video.
var panelUse sync.RWMutex

// Call under state.Lock. This is a continuity check, not authentication.
// A new user-initiated session has no prior epoch. Only automatic retries
// and quality/transport changes carry the former session's epoch.
func reconnectEpochLocked(previous string) (string, bool) {
	if state.reconnectEpoch == "" {
		state.reconnectEpoch = token(12)
	}
	return state.reconnectEpoch, previous == "" || previous == state.reconnectEpoch
}

func start(q Request) Reply {
	if !panelUse.TryRLock() {
		return Reply{Error: "正在切换屏幕，请稍后重试"}
	}
	defer panelUse.RUnlock()
	if q.Transport != "rtc" && q.Transport != "ws" {
		return Reply{Error: "连接方式不支持"}
	}
	if q.Height != 720 && q.Height != 1080 && q.Height != 1440 && q.Height != 2160 || q.FPS != 30 && q.FPS != 60 && q.FPS != 90 && q.FPS != 120 && q.FPS != 144 || q.Rate < 2 || q.Rate > 100 {
		return Reply{Error: "请检查画质设置"}
	}
	d := probe()
	if !d.Screen {
		return Reply{Error: "请在被控电脑允许屏幕录制，或检查采集组件。"}
	}
	if !d.Input && !q.View {
		return Reply{Error: "请在 Mac 的「设备控制和数据访问」（旧版「辅助功能」）中允许控制，或选择仅观看。"}
	}
	var panel Panel
	for _, p := range d.Panels {
		if q.Panel == p.ID || q.Panel == "" && p.Primary {
			panel = p
			break
		}
	}
	if panel.ID == "" || panel.Width < 2 || panel.Height < 2 {
		return Reply{Error: "屏幕布局已变化，请刷新后重新选择"}
	}
	if panel.Hz > 0 {
		q.FPS = min(panel.Hz, q.FPS)
	}
	q.Height = streamHeight(panel, q.Height)
	if panel.Width*q.Height > 4096*panel.Height {
		q.Height = 4096 * panel.Height / panel.Width
	}
	q.Panel = panel.ID
	q.LocalCursor = !q.View && q.LocalCursor
	q.PanelCursor = allowPanelCursor(q, panel)
	if q.InputVersion != 1 || q.View {
		q.InputVersion = 0
	}
	if q.Keyboard != 1 || me.ID != "win" || q.View {
		q.Keyboard = 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{ctx: ctx, cancel: cancel, id: token(24), opt: q, panel: panel, ticket: token(32)}
	s.cross = adjacentPanel(d, panel, q)
	if q.PanelCursor {
		s.cursorEvents = make(chan panelPoint, 1)
		if q.View {
			s.remoteCursor = make(chan panelPoint, 1)
		}
	}
	if q.Timing && q.Transport == "rtc" {
		s.timing = &frameTiming{epoch: time.Now()}
	}
	state.Lock()
	epoch, current := reconnectEpochLocked(q.ReconnectEpoch)
	if !current {
		state.Unlock()
		cancel()
		return Reply{Ended: true, Error: "主机已结束连接，请手动重新连接"}
	}
	if !q.View {
		for _, other := range state.active {
			if !other.opt.View {
				state.Unlock()
				cancel()
				return Reply{Error: "已有设备在控制键鼠，请使用仅观看模式"}
			}
		}
	}
	if len(state.active) >= 3 || state.paused {
		state.Unlock()
		cancel()
		return Reply{Error: "设备正在使用或已暂停，稍后重试"}
	}
	state.active[s.id] = s
	state.Unlock()
	s.last.Store(time.Now().Unix())
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.releaseSilentInput(now, false)
				if now.Unix()-s.last.Load() > 16 {
					s.close()
					return
				}
			}
		}
	}()
	log.Printf("session %s %dp %dfps %dMbps, view=%v", q.Transport, q.Height, q.FPS, q.Rate, q.View)
	if q.Transport == "ws" {
		return Reply{Session: s.id, Ticket: s.ticket, LocalCursor: q.LocalCursor, InputVersion: q.InputVersion, Keyboard: q.Keyboard, ReconnectEpoch: epoch, CrossPanel: s.cross}
	}
	answer, err := s.rtc(q.SDP)
	if err != nil {
		log.Printf("rtc: %v", err)
		s.close()
		return Reply{Error: "WebRTC 协商失败"}
	}
	return Reply{Session: s.id, SDP: answer, LocalCursor: q.LocalCursor, PanelCursor: q.PanelCursor, InputVersion: q.InputVersion, Keyboard: q.Keyboard, ReconnectEpoch: epoch, CrossPanel: s.cross}
}
func (s *Session) run(send videoSink, notify func([]byte)) {
	if !s.started.CompareAndSwap(false, true) {
		return
	}
	defer s.close()
	var sent, interval atomic.Int64
	var previous time.Time
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				path, _ := s.route.Load().(string)
				stats := map[string]any{"t": "host", "encoder": s.getEncoder(), "frames": sent.Swap(0), "fps": s.opt.FPS, "height": s.opt.Height, "playout": s.playout.Load(), "cursor": s.opt.LocalCursor,
					"captureMs": interval.Swap(0), "path": path}
				if s.opt.Transport == "rtc" {
					stats["nack"] = s.nack.Load()
					stats["pli"] = s.pli.Load()
					if n := s.omittedRepairs.Load(); n > 0 {
						stats["skippedRtx"] = n
					}
					if rate := s.rate.Load(); s.opt.Adaptive && rate > 0 {
						stats["rate"] = rate
						if me.ID == "win" {
							// Native Quick Sync reports its VBR ceiling. Its
							// sustained target is half that, including after Reset.
							stats["targetKbps"] = rate * 500
						}
						if height := s.videoHeight.Load(); height > 0 {
							stats["height"] = height
							stats["resize"] = true
						}
					}
					if bps := s.estimatedBPS(); bps > 0 {
						stats["estimateKbps"] = bps / 1000
					}
				}
				if us := s.encodeUS.Swap(0); us > 0 {
					stats["encodeUs"] = us
					stats["sourceUs"] = s.queuedUS.Swap(0)
					stats["superseded"] = s.superseded.Load()
				}
				if s.timing != nil {
					s.timing.report(stats)
				}
				b, _ := json.Marshal(stats)
				notify(b)
			}
		}
	}()
	err := capture(s, func(b []byte, pts uint32) error {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		now := time.Now()
		if !s.forwardFrame(b, now) {
			return nil
		}
		if !previous.IsZero() {
			gap := now.Sub(previous).Milliseconds()
			for old := interval.Load(); gap > old && !interval.CompareAndSwap(old, gap); old = interval.Load() {
			}
		}
		previous = now
		sent.Add(1)
		err := send(b, pts)
		if err == nil && s.timing != nil {
			s.timing.picture(now, s.lastPicture.Load())
		}
		return err
	})
	if s.ctx.Err() == nil {
		log.Printf("capture ended: %v", err)
		notify([]byte(`{"t":"error","error":"采集已中断，请检查被控端权限和显示器"}`))
	}
}
func (s *Session) rtc(offer string) (string, error) {
	ip := net.ParseIP(me.IP)
	conn, e := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if e != nil {
		return "", e
	}
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: conn})
	go func() { <-s.ctx.Done(); _ = mux.Close() }()
	se := webrtc.SettingEngine{}
	configureBoundICE(&se, conn, ip)
	se.SetLite(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetICEUDPMux(mux)
	se.SetICETimeouts(6*time.Second, 12*time.Second, 2*time.Second)
	engine := &webrtc.MediaEngine{}
	if e = engine.RegisterDefaultCodecs(); e != nil {
		return "", e
	}
	if s.opt.LowDelay {
		e = engine.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverDirectionSendonly)
		if e != nil {
			return "", e
		}
	}
	api, e := s.mediaAPI(se, engine)
	if e != nil {
		return "", e
	}
	pc, e := api.NewPeerConnection(webrtc.Configuration{})
	if e != nil {
		return "", e
	}
	go func() { <-s.ctx.Done(); _ = pc.Close() }()
	track, e := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f"}, "screen", "olanvia")
	if e != nil {
		return "", e
	}
	sender, e := pc.AddTrack(track)
	if e != nil {
		return "", e
	}
	go func() {
		var losses lossWindow
		var delivery feedbackWindow
		for {
			pkts, _, err := sender.ReadRTCP()
			if err != nil {
				return
			}
			for _, p := range pkts {
				switch msg := p.(type) {
				case *rtcp.TransportLayerCC:
					if s.opt.Adaptive {
						delivery.record(time.Now(), msg)
					}
				case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
					s.pli.Add(1)
					s.push(Event{T: "idr"})
				case *rtcp.TransportLayerNack:
					s.nack.Add(1)
					s.reactToLoss(&losses, msg, &delivery)
				}
			}
		}
	}()
	pc.OnConnectionStateChange(func(c webrtc.PeerConnectionState) {
		if c == webrtc.PeerConnectionStateDisconnected {
			s.releaseSilentInput(time.Now(), true)
		}
		if c == webrtc.PeerConnectionStateFailed || c == webrtc.PeerConnectionStateClosed {
			go s.close()
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "control" && dc.Label() != "pointer" {
			return
		}
		tell := func(b []byte) { _ = dc.SendText(string(b)) }
		ordered := dc.Label() == "control"
		dc.OnMessage(func(m webrtc.DataChannelMessage) { s.receiveChannel(m.Data, tell, ordered) })
		if !ordered && s.opt.PanelCursor && !dc.Ordered() && dc.MaxRetransmits() != nil && *dc.MaxRetransmits() == 0 {
			dc.OnOpen(func() { s.cursorLink.Store(dc) })
			dc.OnClose(func() { s.cursorLink.CompareAndSwap(dc, nil) })
		}
		if dc.Label() == "control" {
			dc.OnClose(func() { go s.close() })
			dc.OnOpen(func() {
				var id uint8
				if s.opt.LowDelay {
					for _, h := range sender.GetParameters().HeaderExtensions {
						if h.URI == playoutDelayURI && h.ID > 0 && h.ID < 15 {
							id = uint8(h.ID)
							break
						}
					}
				}
				s.playout.Store(id != 0)
				if !ip.IsLoopback() {
					go watchNetworkPath(s.ctx, pc, func(path string) { s.route.Store(path) })
				}
				if s.opt.PanelCursor {
					go s.followPanelCursor(dc)
				}
				go s.run(h264Writer(s.pictureWriter(track.WriteRTP), id), tell)
			})
		}
	})
	// Only the browser initiates ICE checks. Discard peer-supplied endpoints.
	var lines []string
	for _, line := range strings.Split(offer, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "a=candidate:") && !strings.HasPrefix(line, "a=end-of-candidates") {
			lines = append(lines, line)
		}
	}
	if e = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: strings.Join(lines, "\r\n") + "\r\n"}); e != nil {
		return "", e
	}
	answer, e := pc.CreateAnswer(nil)
	if e != nil {
		return "", e
	}
	ready := webrtc.GatheringCompletePromise(pc)
	if e = pc.SetLocalDescription(answer); e != nil {
		return "", e
	}
	select {
	case <-ready:
	case <-time.After(2500 * time.Millisecond):
		return "", errors.New("ice timeout")
	}
	out := pc.LocalDescription().SDP
	if !strings.Contains(out, " "+me.IP+" ") {
		return "", errors.New("no tailnet candidate")
	}
	return out, nil
}
func socket(w http.ResponseWriter, r *http.Request) {
	state.Lock()
	var s *Session
	auth := ""
	for _, proto := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		if p := strings.TrimSpace(proto); p != "olanvia" {
			auth = p
		}
	}
	for _, candidate := range state.active {
		if eq(candidate.ticket, auth) {
			s = candidate
			break
		}
	}
	if s == nil || s.opt.Transport != "ws" || !eq(s.ticket, auth) {
		state.Unlock()
		http.Error(w, "invalid ticket", 403)
		return
	}
	s.ticket = ""
	state.Unlock()
	defer s.close()
	// Origin was validated against the two configured hosts and local app in handler.
	c, e := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"olanvia"}, InsecureSkipVerify: true})
	if e != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(8192)
	write := func(kind websocket.MessageType, b []byte) error {
		ctx, cancel := context.WithTimeout(s.ctx, 1500*time.Millisecond)
		defer cancel()
		return c.Write(ctx, kind, b)
	}
	tell := func(b []byte) { _ = write(websocket.MessageText, b) }
	go func() {
		for {
			_, data, err := c.Read(s.ctx)
			if err != nil {
				s.close()
				return
			}
			s.receive(data, tell)
		}
	}()
	s.run(func(b []byte, _ uint32) error { return write(websocket.MessageBinary, b) }, tell)
}

func stopAll() {
	state.Lock()
	// Invalidate even an in-flight retry whose old transport already closed.
	// Do this under the same lock that registers a newly created session.
	state.reconnectEpoch = ""
	var open []*Session
	for _, s := range state.active {
		open = append(open, s)
	}
	state.Unlock()
	for _, s := range open {
		s.close()
	}
}
