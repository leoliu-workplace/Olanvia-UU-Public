package main

import (
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// Keep all RTP timestamps and leave the media queue empty. Pion still
// estimates the path from transport feedback and bounds retransmissions.
// A second leaky-bucket queue here would hold obsolete desktop updates.
func (s *Session) mediaAPI(se webrtc.SettingEngine, engine *webrtc.MediaEngine) (*webrtc.API, error) {
	opts := []func(*webrtc.API){webrtc.WithSettingEngine(se), webrtc.WithMediaEngine(engine)}
	if !s.opt.Adaptive || !s.opt.LowDelay {
		return webrtc.NewAPI(opts...), nil
	}
	ir := &interceptor.Registry{}
	ceiling := s.opt.Rate * 1_000_000
	factory, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		estimator, err := gcc.NewSendSideBWE(gcc.SendSideBWEInitialBitrate(ceiling),
			gcc.SendSideBWEMinBitrate(500_000), gcc.SendSideBWEMaxBitrate(ceiling),
			gcc.SendSideBWEPacer(gcc.NewNoOpPacer()))
		if err != nil {
			return nil, err
		}
		s.estimator.Store(estimator)
		return estimator, nil
	})
	if err != nil {
		return nil, err
	}
	ir.Add(factory)
	if err = webrtc.ConfigureTWCCHeaderExtensionSender(engine, ir); err != nil {
		return nil, err
	}
	// Pion binds writers inside out. Inspect the responder's retransmissions
	// before TWCC numbers them or the estimator records them as sent.
	ir.Add(&freshRepair{s: s})
	if err = webrtc.RegisterDefaultInterceptors(engine, ir); err != nil {
		return nil, err
	}
	return webrtc.NewAPI(append(opts, webrtc.WithInterceptorRegistry(ir))...), nil
}

// Sample the current value through Pion's locked getter. Asynchronous
// per-change callbacks can arrive out of order under load.
func (s *Session) estimatedBPS() int {
	if e := s.estimator.Load(); e != nil {
		return e.GetTargetBitrate()
	}
	return 0
}

// Old native encoders return only a bitrate. A high word is opt-in and
// describes the actual compressed image, not the desktop or requested size.
func (s *Session) videoFeedback(info uint32) bool {
	height, rate := int32(info>>16), int32(info&0xffff)
	if int(rate) > s.opt.Rate || rate == 1 || int(height) > s.opt.Height ||
		(height != 0 && (height < 2 || height%2 != 0)) {
		return false
	}
	s.videoHeight.Store(height)
	s.rate.Store(rate)
	return true
}

// A NACK burst can still belong to the previous keyframe. Give it a full
// second to drain except when independent transport feedback is already far
// below the newly applied rate. An estimate alone never triggers a cut.
func nativeCutInterval(mbps, estimate int, qsv bool) time.Duration {
	threshold := mbps * 500_000
	if qsv {
		// The Windows VBR encoder normally targets half its peak.
		threshold = mbps * 340_000
	}
	if estimate > 0 && estimate <= threshold {
		return 480 * time.Millisecond
	}
	return time.Second
}

// Only a local burst of distinct NACKs can take this path. A recent upward
// probe has no preceding recovery to protect. The last delivery estimate can
// still cover the faster period. Respect QSV's reset limit, and retain the
// longer guard after an actual decrease or an unacknowledged probe.
func recoveryInterval(rate, estimate, delivered, raisedTo int, qsv bool) time.Duration {
	if qsv && raisedTo == rate && delivered > 0 {
		return 480 * time.Millisecond
	}
	if deliverySufficient(rate, delivered, qsv) {
		return 1500 * time.Millisecond
	}
	return nativeCutInterval(rate, estimate, qsv)
}

// A short TWCC window estimates an upper bound on delivered video using
// received packet count and the RTP payload limit. It is intentionally only
// a brake on repeated cuts, never a reason to raise the rate. Do not count
// duplicate reports or apply an estimate after a break in feedback.
type feedbackWindow struct {
	start, last, measured  time.Time
	seq                    uint8
	count, bps             int
	heavyLoss, partialLoss bool
}

func (w *feedbackWindow) record(now time.Time, report *rtcp.TransportLayerCC) {
	if w.last.IsZero() || now.Sub(w.last) > 450*time.Millisecond {
		*w = feedbackWindow{start: now, last: now, seq: report.FbPktCount}
		return
	}
	if delta := report.FbPktCount - w.seq; delta == 0 || delta >= 128 || now.Before(w.last) {
		return
	}
	w.last, w.seq = now, report.FbPktCount
	count := int(report.PacketStatusCount)
	received := len(report.RecvDeltas)
	missing := count - received
	// Use only an independently numbered, recent TWCC report with enough
	// packets. This flag alone must never cause a rate change.
	w.partialLoss = count >= 16 && count <= 4096 && received >= 4 && missing >= 2
	w.heavyLoss = w.partialLoss && count >= 24 && missing >= 12 && missing*5 >= count*2
	w.count += len(report.RecvDeltas)
	if age := now.Sub(w.start); age >= 230*time.Millisecond {
		w.bps = int(float64(w.count) * 8 * videoMTU / age.Seconds())
		w.count = 0
		w.start, w.measured = now, now
	}
}
func (w *feedbackWindow) recent(now time.Time) int {
	if w.measured.IsZero() || now.Sub(w.measured) > 450*time.Millisecond {
		return 0
	}
	return w.bps
}
func deliverySufficient(rate, delivered int, qsv bool) bool {
	if qsv {
		return delivered >= rate*450_000
	}
	return delivered >= rate*900_000
}

