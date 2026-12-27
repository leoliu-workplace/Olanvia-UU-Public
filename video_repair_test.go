package main

import (
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

func TestRepairBoundaryScopesAndWrap(t *testing.T) {
	s := new(Session)
	reg := &interceptor.Registry{}
	reg.Add(&freshRepair{s: s})
	stack, err := reg.Build("fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer stack.Close()
	count := 0
	next := interceptor.RTPWriterFunc(func(h *rtp.Header, p []byte, _ interceptor.Attributes) (int, error) {
		count++
		return h.MarshalSize() + len(p), nil
	})
	w := stack.BindLocalStream(&interceptor.StreamInfo{SSRC: 1, SSRCRetransmission: 2, PayloadTypeRetransmission: 99}, next)
	check := func(ssrc, stamp uint32, seq uint16, marker, expect bool) {
		t.Helper()
		before := count
		h := &rtp.Header{SSRC: ssrc, Timestamp: stamp, SequenceNumber: seq, Marker: marker}
		n, err := w.Write(h, []byte{0, 1}, nil)
		if err != nil || n != h.MarshalSize()+2 || (count > before) != expect {
			t.Fatalf("SSRC=%d stamp=%d sent=%v, want %v", ssrc, stamp, count > before, expect)
		}
	}
	now := time.Now()
	s.retireVideoBeforeRecovery(now)
	if s.retired.Load() != nil {
		t.Fatal("no media yet")
	}
	s.opt.Adaptive, s.opt.LowDelay = true, true
	original := s.pictureWriter(func(p *rtp.Packet) error {
		check(1, p.Timestamp, p.SequenceNumber, p.Marker, true)
		return nil
	})
	if err := original(&rtp.Packet{Header: rtp.Header{Timestamp: 0xfffffff0, SequenceNumber: 65534, Marker: true}}); err != nil {
		t.Fatal(err)
	}
	check(2, 0xfffffff0, 1, true, true) // normal repair
	if err := original(&rtp.Packet{Header: rtp.Header{Timestamp: 0xfffffff1, SequenceNumber: 65535}}); err != nil {
		t.Fatal(err)
	}
	s.retireVideoBeforeRecovery(now)
	cut := s.retired.Load()
	if cut == nil || cut.timestamp != 0xfffffff0 || cut.sequence != 65534 {
		t.Fatal("last complete picture")
	}
	check(2, 0xffffffef, 2, true, false)
	check(2, 0xfffffff0, 3, false, false)
	check(2, 0xfffffff1, 4, false, true)
	check(1, 1, 0, true, true)
	check(2, 1, 5, true, true)
	check(3, 0xfffffff0, 6, true, true)
	if s.omittedRepairs.Load() != 2 {
		t.Fatal("incorrect repair count")
	}
	var nack lossWindow
	nack.burstAfter(now, feedback(65520, 20), 6, cut)
	if nack.count != 5 {
		t.Fatalf("overlap at sequence wrap: %d", nack.count)
	}
	nack.burstAfter(now.Add(2*time.Second), feedback(65520, 20), 6, cut)
	if nack.count != 20 {
		t.Fatal("feedback ignored after window")
	}
	expired := *cut
	expired.expires = now.Add(-time.Second)
	s.retired.Store(&expired)
	check(2, 0xfffffff0, 7, false, true)
	s.retired.Store(cut)
	w = stack.BindLocalStream(&interceptor.StreamInfo{SSRC: 2}, next)
	check(2, 0xfffffff0, 8, true, true)      // new sequence after rollover
	check(2, 0xfffffff0, 65533, true, false) // original-SSRC repair
	check(2, 0x00000001, 65533, true, true)  // new timestamp after rollover
	check(2, 0xfffffff0, 65534, true, false)
	check(1, 0xfffffff0, 65534, true, true)
	other := new(Session)
	if other.retired.Load() != nil || other.lastPicture.Load() != 0 {
		t.Fatal("different session inherited a repair boundary")
	}
}
