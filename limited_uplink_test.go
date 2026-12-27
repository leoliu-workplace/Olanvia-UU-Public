//go:build (darwin && maclab) || (windows && linklab)

package main

import (
	"log"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
)

// Used only by the opt-in synthetic timing binaries. This packet queue is
// local to the single lab peer connection and cannot change the system route,
// firewall, Tailscale settings, another application or an installed session.
type labDatagram struct {
	buf     []byte
	dst     net.Addr
	release time.Time
}
type labLink struct {
	net.PacketConn
	mu    sync.Mutex
	free  time.Time
	queue chan labDatagram
	rx    chan labDatagram
	done  chan struct{}
	once  sync.Once
}

// The impairment must survive an adaptive change of resolution. Otherwise
// a renegotiation would accidentally reset the queue to the fast link.
var labEpoch atomic.Pointer[time.Time]
var constrainedStart = os.Getenv("OLANVIA_LAB_EARLY") == "1"
var repeatLabLink = os.Getenv("OLANVIA_LAB_CYCLES") == "1"
var labCellDelay = os.Getenv("OLANVIA_LAB_RADIO") == "1"
var labWiFiDelay = os.Getenv("OLANVIA_LAB_WIFI") == "1"
var labTrace = os.Getenv("OLANVIA_LAB_TRACE") == "1"

func labFeedback(s *Session, report *rtcp.TransportLayerCC, delivered int) {
	epoch := labEpoch.Load()
	if !labTrace || epoch == nil {
		return
	}
	ms := time.Since(*epoch).Milliseconds()
	if ms < 7700 || ms > 11800 {
		return
	}
	log.Printf("transport ms=%d rate=%d count=%d recv=%d deliveryK=%d nack=%d repair=%d", ms,
		s.rate.Load(), report.PacketStatusCount, len(report.RecvDeltas), delivered/1000, s.nack.Load(), s.omittedRepairs.Load())
}

var labCapacity = func() int {
	n, err := strconv.Atoi(os.Getenv("OLANVIA_LINK_KBPS"))
	if err != nil || n < 1200 || n > 32000 {
		return 7_600_000
	}
	return n * 1000
}()

func startLabClock(s *Session) {
	if s.opt.Panel == "link" {
		now := time.Now()
		labEpoch.CompareAndSwap(nil, &now)
	}
}
func labUplink(conn net.PacketConn, s *Session) net.PacketConn {
	if s.opt.Panel != "link" || os.Getenv("OLANVIA_LAB_DIRECT") == "1" {
		return conn
	}
	n := 512
	if labCellDelay || labWiFiDelay {
		n = 2048
	}
	l := &labLink{PacketConn: conn, queue: make(chan labDatagram, n), done: make(chan struct{})}
	if labCellDelay || labWiFiDelay {
		l.rx = make(chan labDatagram, 1024)
		go l.receive()
	}
	go l.transmit()
	return l
}

// Fictional mobile link, in both directions. Periodically increase the
// in-flight time without adding to the serialization queue or dropping data.
// Keeping the slope below one and retaining FIFO avoids artificial reordering.
func radioDelay(age time.Duration) time.Duration {
	const floor = 50 * time.Millisecond
	const peak = 270 * time.Millisecond
	if age < 10*time.Second {
		return floor
	}
	t := (age - 10*time.Second) % (12 * time.Second)
	switch {
	case t < time.Second:
		return floor + (peak-floor)*t/time.Second
	case t < 2*time.Second:
		return peak
	case t < 4*time.Second:
		return peak - (peak-floor)*(t-2*time.Second)/(2*time.Second)
	default:
		return floor
	}
}

// Deterministic short service interruptions in the test peer only. Model
// packets waiting for the next TX opportunity, with no reordering. This is
// an A/B stress case, not a trace or an estimate for any actual access point.
func wifiDelay(age time.Duration) time.Duration {
	if age < 0 {
		age = 0
	}
	var hold time.Duration
	for _, gate := range [...]struct{ every, length time.Duration }{
		{113 * time.Millisecond, 9 * time.Millisecond},
		{467 * time.Millisecond, 26 * time.Millisecond},
		{2231 * time.Millisecond, 64 * time.Millisecond},
		{7211 * time.Millisecond, 112 * time.Millisecond},
	} {
		if t := age % gate.every; t >= gate.every-gate.length {
			hold = max(hold, gate.every-t)
		}
	}
	return 4*time.Millisecond + hold
}

func labPropagation(now time.Time) time.Duration {
	if labWiFiDelay {
		if t := labEpoch.Load(); t != nil {
			return wifiDelay(now.Sub(*t))
		}
		return wifiDelay(0)
	}
	if !labCellDelay {
		return 0
	}
	if t := labEpoch.Load(); t != nil {
		return radioDelay(now.Sub(*t))
	}
	return radioDelay(0)
}

// Read continuously so that delaying one inbound packet does not prevent
// timestamping the next. Inbound traffic includes control and RTCP feedback.
func (l *labLink) receive() {
	defer close(l.rx)
	buf := make([]byte, 65536)
	for {
		n, src, err := l.PacketConn.ReadFrom(buf)
		if err != nil {
			return
		}
		now := time.Now()
		select {
		case l.rx <- labDatagram{append([]byte(nil), buf[:n]...), src, now.Add(labPropagation(now))}:
		case <-l.done:
			return
		default:
		}
	}
}

func (l *labLink) ReadFrom(b []byte) (int, net.Addr, error) {
	if l.rx == nil {
		return l.PacketConn.ReadFrom(b)
	}
	select {
	case <-l.done:
		return 0, nil, net.ErrClosed
	case p, ok := <-l.rx:
		if !ok {
			return 0, nil, net.ErrClosed
		}
		if wait := time.Until(p.release); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-l.done:
				timer.Stop()
				return 0, nil, net.ErrClosed
			case <-timer.C:
			}
		}
		return copy(b, p.buf), p.dst, nil
	}
}

func (l *labLink) WriteTo(b []byte, dst net.Addr) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	capacity := 32_000_000
	if epoch := labEpoch.Load(); epoch != nil {
		age := now.Sub(*epoch)
		if repeatLabLink {
			age %= 90 * time.Second
		}
		if (constrainedStart || age >= 8*time.Second) && age < 28*time.Second {
			capacity = labCapacity
		}
	} else if constrainedStart {
		capacity = labCapacity
	}
	start := l.free
	if start.Before(now) {
		start = now
	}
	finish := start.Add(time.Second * time.Duration(8*(len(b)+56)) / time.Duration(capacity))
	// Saturation is observed by WebRTC as a late or missing packet. Never
	// allocate memory or introduce sender backpressure after the queue fills.
	if finish.Sub(now) > 135*time.Millisecond {
		return len(b), nil
	}
	select {
	case l.queue <- labDatagram{append([]byte(nil), b...), dst, finish.Add(labPropagation(finish))}:
		l.free = finish
	case <-l.done:
		return 0, net.ErrClosed
	default:
	}
	return len(b), nil
}
func (l *labLink) transmit() {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		select {
		case <-l.done:
			return
		case p := <-l.queue:
			if delay := time.Until(p.release); delay > 0 {
				timer.Reset(delay)
				select {
				case <-l.done:
					return
				case <-timer.C:
				}
			}
			if _, err := l.PacketConn.WriteTo(p.buf, p.dst); err != nil {
				return
			}
		}
	}
}
func (l *labLink) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.PacketConn.Close()
}
