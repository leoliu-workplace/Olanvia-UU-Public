package main

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestLostInputLease(t *testing.T) {
	s := &Session{ctx: context.Background()}
	var out []Event
	s.setInput(func(e Event) { out = append(out, e) })
	s.push(Event{T: "key", Down: true, Code: "ControlLeft"})
	begin := s.heldAt
	s.releaseSilentInput(begin.Add(inputSilenceLimit-time.Millisecond), false)
	if len(out) != 1 {
		t.Fatal("released before timeout")
	}
	s.heldAt = time.Now().Add(-time.Hour)
	s.receive([]byte(`{"t":"ping"}`), func([]byte) {})
	s.releaseSilentInput(time.Now(), false)
	if len(out) != 1 {
		t.Fatal("lost a live hold")
	}
	last := s.heldAt
	s.receiveChannel([]byte(`{"t":"ping"}`), func([]byte) { t.Error("unordered ping acknowledged") }, false)
	s.receiveChannel([]byte(`{"t":"key","down":true,"code":"KeyA"}`), nil, false)
	s.receiveChannel([]byte(`{"t":"button","down":true}`), nil, false)
	s.receiveChannel([]byte(`{"t":"move","x":0.2,"y":0.6}`), nil, false)
	if len(out) != 2 || out[1].T != "move" || last != s.heldAt {
		t.Fatal("pointer stream renewed or changed held keys")
	}
	s.motion.future = Event{T: "move", Seq: 9, After: 8}
	s.releaseSilentInput(last.Add(inputSilenceLimit), false)
	s.releaseSilentInput(last.Add(time.Hour), false)
	if len(out) != 3 || out[2].T != "release" || s.motion.future.Seq != 0 {
		t.Fatal("stale position or repeated release")
	}
	s.push(Event{T: "button", Down: true})
	s.releaseSilentInput(time.Now(), true)
	if len(out) != 5 || out[4].T != "release" {
		t.Fatal("disconnect did not release drag")
	}
	s.opt.View = true
	s.releaseSilentInput(time.Now(), true)
	if len(out) != 5 {
		t.Fatal("viewer affected host")
	}
}

func TestNativeInputPressureAndOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fail := make(chan bool, 1)
	q := newNativeInput(func() { fail <- true })
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	var got []Event
	go func() {
		defer close(done)
		q.run(ctx, func(e Event) error {
			got = append(got, e)
			if len(got) == 1 {
				close(entered)
				<-release
			}
			if e.T == "release" {
				cancel()
			}
			return nil
		})
	}()
	send := func(e Event) { q.push(e) }
	first := Event{T: "key", Code: "ShiftLeft", Down: true}
	send(first)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("writer not started")
	}
	for i := 1; i <= 4000; i++ {
		send(Event{T: "move", Seq: uint32(i)})
	}
	click := Event{T: "button", Down: true}
	send(click)
	for i := 4001; i <= 8000; i++ {
		send(Event{T: "move", Seq: uint32(i)})
	}
	send(Event{T: "button"})
	send(Event{T: "release"})
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("writer did not drain")
	}
	want := []Event{first, {T: "move", Seq: 4000}, click, {T: "move", Seq: 8000}, {T: "button"}, {T: "release"}}
	if !reflect.DeepEqual(got, want) || len(fail) != 0 {
		t.Fatalf("unexpected ordered events: %d", len(got))
	}
}

func TestNativeInputFailsClosed(t *testing.T) {
	failed := make(chan struct{}, 2)
	q := newNativeInput(func() { failed <- struct{}{} })
	for i := 0; i < 128; i++ {
		q.push(Event{T: "key", Code: "KeyA"})
	}
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("overflow ignored")
	}
	if !q.stopped || q.count != 0 || len(failed) != 0 {
		t.Fatal("saturated queue retained commands")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q = newNativeInput(func() { cancel(); failed <- struct{}{} })
	q.push(Event{T: "text", Text: "placeholder"})
	q.run(ctx, func(Event) error { return errors.New("helper closed") })
	if len(failed) != 1 || !q.stopped || q.count != 0 {
		t.Fatal("write failure not propagated")
	}
}

func TestNativeInputConcurrentStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := newNativeInput(cancel)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); q.run(ctx, func(Event) error { return nil }) }()
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			q.push(Event{T: "move", Seq: uint32(i)})
		}
	}()
	cancel()
	wg.Wait()
	if !q.stopped || q.count != 0 {
		t.Fatal("events retained after cancel")
	}
}
