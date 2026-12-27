//go:build windows && !timinglab

package main

import (
	"encoding/binary"
	"testing"
)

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
