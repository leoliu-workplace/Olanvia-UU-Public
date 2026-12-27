package main

import (
	"context"
	"encoding/json"
	"testing"
)

// A network break or a deliberate quality change can close the old stream
// before the retry is issued. A subsequent local stop must still take effect.
func TestHostStopCancelsPendingReconnect(t *testing.T) {
	state.Lock()
	saved, original := state.reconnectEpoch, state.active
	state.reconnectEpoch = ""
	state.active = make(map[string]*Session)
	state.Unlock()
	t.Cleanup(func() {
		state.Lock()
		state.reconnectEpoch, state.active = saved, original
		state.Unlock()
	})
	admit := func(previous string) (string, bool) {
		state.Lock()
		defer state.Unlock()
		return reconnectEpochLocked(previous)
	}
	a, ok := admit("")
	if !ok || a == "" {
		t.Fatal("manual session rejected")
	}
	if cur, ok := admit(a); !ok || cur != a {
		t.Fatal("transient retry rejected")
	}
	stopAll()
	if _, ok := admit(a); ok {
		t.Fatal("pending reconnect survived local stop")
	}
	b, ok := admit("")
	if !ok || b == a {
		t.Fatal("fresh user action should get a new epoch")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{id: "fake-session", ctx: ctx, cancel: cancel}
	state.Lock()
	state.active[s.id] = s
	state.Unlock()
	stopAll()
	if ctx.Err() == nil {
		t.Fatal("existing stream not cancelled")
	}
	if _, ok := admit(b); ok {
		t.Fatal("stopped stream would reconnect")
	}
	if _, ok := admit(""); !ok {
		t.Fatal("manual reconnect failed")
	}
}

func TestReconnectMetadataIsOptional(t *testing.T) {
	for _, input := range []any{Request{}, Reply{}} {
		wire, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if json.Unmarshal(wire, &fields) != nil {
			t.Fatal("invalid JSON")
		}
		for _, name := range []string{"ReconnectEpoch", "Ended"} {
			if _, ok := fields[name]; ok {
				t.Error("legacy request unexpectedly includes", name)
			}
		}
	}
	out, err := json.Marshal(Reply{ReconnectEpoch: "session-group", Ended: true})
	if err != nil {
		t.Fatal(err)
	}
	var reply Reply
	if json.Unmarshal(out, &reply) != nil || reply.ReconnectEpoch != "session-group" || !reply.Ended {
		t.Fatal("connection state lost during forwarding")
	}
}
