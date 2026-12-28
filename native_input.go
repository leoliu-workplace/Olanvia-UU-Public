package main

import (
	"context"
	"sync"
)

// Isolate the Mac helper's stdin and Windows input APIs from the session lock
// and network callbacks. Merge consecutive positions, never cross a click,
// key, scroll or release. A wedged sink fails closed without an unbounded queue.
type nativeInput struct {
	mu          sync.Mutex
	queue       [64]Event
	head, count int
	stopped     bool
	wake        chan struct{}
	fail        func()
}

func newNativeInput(fail func()) *nativeInput {
	return &nativeInput{wake: make(chan struct{}, 1), fail: fail}
}

func (q *nativeInput) stop() {
	q.mu.Lock()
	q.stopped = true
	clear(q.queue[:])
	q.count = 0
	q.mu.Unlock()
}

func (q *nativeInput) push(e Event) {
	q.mu.Lock()
	if q.stopped {
		q.mu.Unlock()
		return
	}
	n := len(q.queue)
	if e.T == "move" && q.count > 0 {
		prev := (q.head + q.count - 1) % n
		if q.queue[prev].T == "move" {
			q.queue[prev] = e
			q.mu.Unlock()
			return
		}
	}
	if q.count == n {
		q.stopped = true
		clear(q.queue[:])
		q.count = 0
		q.mu.Unlock()
		// push is called under Session.inMu. The close callback reacquires it.
		go q.fail()
		return
	}
	q.queue[(q.head+q.count)%n] = e
	q.count++
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *nativeInput) run(ctx context.Context, write func(Event) error) {
	defer q.stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		}
		for ctx.Err() == nil {
			q.mu.Lock()
			if q.stopped || q.count == 0 {
				done := q.stopped
				q.mu.Unlock()
				if done {
					return
				}
				break
			}
			e := q.queue[q.head]
			q.queue[q.head] = Event{}
			q.head = (q.head + 1) % len(q.queue)
			q.count--
			q.mu.Unlock()
			if write(e) != nil {
				if ctx.Err() == nil {
					q.fail()
				}
				return
			}
		}
	}
}
