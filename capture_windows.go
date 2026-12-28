package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

type winEncoder struct {
	name         string
	input, codec []string
}

const secondaryWGC = "WGC · Intel QSV"
const primaryWGC = "Intel QSV"

func (sp winEncoder) usesGraphicsCapture() bool {
	return sp.name == primaryWGC || sp.name == secondaryWGC
}

func graphicsInput(d Panel, w, h, limit int, pointer string) string {
	fps := strconv.Itoa(limit)
	src := fmt.Sprintf("gfxcapture=hmonitor=%s:capture_cursor=%s:max_framerate=%d:width=%d:height=%d:resize_mode=scale", d.ID, pointer, min(120, limit*2), w, h)
	// Sampling on the exact refresh boundary misses alternating vblanks.
	// Let the screen cap the rate if the requested limit is already met.
	if limit < 120 && (d.Hz <= 0 || d.Hz > limit) {
		src += fmt.Sprintf(",select='isnan(prev_selected_t)+gt(floor(t*%s),floor(prev_selected_t*%s))'", fps, fps)
	}
	return src
}

func buildFF(sp winEncoder, fps, rate int, lowDelay bool) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-probesize", "32", "-analyzeduration", "0", "-filter_complex_threads", "1", "-filter_threads", "2"}
	args = append(args, sp.input...)
	args = append(args, sp.codec...)
	target := rate * 1000
	if lowDelay && strings.Contains(sp.name, "QSV") {
		// Equal average and peak requests CBR with filler even on a quiet
		// desktop. Keep the selected rate as a ceiling and use constrained VBR.
		target = rate * 500
		args = append(args, "-low_delay_brc", "1", "-forced_idr", "1")
	}
	if lowDelay || sp.usesGraphicsCapture() {
		// Frame-count GOPs alone have no time bound on dirty-only sources.
		// Never try to catch up missed keyframes when motion resumes.
		args = append(args, "-force_key_frames", "expr:if(isnan(prev_forced_t),1,gte(t-prev_forced_t,0.75))")
	}
	return append(args, "-an", "-bf", "0", "-g", strconv.Itoa(min(60, fps)), "-b:v", strconv.Itoa(target)+"k", "-maxrate", fmt.Sprint(rate)+"M", "-bufsize", fmt.Sprint(rate*100)+"k", "-fps_mode", "passthrough", "-flush_packets", "1", "-f", "rtp", "-payload_type", "102")
}

// SendInput can block for several frames while the foreground program or
// input method is busy. Keep one bounded, ordered worker for this controller.
// Coalesce only adjacent moves. Never let a slow edit block the RTC reader,
// loss recovery or media feedback, or outlive this control session.
func (s *Session) startWindowsInput(apply func(Event)) func(Event) {
	s.inMu.Lock()
	defer s.inMu.Unlock()
	if s.ctx.Err() != nil || s.opt.View {
		return func(Event) {}
	}
	q := newNativeInput(s.close)
	// A WebSocket reply may wait behind a video write. Keep the input
	// worker independent of that wait and retain only anonymous receipts.
	var replies chan func()
	if s.opt.Keyboard == 1 {
		replies = make(chan func(), 64)
		go func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case reply := <-replies:
					reply()
				}
			}
		}()
	}
	done := make(chan struct{})
	s.inputDone = done
	s.control = q.push
	go func() {
		defer close(done)
		defer apply(Event{T: "release"})
		q.run(s.ctx, func(e Event) error {
			if s.ctx.Err() == nil {
				if e.receipt != nil && replies != nil {
					reply := e.receipt.reply
					e.receipt.reply = func(data []byte) {
						select {
						case replies <- func() { reply(data) }:
						default: // client times out explicitly, never replays input
						}
					}
				}
				apply(e)
			}
			return nil
		})
	}()
	return q.push
}

