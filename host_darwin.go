package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

func appBin() string { return filepath.Join(binDir, "Olanvia") }
func showWindow()    {}
func desktop() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	ticker := time.NewTicker(3 * time.Second)
	parent := os.Getppid()
	for {
		select {
		case <-sig:
			return
		case <-ticker.C:
			if os.Getppid() != parent {
				return
			}
		}
	}
}

var probeLock sync.Mutex
var lastProbe time.Time
var current Display

func probe() Display {
	d := macScreens(false)
	if owner := macDisplay.Load(); owner != nil {
		d.Managed, d.ManagedID, d.Headless = true, owner.id, owner.headless
	}
	d.Extendable = macDisplayAvailable() && (!d.Headless || (d.Width == 1920 && d.Height == 1080 && d.Hz == 60))
	d.AutoFit = d.Extendable
	return d
}

func macScreens(force bool) Display {
	probeLock.Lock()
	defer probeLock.Unlock()
	if force || time.Since(lastProbe) > 3*time.Second {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		current = Display{}
		lastProbe = time.Time{}
		if b, e := exec.CommandContext(ctx, appBin(), "--probe").Output(); e == nil {
			var d Display
			if json.Unmarshal(b, &d) == nil {
				current = d
				lastProbe = time.Now()
			}
		}
	}
	return current
}
func capture(s *Session, emit videoSink) error {
	args := []string{"--stream", strconv.Itoa(s.opt.Height), strconv.Itoa(s.opt.FPS), strconv.Itoa(s.opt.Rate), s.panel.ID, "--pts"}
	if s.timing != nil {
		args = append(args, "--frame-timing")
	}
	if s.cross != nil {
		args = append(args, "--side-screen", s.cross.ID)
	}
	if s.opt.LocalCursor {
		args = append(args, "--local-cursor")
	}
	if s.opt.PanelCursor {
		args = append(args, "--panel-cursor")
	}
	// This path has RTCP PLI/FIR recovery. Keep the existing one-second
	// recovery bound for compatibility streams and the stability preset.
	if s.opt.LowDelay && s.opt.Transport == "rtc" {
		args = append(args, "--interactive-rtc")
	}
	adaptive := s.opt.Adaptive && s.opt.Transport == "rtc"
	if adaptive {
		args = append(args, "--rate-feedback")
		if s.opt.LowDelay {
			args = append(args, "--adaptive-size")
			if s.opt.StableDetail {
				args = append(args, "--steady-detail")
			}
		}
	}
	c := exec.Command(appBin(), args...)
	c.Stderr = os.Stderr
	var points, writer *os.File
	if s.opt.PanelCursor {
		var err error
		points, writer, err = os.Pipe()
		if err != nil {
			return err
		}
		defer points.Close()
		defer writer.Close()
		c.ExtraFiles = []*os.File{writer}
	}
	out, e := c.StdoutPipe()
	if e != nil {
		return e
	}
	in, e := c.StdinPipe()
	if e != nil {
		_ = out.Close()
		return e
	}
	if e = c.Start(); e != nil {
		_ = out.Close()
		_ = in.Close()
		return e
	}
	if points != nil {
		_ = writer.Close()
		go s.readPanelPoints(points)
	}
	shutdown, exited := make(chan struct{}), make(chan struct{})
	defer func() {
		close(shutdown)
		_ = c.Wait()
		close(exited)
	}()
	go func() {
		select {
		case <-s.ctx.Done():
		case <-shutdown:
		}
		// Arm the deadline before closing a potentially blocked pipe.
		// Swift releases its own held keys/buttons on EOF.
		deadline := time.AfterFunc(500*time.Millisecond, func() { _ = c.Process.Kill() })
		_ = in.Close()
		<-exited
		deadline.Stop()
	}()
	enc := json.NewEncoder(in)
	events := newNativeInput(s.close)
	s.setInput(events.push)
	onSide := false
	go events.run(s.ctx, func(ev Event) error {
		if err := enc.Encode(ev); err != nil {
			return err
		}
		if s.cross != nil && (ev.T == "move" || ev.T == "button") {
			if ev.Side || onSide {
				s.mirrorCrossPoint(ev)
			}
			onSide = ev.Side
		}
		return nil
	})
	s.encoder.Store("VideoToolbox")
	base := 8
	if adaptive {
		base = 12
	}
	length := base
	if s.timing != nil {
		length += 8
	}
	header := make([]byte, length)
	var b []byte
	for {
		if _, e = io.ReadFull(out, header[:]); e != nil {
			return e
		}
		n := binary.BigEndian.Uint32(header[:4])
		pts := binary.BigEndian.Uint32(header[4:])
		if t := s.timing; t != nil {
			t.nativeAge = binary.BigEndian.Uint32(header[base:])
			t.nativeEncode = binary.BigEndian.Uint32(header[base+4:])
			if t.nativeAge > 2000000 || t.nativeEncode > 2000000 {
				return errors.New("invalid frame timing")
			}
		}
		if adaptive {
			if !s.videoFeedback(binary.BigEndian.Uint32(header[8:])) {
				return errors.New("invalid encoder rate or dimensions")
			}
		}
		if n < 4 || n > 16<<20 {
			return errors.New("invalid AVC frame")
		}
		if uint32(cap(b)) < n {
			b = make([]byte, n)
		}
		b = b[:n]
		if _, e = io.ReadFull(out, b); e != nil {
			return e
		}
		if e = emit(b, pts); e != nil {
			return e
		}
	}
}
