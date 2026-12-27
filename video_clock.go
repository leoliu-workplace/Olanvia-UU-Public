package main

import (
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
	p := rtp.NewPacketizerWithOptions(videoMTU, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)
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
