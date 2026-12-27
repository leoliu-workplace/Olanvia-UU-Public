package main

import (
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

// Once a congestion response deliberately skips frames until a new IDR, the
// preceding dependency chain cannot be displayed again. Don't compete with
// the new IDR by repeatedly repairing those obsolete pictures. Ordinary loss
// is still handled by Pion. No data is held, paced, decoded or re-packetized.
type repairBoundary struct {
	timestamp uint32
	sequence  uint16
	expires   time.Time
}

func (s *Session) retireVideoBeforeRecovery(now time.Time) {
	if last := s.lastPicture.Load(); last != 0 {
		s.retired.Store(&repairBoundary{
			timestamp: uint32(last >> 16), sequence: uint16(last),
			expires: now.Add(1500 * time.Millisecond),
		})
	}
}

// The packetizer is strictly ordered and increments its RTP timestamp on
// every new frame. Observe it before the responder can re-emit a marker on
// the primary SSRC. Repeated frames must never move this boundary backwards.
func (s *Session) pictureWriter(write func(*rtp.Packet) error) func(*rtp.Packet) error {
	if (!s.opt.Adaptive || !s.opt.LowDelay) && s.timing == nil {
		return write
	}
	return func(p *rtp.Packet) error {
		if err := write(p); err != nil {
			return err
		}
		if p.Marker {
			// Reserve a validity bit for timestamp and sequence number zero.
			s.lastPicture.Store(1<<63 | uint64(p.Timestamp)<<16 | uint64(p.SequenceNumber))
		}
		return nil
	}
}

type freshRepair struct {
	interceptor.NoOp
	s *Session
}

func (r *freshRepair) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &freshRepair{s: r.s}, nil
}

func (r *freshRepair) BindLocalStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	primary, repair := info.SSRC, info.SSRCRetransmission
	dedicated := repair != 0 && primary != repair && info.PayloadTypeRetransmission != 0
	s := r.s
	return interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, a interceptor.Attributes) (int, error) {
		if cut := s.retired.Load(); cut != nil && int32(h.Timestamp-cut.timestamp) <= 0 {
			// Some browsers negotiate H.264 without a separate RTX payload.
			// An original-SSRC replay keeps both its old timestamp and number.
			sameStream := h.SSRC == primary && int16(h.SequenceNumber-cut.sequence) <= 0
			if (sameStream || dedicated && h.SSRC == repair) && time.Now().Before(cut.expires) {
				s.omittedRepairs.Add(1)
				return len(payload) + h.MarshalSize(), nil
			}
		}
		return writer.Write(h, payload, a)
	})
}
