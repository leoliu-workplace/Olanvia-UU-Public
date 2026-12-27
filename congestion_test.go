package main

import (
	"context"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

func TestNativeVideoFeedback(t *testing.T) {
	s := &Session{opt: Request{Height: 1080, Rate: 12}}
	for _, sample := range []struct{ height, rate uint32 }{{0, 12}, {1080, 6}, {720, 3}, {540, 2}, {1080, 12}} {
		if !s.videoFeedback(sample.height<<16|sample.rate) ||
			s.videoHeight.Load() != int32(sample.height) || s.rate.Load() != int32(sample.rate) {
			t.Fatalf("missed native acknowledgement %+v", sample)
		}
	}
	for _, invalid := range []uint32{1440<<16 | 6, 719<<16 | 3, 720<<16 | 13, 1, 0xffffffff} {
		if s.videoFeedback(invalid) || s.videoHeight.Load() != 1080 || s.rate.Load() != 12 {
			t.Fatalf("accepted invalid feedback %#x", invalid)
		}
	}
}

func TestTransportFeedbackBrake(t *testing.T) {
	var f feedbackWindow
	now := time.Now()
	push := func(ms int, seq uint8, n int) {
		f.record(now.Add(time.Duration(ms)*time.Millisecond), &rtcp.TransportLayerCC{
			FbPktCount: seq, RecvDeltas: make([]*rtcp.RecvDelta, n)})
	}
	push(0, 253, 1000) // first feedback interval started before our clock
	push(100, 254, 65)
	push(160, 254, 999)
	push(180, 253, 999)
	push(200, 255, 65)
	push(300, 0, 65)
	got := f.recent(now.Add(325 * time.Millisecond))
	if got != 6_032_000 || !deliverySufficient(6, got, false) || deliverySufficient(12, got, false) ||
		!deliverySufficient(6, 3_120_000, true) || deliverySufficient(6, 2_200_000, true) {
		t.Fatalf("incorrect recent delivery estimate %d", got)
	}
	if f.recent(now.Add(765*time.Millisecond)) != 0 {
		t.Fatal("stale feedback")
	}
	push(1000, 8, 200)
	if f.recent(now.Add(time.Second)) != 0 || f.count != 0 {
		t.Fatal("resumed with old sample")
	}
}

func TestOnlyLocalLossCanAccelerateSecondDecrease(t *testing.T) {
	if nativeCutInterval(6, 0, false) != time.Second || nativeCutInterval(6, 3_600_000, false) != time.Second ||
		nativeCutInterval(6, 2_200_000, false) != 480*time.Millisecond ||
		nativeCutInterval(6, 2_200_000, true) != time.Second || nativeCutInterval(6, 1_600_000, true) != 480*time.Millisecond {
		t.Fatal("unconfirmed emergency decrease")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{ctx: ctx, opt: Request{Height: 1080, Rate: 12, Transport: "rtc", Adaptive: true, LowDelay: true}}
	if !s.videoFeedback(1080<<16 | 6) {
		t.Fatal("encoder unavailable")
	}
	delivered := make(chan Event, 4)
	s.setInput(func(e Event) { delivered <- e })
	s.lastRate = time.Now().Add(-720 * time.Millisecond)
	s.push(Event{T: "rate", Rate: 3})
	s.push(Event{T: "rate", Rate: 8, urgent: true})
	if len(delivered) != 0 {
		t.Fatal("remote request or increase ignored throttle")
	}
	s.push(Event{T: "rate", Rate: 3, urgent: true})
	if len(delivered) > 0 {
		t.Fatal("no transport estimate, lower rate too soon")
	}
	s.lastRate = time.Now().Add(-1200 * time.Millisecond)
	s.push(Event{T: "rate", Rate: 3, urgent: true})
	s.push(Event{T: "rate", Rate: 2, urgent: true})
	if len(delivered) != 1 || (<-delivered).Rate != 3 {
		t.Fatal("urgent native rate interval")
	}
	cancel()
}

func TestLargeFirstDecreaseRequiresFreshTrafficAndLoss(t *testing.T) {
	var w feedbackWindow
	now := time.Now()
	record := func(ms, seq, advertised, received int) {
		w.record(now.Add(time.Duration(ms)*time.Millisecond), &rtcp.TransportLayerCC{
			FbPktCount: uint8(seq), PacketStatusCount: uint16(advertised),
			RecvDeltas: make([]*rtcp.RecvDelta, received),
		})
	}
	check := func(ms, want int) {
		t.Helper()
		at := now.Add(time.Duration(ms) * time.Millisecond)
		if got := w.decrease(at, 12, 3, true, false); got != want {
			t.Fatalf("at %d got %d, want %d", ms, got, want)
		}
		if w.decrease(at, 12, 2, false, true) != 6 || w.decrease(at, 6, 3, true, true) != 3 || w.decrease(at, 3, 3, true, true) != 3 {
			t.Fatal("unexpected change to other encoders, low rates or floor")
		}
	}
	record(0, 253, 100, 1)
	check(0, 6)
	record(50, 254, 44, 29)
	check(75, 6)
	record(110, 255, 30, 18)
	check(135, 4)
	record(125, 255, 44, 44) // duplicate
	record(130, 254, 44, 44) // out of order
	check(135, 4)
	check(251, 6) // a sharp loss a long time ago cannot deepen the next cut
	record(275, 0, 32, 10)
	check(280, 4)
	for i, pair := range [][2]int{{20, 6}, {32, 31}, {32, 0}, {20, 30}, {5000, 10}} {
		ms := 300 + i*50
		record(ms, i+1, pair[0], pair[1])
		check(ms, 6)
	}
	record(600, 6, 32, 10)
	check(610, 4)
	record(1100, 7, 32, 10)
	check(1100, 6)
}

func feedback(first uint16, n int) *rtcp.TransportLayerNack {
	seq := make([]uint16, n)
	for i := range seq {
		seq[i] = first + uint16(i)
	}
	return &rtcp.TransportLayerNack{Nacks: rtcp.NackPairsFromSequenceNumbers(seq)}
}
func TestBurstDetectsDistinctLossOnly(t *testing.T) {
	t0 := time.Now()
	var w lossWindow
	if w.burst(t0, feedback(65520, 26), 12) {
		t.Fatal("reacted to one burst")
	}
	if w.count != 26 {
		t.Fatalf("sequence wrap: %d", w.count)
	}
	for _, dt := range []int{38, 52, 131, 325} {
		if w.burst(t0.Add(time.Duration(dt)*time.Millisecond), feedback(65520, 26), 12) || w.count != 26 {
			t.Fatal("repeated nack changed count or caused a drop")
		}
	}
	if !w.burst(t0.Add(339*time.Millisecond), feedback(10, 10), 12) {
		t.Fatal("missed sustained burst")
	}
	if w.count != 0 || !w.start.IsZero() {
		t.Fatal("old packet numbers retained")
	}
	if w.burst(t0.Add(time.Second), feedback(0, 30), 12) ||
		w.burst(t0.Add(1400*time.Millisecond), feedback(32, 20), 12) || w.count != 20 {
		t.Fatal("late feedback leaked into new window")
	}
}
func TestLossRecoveryDropsOnlyUntilKeyFrame(t *testing.T) {
	now := time.Now()
	s := &Session{}
	s.rate.Store(6)
	key := []byte{0, 0, 0, 1, 0x67, 42, 0, 0, 1, 0x65, 0x10}
	delta := []byte{0, 0, 1, 0x41, 0x10}
	if !s.forwardFrame(delta, now) {
		t.Fatal("normal frame withheld")
	}
	s.resumeAt.Store(&now)
	if s.forwardFrame(key, now.Add(-time.Millisecond)) || s.forwardFrame(delta, now.Add(10*time.Millisecond)) {
		t.Fatal("stale dependency forwarded")
	}
	if !s.forwardFrame(key, now.Add(42*time.Millisecond)) || !s.forwardFrame(delta, now.Add(43*time.Millisecond)) {
		t.Fatal("recovery did not resume")
	}
	s.resumeAt.Store(&now)
	if !s.forwardFrame(delta, now.Add(530*time.Millisecond)) || s.resumeAt.Load() != nil {
		t.Fatal("unbounded pause without key frame")
	}
}
func TestUrgentRateRequestsAreSessionScoped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{ctx: ctx, opt: Request{Transport: "rtc", Adaptive: true, LowDelay: true, Rate: 12, Height: 1080}}
	s.rate.Store(12)
	delivered := make(chan Event, 4)
	s.setInput(func(e Event) { delivered <- e })
	s.push(Event{T: "rate", Rate: 6, urgent: true})
	if s.resumeAt.Load() == nil || len(delivered) != 1 || (<-delivered).Rate != 6 {
		t.Fatal("lost rate request")
	}
	s.push(Event{T: "rate", Rate: 3, urgent: true})
	if len(delivered) != 0 {
		t.Fatal("rate limit bypassed")
	}
	s.push(Event{T: "key", Code: "KeyA", Down: true})
	if len(delivered) != 1 || (<-delivered).Code != "KeyA" {
		t.Fatal("input blocked by media recovery")
	}
	cancel()
}
