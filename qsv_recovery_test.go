package main

import (
	"context"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

// Rebuild the burst counts and timing of two observed 2.55 Mbps transitions
// and one 4.1 Mbps transition. Only aggregate counts were logged, so the
// packet numbers below are synthetic and straddle the sequence boundary.
func TestQSVBurstJustBeforeTWCC(t *testing.T) {
	for _, tc := range []struct {
		name                                                            string
		count, span, elapsed, feedbackAge, advertised, received, target int
	}{
		{"earlier by 4 ms", 38, 64, 82, 49, 30, 20, 4},
		{"earlier by 6 ms", 36, 64, 83, 72, 21, 19, 4},
		{"moderate congestion", 36, 100, 140, 18, 60, 39, 6},
		{"no independent loss", 38, 64, 82, 49, 30, 30, 6},
		{"stale feedback", 38, 64, 82, 141, 30, 20, 6},
		{"tiny TWCC report", 38, 64, 82, 49, 8, 4, 6},
		{"malformed TWCC report", 38, 64, 82, 49, 30, 42, 6},
		{"widely spaced reports", 38, 64, 191, 49, 30, 20, 6},
		{"less than half", 36, 73, 80, 20, 21, 19, 6},
		{"half", 36, 72, 80, 20, 21, 19, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			var w feedbackWindow
			put := func(age int, seq uint8, n, r int) {
				w.record(now.Add(-time.Millisecond*time.Duration(age)), &rtcp.TransportLayerCC{
					FbPktCount: seq, PacketStatusCount: uint16(n), RecvDeltas: make([]*rtcp.RecvDelta, r)})
			}
			put(tc.feedbackAge+270, 252, 50, 50)
			put(tc.feedbackAge, 253, tc.advertised, tc.received)
			// Old reports and duplicated IDs cannot overturn the decision.
			put(0, 252, 60, 24)
			put(0, 253, 60, 24)
			for _, reverse := range []bool{false, true} {
				var l lossWindow
				first := uint16(65520)
				end := first + uint16(tc.span-tc.count/2)
				a, b := feedback(first, tc.count/2), feedback(end, tc.count/2)
				if reverse {
					a, b = b, a
				}
				if l.burst(now.Add(-time.Duration(tc.elapsed)*time.Millisecond), a, 12) ||
					l.burst(now.Add(-time.Millisecond), a, 12) || !l.burst(now, b, 12) {
					t.Fatal("failure to count distinct packets")
				}
				if got := w.decrease(now, 12, 3, true, l.dense); got != tc.target {
					t.Fatalf("reverse=%t, got %d, want %d", reverse, got, tc.target)
				}
				if w.decrease(now, 12, 3, false, l.dense) != 6 || w.decrease(now, 7, 3, true, l.dense) != 3 ||
					w.decrease(now, 12, 5, true, l.dense) < 5 {
					t.Fatal("changed another encoder, small step or minimum")
				}
				if l.burst(now.Add(2*time.Millisecond), feedback(91, 1), 12) || l.dense {
					t.Fatal("burst density leaked into a new window")
				}
			}
		})
	}
}

func TestQSVPartialLossRequiresDeliverySample(t *testing.T) {
	now := time.Now()
	w := feedbackWindow{last: now, partialLoss: true}
	if w.decrease(now, 12, 3, true, true) != 6 {
		t.Fatal("no delivery window")
	}
	w.measured = now.Add(-451 * time.Millisecond)
	w.bps = 1_000_000
	if w.decrease(now, 12, 3, true, true) != 6 {
		t.Fatal("stale delivery window")
	}
	w.measured = now
	if w.decrease(now, 12, 3, true, false) != 6 || w.decrease(now, 12, 3, true, true) != 4 {
		t.Fatal("both local and transport evidence required")
	}
}

func TestQSVFailedProbeRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		rate, estimate, delivered, raisedTo int
		windows                             bool
		ms                                  int
	}{
		{"just raised", 6, 3_000_000, 3_100_000, 6, true, 480},
		{"no fresh delivery", 6, 3_000_000, 0, 6, true, 1000},
		{"unacknowledged", 5, 3_000_000, 3_100_000, 6, true, 1500},
		{"after a cut", 6, 3_000_000, 3_100_000, 0, true, 1500},
		{"ordinary Mac guard", 6, 3_000_000, 6_100_000, 6, false, 1500},
		{"confirmed pressure", 6, 1_500_000, 2_000_000, 0, true, 480},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if d := recoveryInterval(tc.rate, tc.estimate, tc.delivered, tc.raisedTo, tc.windows); d != time.Duration(tc.ms)*time.Millisecond {
				t.Fatalf("got %v, want %d ms", d, tc.ms)
			}
		})
	}
}

func TestQSVOnlyHostCanUndoOneProbe(t *testing.T) {
	original := me
	me = Machine{ID: "win"}
	defer func() { me = original }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{ctx: ctx, opt: Request{View: true, Transport: "rtc", Adaptive: true, LowDelay: true, Rate: 12}}
	s.rate.Store(5)
	commands := make(chan Event, 8)
	s.setInput(func(e Event) { commands <- e })
	s.push(Event{T: "rate", Rate: 6})
	if len(commands) != 1 || (<-commands).Rate != 6 || s.lastRaisedTo != 6 {
		t.Fatal("probe never started")
	}
	s.rate.Store(6)
	s.lastRate = time.Now().Add(-700 * time.Millisecond)
	// The fields for internal transport feedback must stay unexported.
	s.receive([]byte(`{"t":"rate","rate":3,"delivered":3100000,"urgent":true}`), func([]byte) {
		t.Error("unexpected reply")
	})
	if len(commands) != 0 || s.resumeAt.Load() != nil {
		t.Fatal("viewer bypassed rate guard")
	}
	// An acknowledged raise can be undone only by a new local loss event.
	s.push(Event{T: "rate", Rate: 3, urgent: true, delivered: 3_100_000})
	if len(commands) != 1 || (<-commands).Rate != 3 || s.lastRaisedTo != 0 || s.resumeAt.Load() == nil {
		t.Fatal("lost local rollback")
	}
	s.rate.Store(3)
	s.lastRate = time.Now().Add(-700 * time.Millisecond)
	s.push(Event{T: "rate", Rate: 2, urgent: true, delivered: 3_100_000})
	if len(commands) != 0 {
		t.Fatal("an old probe accelerated a second decrease")
	}
}