func capture(s *Session, emit videoSink) error {
	d := s.panel
	input := s.startWindowsInput(controller(s.ctx, d, s.cross))
	h := s.opt.Height & ^1
	w := (h * d.Width / d.Height) & ^1
	var timeline streamSwitch
	origin := time.Now()
	startedNative, terminal, why := tryNative(s, w, h, input, func(frame []byte, ts uint32) error {
		return emit(frame, timeline.mapTime(false, ts, time.Since(origin)))
	})
	if terminal || s.ctx.Err() != nil {
		return why
	}
	if why != nil {
		log.Printf("native capture fallback: %v", why)
	}
	if startedNative {
		sink := emit
		emit = func(frame []byte, ts uint32) error {
			return sink(frame, timeline.mapTime(true, ts, time.Since(origin)))
		}
	}
	fps := strconv.Itoa(s.opt.FPS)
	rate := s.opt.Rate
	drawPointer := "1"
	if s.opt.LocalCursor || s.opt.PanelCursor {
		drawPointer = "0"
	}
	gpu := graphicsInput(d, w, h, s.opt.FPS, drawPointer)
	qsv := []string{"-c:v", "h264_qsv", "-preset", "veryfast", "-async_depth", "1", "-look_ahead", "0"}
	nv := []string{"-c:v", "h264_nvenc", "-preset", "p1", "-tune", "ull", "-zerolatency", "1", "-rc-lookahead", "0"}
	x264 := []string{"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-pix_fmt", "yuv420p"}
	gdi := []string{"-f", "gdigrab", "-draw_mouse", drawPointer, "-framerate", fps, "-offset_x", strconv.Itoa(d.Left), "-offset_y", strconv.Itoa(d.Top), "-video_size", fmt.Sprintf("%dx%d", d.Width, d.Height), "-i", "desktop", "-vf", fmt.Sprintf("scale=%d:%d:flags=fast_bilinear,format=nv12", w, h)}
	specs := []winEncoder{
		{primaryWGC, []string{"-init_hw_device", "d3d11va=igpu:,vendor_id=0x8086", "-filter_hw_device", "igpu", "-filter_complex", gpu + ",hwmap=derive_device=qsv,format=qsv,vpp_qsv=format=nv12:async_depth=1"}, qsv},
		{"NVIDIA NVENC", []string{"-init_hw_device", "d3d11va=ngpu:,vendor_id=0x10de", "-filter_hw_device", "ngpu", "-filter_complex", gpu}, nv},
		{"Intel QSV · GDI", gdi, qsv},
		{"x264 · CPU", gdi, x264},
	}
	if !d.Primary {
		specs[0].name = secondaryWGC
		// The installed virtual display cannot use Desktop Duplication. WGC
		// targets the exact HMONITOR, even on hybrid graphics systems.
		specs = []winEncoder{specs[0], specs[2], specs[3]}
	}
	// Preserve time even if WGC exits while the startup feed is visible.
	var output streamSwitch
	started := time.Now()
	for _, sp := range specs {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		if !sameOutput(d, monitors()) {
			return errors.New("display changed")
		}
		args := buildFF(sp, s.opt.FPS, rate, s.opt.LowDelay)
		s.encoder.Store(sp.name)
		var sent int
		var err error
		forward := func(b []byte, pts uint32) error {
			pts = output.mapTime(!sp.usesGraphicsCapture(), pts, time.Since(started))
			return emit(b, pts)
		}
		if sp.usesGraphicsCapture() {
			preview := append([]string(nil), gdi...)
			for i, v := range preview {
				if v == "-framerate" {
					preview[i+1] = "8"
				}
			}
			preview[len(preview)-1] = fmt.Sprintf("scale=%d:%d:flags=fast_bilinear,format=yuv420p", w, h)
			seed := winEncoder{"GDI · 启动", preview, append(x264, "-threads", "3")}
			sent, err = withPreview(s, sp.name, args, buildFF(seed, 8, min(4, rate), true), forward)
		} else {
			sent, err = streamFF(s.ctx, args, func(b []byte, pts uint32) error {
				if !d.Primary && !sameOutput(d, monitors()) {
					return errors.New("display changed")
				}
				return forward(b, pts)
			}, 4*time.Second)
		}
		if s.ctx.Err() != nil || sent > 0 {
			return err
		}
		log.Printf("encoder %s failed: %v", sp.name, err)
	}
	return errors.New("no working encoder")
}

func sameOutput(target Panel, panels []Panel) bool {
	for _, p := range panels {
		if p.ID == target.ID && p.Primary == target.Primary && p.Width == target.Width && p.Height == target.Height && p.Left == target.Left && p.Top == target.Top {
			return true
		}
	}
	return false
}