// One RTCP reader owns this small, fixed-size window. Count distinct packet
// numbers, not repeated retransmission requests for an isolated lost packet.
type lossWindow struct {
	start     time.Time
	seen      [64]uint64
	count     int
	first     uint16
	low, high int
	dense     bool
}

func (w *lossWindow) burst(now time.Time, p *rtcp.TransportLayerNack, rate int) bool {
	return w.burstAfter(now, p, rate, nil)
}
func (w *lossWindow) burstAfter(now time.Time, p *rtcp.TransportLayerNack, rate int, boundary *repairBoundary) bool {
	if boundary != nil && !now.Before(boundary.expires) {
		boundary = nil
	}
	if w.start.IsZero() || now.Sub(w.start) > 350*time.Millisecond {
		*w = lossWindow{start: now}
	}
	before := w.count
	for _, pair := range p.Nacks {
		pair.Range(func(seq uint16) bool {
			if boundary != nil && int16(seq-boundary.sequence) <= 0 {
				return true
			}
			idx := int(seq>>6) % len(w.seen)
			mask := uint64(1) << (seq & 63)
			if w.seen[idx]&mask == 0 {
				w.seen[idx] |= mask
				// Relative sequence numbers keep both reordering and wraparound
				// from making a sparse set of losses look contiguous.
				if w.count == 0 {
					w.first = seq
				}
				d := int(int16(seq - w.first))
				w.low, w.high = min(w.low, d), max(w.high, d)
				w.count++
			}
			return true
		})
	}
	if now.Sub(w.start) < 45*time.Millisecond || before == w.count || w.count < max(14, rate*3) {
		return false
	}
	// Use only a completed burst across multiple NACK arrivals. Forget its
	// density on the first packet of the next observation window.
	dense := now.Sub(w.start) <= 180*time.Millisecond && w.count*2 >= w.high-w.low+1
	*w = lossWindow{dense: dense}
	return true
}

// Called only after a burst of distinct NACKs. When TWCC independently
// confirms severe loss, the normal first halving can still overload the
// link. Protect the native encoder's floor and all subsequent small steps.
func (w *feedbackWindow) decrease(now time.Time, current, floor int, qsv, dense bool) int {
	target := current / 2
	age := now.Sub(w.last)
	// NACKs may precede the next TWCC report. When at least half of the
	// recent RTP span went missing, the preceding partial TWCC is enough
	// corroboration. A stale, empty or loss-free report cannot trigger this.
	confirmed := w.heavyLoss || (dense && w.partialLoss && w.recent(now) > 0)
	if qsv && current >= 8 && confirmed && age >= 0 && age <= 140*time.Millisecond {
		target = current / 3
	}
	return max(floor, target)
}

func (s *Session) reactToLoss(window *lossWindow, p *rtcp.TransportLayerNack, delivery *feedbackWindow) {
	current := int(s.rate.Load())
	now := time.Now()
	if !s.opt.Adaptive || !s.opt.LowDelay || current <= 2 || !window.burstAfter(now, p, current, s.retired.Load()) {
		return
	}
	floor := 2
	if s.opt.Height > 720 && s.videoHeight.Load() == 0 {
		floor = 3
		if me.ID == "mac" {
			floor = 6
		}
	}
	target := delivery.decrease(now, current, floor, me.ID == "win", window.dense)
	if target < current {
		s.push(Event{T: "rate", Rate: target, urgent: true, delivered: delivery.recent(now)})
	}
}

// If reference packets are already missing in consecutive bursts, the
// receiver cannot present dependent frames. Leave room for queued packets
// and input, then send a fresh reference at the lower rate. Never buffer a
// frame, stall the encoder or delay an ordinary loss-free rate adjustment.
func (s *Session) beginRecovery() {
	now := time.Now()
	until := now.Add(100 * time.Millisecond)
	s.resumeAt.Store(&until)
	s.retireVideoBeforeRecovery(now)
	for _, delay := range []time.Duration{105 * time.Millisecond, 290 * time.Millisecond, 510 * time.Millisecond} {
		time.AfterFunc(delay, func() {
			if s.ctx.Err() == nil && s.resumeAt.Load() == &until {
				s.push(Event{T: "idr"})
			}
		})
	}
}
func (s *Session) forwardFrame(b []byte, now time.Time) bool {
	t := s.resumeAt.Load()
	if t == nil {
		return true
	}
	if s.rate.Load() > 0 && now.Sub(*t) < 500*time.Millisecond {
		if now.Before(*t) || !isIDR(b) {
			return false
		}
	}
	s.resumeAt.CompareAndSwap(t, nil)
	return true
}
