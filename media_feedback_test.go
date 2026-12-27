package main

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestMediaFeedbackConfinedToNegotiatedStream(t *testing.T) {
	for _, tc := range []struct {
		name      string
		enabled   bool
		transport string
		applied   int32
		accept    bool
	}{
		{"unnegotiated", false, "rtc", 12, false},
		{"unsupported", true, "rtc", 0, false},
		{"compatible", true, "ws", 12, false},
		{"live", true, "rtc", 12, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &Session{ctx: ctx, opt: Request{Transport: tc.transport, Rate: 12, Adaptive: tc.enabled, View: true}}
			s.rate.Store(tc.applied)
			var events []Event
			s.setInput(func(e Event) { events = append(events, e) })
			for _, e := range []Event{{T: "key", Down: true, Code: "ControlLeft"}, {T: "release"}, {T: "text", Text: "ignored"}, {T: "move", X: .5}, {T: "wheel", DY: -1}, {T: "button", Down: true}, {T: "rate", Rate: 1}, {T: "rate", Rate: 13}} {
				s.push(e)
			}
			if len(events) != 0 {
				t.Fatalf("viewer changed host: %v", events)
			}
			notify := func([]byte) { t.Error("unexpected input reply") }
			s.receive([]byte(`{"t":"rate","rate":5,"text":"not input","code":"KeyZ","down":true}`), notify)
			s.receive([]byte(`{"t":"rate","rate":6}`), notify)
			var want []Event
			if tc.accept {
				want = append(want, Event{T: "rate", Rate: 5})
			}
			s.push(Event{T: "idr", Down: true, Code: "KeyX"})
			s.push(Event{T: "idr"})
			want = append(want, Event{T: "idr"})
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("received %+v, wanted %+v", events, want)
			}
			s.lastRate = time.Now().Add(-2 * time.Second)
			s.push(Event{T: "rate", Rate: 12})
			if tc.accept {
				want = append(want, Event{T: "rate", Rate: 12})
			}
			cancel()
			s.lastRate = time.Time{}
			s.push(Event{T: "rate", Rate: 2})
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("late feedback: %+v", events)
			}
		})
	}
}