// An idle indirect display can deliver no WGC frames until something moves.
// Show it on a lightweight fixed clock while WGC warms up. The first hardware
// IDR takes over the very same WebRTC track. Never switch back to old pixels.
func withPreview(s *Session, name string, hardware, seed []string, emit videoSink) (int, error) {
	ctx, stop := context.WithCancel(s.ctx)
	defer stop()
	preview, endPreview := context.WithCancel(ctx)
	defer endPreview()
	var mu sync.Mutex
	var clock streamSwitch
	var hardwareFrames int
	var writeErr error
	var primed bool
	var activeSince time.Time
	start := time.Now()
	write := func(main bool) videoSink {
		return func(frame []byte, ts uint32) error {
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil || (!main && clock.hardware) {
				return context.Canceled
			}
			if main && !clock.hardware {
				if !isIDR(frame) {
					return nil
				}
				// WGC can deliver a queued surface from before QSV was
				// initialized. When preview is already live, keep showing it
				// until the next independently decodable refresh.
				if clock.started && !primed {
					primed = true
					return nil
				}
				endPreview()
				s.encoder.Store(name)
			}
			if !main {
				if !sameOutput(s.panel, monitors()) {
					stop()
					return errors.New("display changed")
				}
				if !clock.started {
					s.encoder.Store("GDI · 启动")
				}
				// An idle desktop may never produce a WGC frame. Count a
				// sustained run of changed prediction frames, not idle IDRs,
				// before declaring the hardware path unresponsive.
				if !isIDR(frame) {
					if len(frame) < 1024 {
						activeSince = time.Time{}
					} else if activeSince.IsZero() {
						activeSince = time.Now()
					} else if time.Since(activeSince) > 7*time.Second {
						stop()
						return errors.New("no hardware refresh during motion")
					}
				}
			} else {
				hardwareFrames++
			}
			pts := clock.mapTime(main, ts, time.Since(start))
			err := emit(frame, pts)
			if err != nil {
				writeErr = err
				stop()
			}
			return err
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-preview.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
		if !sameOutput(s.panel, monitors()) {
			stop()
			return
		}
		_, err := streamFF(preview, seed, write(false), 5*time.Second)
		if err != nil && preview.Err() == nil {
			log.Printf("display preview failed: %v", err)
			mu.Lock()
			if !clock.hardware {
				stop()
			}
			mu.Unlock()
		}
	}()
	_, err := streamFF(ctx, hardware, write(true), 0)
	stop()
	<-done
	if writeErr != nil {
		// A dead transport must never trigger another capture process.
		return 1, writeErr
	}
	return hardwareFrames, err
}

// FFmpeg picks an unrelated RTP origin per process. Rebase once at the
// handoff while preserving the original per-frame clock and uint32 wrap.
type streamSwitch struct {
	started, hardware bool
	epoch             time.Duration
	base, first, last uint32
}

func (c *streamSwitch) mapTime(hw bool, pts uint32, now time.Duration) uint32 {
	if !c.started || c.hardware != hw {
		c.base = 0
		if c.started {
			c.base = c.last + max(1, uint32((now-c.epoch).Microseconds()*9/100))
		}
		c.first, c.started, c.hardware = pts, true, hw
	}
	c.last = c.base + pts - c.first
	c.epoch = now
	return c.last
}

func streamFF(ctx context.Context, args []string, emit videoSink, firstTimeout time.Duration) (int, error) {
	udp, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		return 0, e
	}
	defer udp.Close()
	_ = udp.SetReadBuffer(4 << 20)
	dest := "rtp://" + udp.LocalAddr().String() + "?pkt_size=1200"
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := silent(exec.CommandContext(ctx, ffmpeg(), append(args, dest)...))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if e = cmd.Start(); e != nil {
		return 0, e
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); _ = udp.Close(); close(done) }()
	defer func() { cancel(); <-done }()
	buf := make([]byte, 2048)
	var frame []byte
	var dec codecs.H264Packet
	var pkt rtp.Packet
	count := 0
	if firstTimeout > 0 {
		_ = udp.SetReadDeadline(time.Now().Add(firstTimeout))
	}
	for {
		n, _, e := udp.ReadFromUDP(buf)
		if e != nil {
			cancel()
			<-done
			msg := strings.TrimSpace(stderr.String())
			if len(msg) > 450 {
				msg = msg[:450]
			}
			return count, fmt.Errorf("%v %s", e, msg)
		}
		if pkt.Unmarshal(buf[:n]) != nil || pkt.PayloadType != 102 {
			continue
		}
		payload, e := dec.Unmarshal(pkt.Payload)
		if e != nil {
			continue
		}
		frame = append(frame, payload...)
		if len(frame) > 16<<20 {
			return count, errors.New("frame overflow")
		}
		if pkt.Marker && len(frame) > 0 {
			if count == 0 {
				_ = udp.SetReadDeadline(time.Time{})
			}
			count++
			if e = emit(frame, pkt.Timestamp); e != nil {
				return count, e
			}
			frame = frame[:0]
		}
	}
}
