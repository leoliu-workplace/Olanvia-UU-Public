//go:build windows && !timinglab

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"
)

const nativeEncoder = "WGC · QSV 原生"
const captureHeaderSize = 28

var captureProgram = func() string { return filepath.Join(binDir, "OlanviaCapture.exe") }

// Resetting QSV can produce an immediate IDR. Apply an emergency rate cut
// when the transport is ready to send that frame, never while it would be
// discarded. Both the context and the command channel belong to one helper.
// Normal rate changes, cursor and keyboard events bypass this timer.
func queueNativeRate(ctx context.Context, rate chan<- byte, target byte, resume *time.Time) {
	send := func() {
		if ctx.Err() == nil {
			select {
			case rate <- target:
			default:
			}
		}
	}
	if resume != nil {
		if wait := time.Until(*resume); wait > 0 {
			time.AfterFunc(wait, send)
			return
		}
	}
	send()
}

// A helper is optional, so an older installation with FFmpeg keeps working.
func tryNative(s *Session, width, height int, input func(Event), send videoSink) (started bool, terminal bool, cause error) {
	path := captureProgram()
	if path == "" || !s.opt.LowDelay {
		return false, false, nil
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return false, false, nil
	}
	d := s.panel
	if !sameOutput(d, monitors()) {
		return false, true, errors.New("display changed")
	}
	flag := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	itoa := strconv.Itoa
	ctx, stop := context.WithCancel(s.ctx)
	defer stop()
	cmd := silent(exec.CommandContext(ctx, path, "--stream", d.ID, itoa(d.Left), itoa(d.Top),
		itoa(d.Width), itoa(d.Height), flag(d.Primary), itoa(width), itoa(height),
		itoa(s.opt.FPS), itoa(s.opt.Rate), flag(!s.opt.LocalCursor && !s.opt.PanelCursor)))
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, false, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		out.Close()
		return false, false, err
	}
	if err = cmd.Start(); err != nil {
		return false, false, err
	}
	defer func() {
		// When stdout closes, collect the helper's real exit code. In
		// particular, a monitor switch must never lead to FFmpeg fallback.
		if !errors.Is(cause, io.EOF) && !errors.Is(cause, io.ErrUnexpectedEOF) {
			stop()
		}
		_ = in.Close()
		if err := cmd.Wait(); err != nil && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 3 {
			terminal = true
			cause = errors.New("desktop or monitor changed")
		}
		stop()
		s.setInput(input)
		s.rate.Store(0)
		s.encodeUS.Store(0)
		s.queuedUS.Store(0)
	}()
	s.encoder.Store(nativeEncoder)
	// Only allow one pending update per command type. Neither a slow device
	// nor a driver reset is allowed to block an input callback.
	keys := make(chan struct{}, 1)
	rate := make(chan byte, 1)
	s.setInput(func(e Event) {
		switch e.T {
		case "idr":
			// Key pictures produced while the sender is deliberately draining
			// its old reference chain would consume the encoder's IDR cooldown.
			if until := s.resumeAt.Load(); until != nil && time.Now().Before(*until) {
				return
			}
			select {
			case keys <- struct{}{}:
			default:
			}
		case "rate":
			queueNativeRate(ctx, rate, byte(e.Rate), s.resumeAt.Load())
		default:
			input(e)
		}
	})
	go func() {
		for {
			var msg byte
			select {
			case <-ctx.Done():
				return
			case <-keys:
			case msg = <-rate:
			}
			if _, err := in.Write([]byte{msg}); err != nil {
				return
			}
		}
	}()
	// A responsive native encoder refreshes even a completely still display.
	// A wedged driver cannot hold the track open indefinitely.
	var progress atomic.Int64
	epoch := time.Now()
	go func() {
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if time.Since(epoch)-time.Duration(progress.Load()) > 3500*time.Millisecond {
					stop()
					return
				}
			}
		}
	}()
	var frame []byte
	var header [captureHeaderSize]byte
	for {
		if _, err = io.ReadFull(out, header[:]); err != nil {
			return started, false, err
		}
		h, err := parseCaptureHeader(header[:], s.opt.Rate)
		if err != nil {
			return started, false, err
		}
		if cap(frame) < h.length {
			frame = make([]byte, h.length)
		}
		frame = frame[:h.length]
		if _, err = io.ReadFull(out, frame); err != nil {
			return started, false, err
		}
		if !started && (!h.key || !isIDR(frame)) {
			return false, false, errors.New("no initial hardware IDR")
		}
		if ctx.Err() != nil {
			return started, s.ctx.Err() != nil, ctx.Err()
		}
		started = true
		progress.Store(int64(time.Since(epoch)))
		s.rate.Store(int32(h.rate))
		if s.timing != nil {
			s.timing.nativeAge, s.timing.nativeEncode = 0, 0
			if h.content {
				s.timing.nativeAge, s.timing.nativeEncode = h.source, h.encode
			}
		}
		if h.content {
			s.encodeUS.Store(h.encode)
			s.queuedUS.Store(h.source)
			s.superseded.Store(h.skipped)
		}
		if err = send(frame, h.ts); err != nil {
			return true, true, err
		}
	}
}

type captureHeader struct {
	length                            int
	ts, encode, source, rate, skipped uint32
	key, content                      bool
}

func parseCaptureHeader(b []byte, limit int) (captureHeader, error) {
	if len(b) != captureHeaderSize {
		return captureHeader{}, io.ErrUnexpectedEOF
	}
	word := func(i int) uint32 { return binary.LittleEndian.Uint32(b[4*i:]) }
	h := captureHeader{length: int(word(0)), ts: word(1), encode: word(2), source: word(3), rate: word(4),
		key: word(5)&1 != 0, content: word(5)&2 != 0, skipped: word(6)}
	if h.length < 5 || h.length > 4<<20 || h.rate < 2 || h.rate > uint32(limit) || word(5) > 3 {
		return captureHeader{}, fmt.Errorf("invalid native capture header")
	}
	return h, nil
}
