package main

import (
	"bytes"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"
const videoMTU = 1160

// Every source supplies a presentation timestamp in 90 kHz units, modulo 2^32.
// In particular it is NOT the duration of the next sample: desktop updates may
// be only a few ms apart or several seconds apart, even within the same stream.
type videoSink func(annexB []byte, pts uint32) error

func isIDR(b []byte) bool {
	for i := 2; i+1 < len(b); i++ {
		if b[i-2] == 0 && b[i-1] == 0 && b[i] == 1 && b[i+1]&31 == 5 {
			return true
		}
	}
	return false
}

func h264Writer(write func(*rtp.Packet) error, delayID uint8) videoSink {
	// Reserve space for transport-wide CC, the playout hint, SRTP and the
	// private network's outer headers. Never set an unnegotiated extension.
	p := rtp.NewPacketizerWithOptions(videoMTU, &screenPayloader{}, rtp.NewRandomSequencer(), 90000)
	delay, _ := (rtp.PlayoutDelayExtension{MinDelay: 0, MaxDelay: 0}).Marshal()
	var previous uint32
	started := false
	return func(b []byte, pts uint32) error {
		if started {
			// Unsigned subtraction also covers natural timestamp rollover.
			// Protect the receiver from a repeated or non-monotone source PTS.
			delta := pts - previous
			if delta == 0 || delta > 0x7fffffff {
				delta = 1
			}
			p.SkipSamples(delta)
		}
		started, previous = true, pts
		for _, pkt := range p.Packetize(b, 0) {
			if delayID != 0 {
				if err := pkt.SetExtension(delayID, delay); err != nil {
					return err
				}
			}
			if err := write(pkt); err != nil {
				return err
			}
		}
		return nil
	}
}

// Pion keeps ownership of sequence numbers, timestamps, headers, SPS/PPS
// aggregation and non-picture NALs. The final large slice is by far the most
// common case in desktop video. Fragment it into bounded per-stream scratch
// instead of allocating a fresh MTU-sized buffer for every FU-A packet.
// The write callback consumes a complete frame synchronously. Our NACK
// responder owns its own copy and the congestion pacer is synchronous.
type screenPayloader struct {
	prefix  codecs.H264Payloader
	scratch []byte
	parts   [64][]byte
}

func (p *screenPayloader) Payload(mtu uint16, b []byte) [][]byte {
	const startCode = "\x00\x00\x01"
	m := int(mtu)
	if m < 3 || m > videoMTU || len(b) <= m || len(b) > 64<<10 {
		return p.prefix.Payload(mtu, b)
	}
	// Index uses the platform's forward byte search. A reverse scan of
	// every encoded byte costs more than the allocations it would save.
	i := bytes.Index(b, []byte(startCode))
	for i >= 0 && i <= 1024 {
		delta := bytes.Index(b[i+3:], []byte(startCode))
		if delta < 0 {
			break
		}
		i += delta + 3
	}
	if i < 0 || i > 1024 || i+3 >= len(b) {
		return p.prefix.Payload(mtu, b)
	}
	nalu := b[i+3:]
	typ := nalu[0] & 31
	if len(nalu) <= m || (typ != 1 && typ != 5) || nalu[0]&0x80 != 0 {
		return p.prefix.Payload(mtu, b)
	}
	// Give Pion the real prefix and the last NAL header. This also flushes
	// pending parameter sets even if they came in a separate access unit.
	count := (len(nalu)-2)/(m-2) + 1
	if count > len(p.parts) {
		return p.prefix.Payload(mtu, b)
	}
	head := p.prefix.Payload(mtu, b[:i+4])
	// A legal single-byte VCL NAL always occupies the final payload slot.
	// Fail safely if a future packetizer changes this representation.
	if len(head) == 0 || len(head[len(head)-1]) != 1 || head[len(head)-1][0] != nalu[0] {
		return p.prefix.Payload(mtu, b)
	}
	head = head[:len(head)-1]
	size := len(nalu) - 1 + 2*count
	if cap(p.scratch) < size {
		clear(p.parts[:])
		p.scratch = make([]byte, min(66<<10, max(16<<10, size+size/2)))
	}
	buf, body := p.scratch[:size], nalu[1:]
	var parts [][]byte
	if len(head) == 0 {
		parts = p.parts[:0]
	} else {
		parts = make([][]byte, len(head), len(head)+count)
		copy(parts, head)
	}
	for j := 0; j < count; j++ {
		n := min(m-2, len(body))
		unit := buf[: n+2 : n+2]
		unit[0], unit[1] = nalu[0]&0x60|28, typ
		if j == 0 {
			unit[1] |= 0x80
		}
		if j+1 == count {
			unit[1] |= 0x40
		}
		copy(unit[2:], body[:n])
		parts = append(parts, unit)
		buf, body = buf[n+2:], body[n:]
	}
	return parts
}
