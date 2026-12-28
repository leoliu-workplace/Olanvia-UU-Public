//go:build windows && !timinglab

package main

import (
	"context"
	"encoding/binary"
	"testing"
	"time"
)

func TestQSVRateWaitsForRecoveryWithoutBlockingInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rate := make(chan byte, 1)
	queueNativeRate(ctx, rate, 12, nil)
	select {
	case n := <-rate:
		if n != 12 {
			t.Fatal("ordinary rate lost")
		}
	default:
		t.Fatal("normal rate update postponed")
	}
	after := time.Now().Add(80 * time.Millisecond)
	queueNativeRate(ctx, rate, 6, &after)
	select {
	case <-rate:
		if time.Now().Before(after) {
			t.Fatal("QSV reset during video drain")
		}
	case <-time.After(time.Second):
		t.Fatal("recovery never reached the encoder")
	}
	// Never tie up the WebRTC input worker on a stalled helper.
	rate <- 4
	done := make(chan struct{})
	go func() {
		queueNativeRate(ctx, rate, 3, nil)
		close(done)
	}()
	select {
	case <-done:
		if <-rate != 4 {
			t.Fatal("queued request replaced")
		}
	case <-time.After(time.Second):
		t.Fatal("rate blocked the controller")
	}
	after = time.Now().Add(25 * time.Millisecond)
	queueNativeRate(ctx, rate, 3, &after)
	cancel()
	select {
	case <-rate:
		t.Fatal("rate applied to a cancelled helper")
	case <-time.After(75 * time.Millisecond):
	}
}

func TestCapturePipeBounds(t *testing.T) {
	makeHeader := func(length, rate, flags uint32) []byte {
		b := make([]byte, captureHeaderSize)
		for n, v := range []uint32{length, 0xfffffff0, 4410, 3500, rate, flags, 7} {
			binary.LittleEndian.PutUint32(b[n*4:], v)
		}
		return b
	}
	h, err := parseCaptureHeader(makeHeader(15000, 12, 3), 12)
	if err != nil || !h.content || !h.key || h.length != 15000 || h.rate != 12 || h.ts != 0xfffffff0 || h.encode != 4410 || h.source != 3500 || h.skipped != 7 {
		t.Fatalf("bad header: %+v, %v", h, err)
	}
	for _, d := range [][]byte{nil, makeHeader(12, 12, 0)[:24], makeHeader(1, 5, 1), makeHeader(1<<23, 5, 1), makeHeader(36, 1, 0), makeHeader(36, 13, 1), makeHeader(7, 3, 4)} {
		if _, err := parseCaptureHeader(d, 12); err == nil {
			t.Errorf("accepted invalid header: %v", d)
		}
	}
}
