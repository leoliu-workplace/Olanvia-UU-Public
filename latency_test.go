package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

func TestVideoClockSparseFramesAndRollover(t *testing.T) {
	for _, id := range []uint8{0, 6} {
		var stamps []uint32
		var previous uint16
		var packetCount int
		write := h264Writer(func(p *rtp.Packet) error {
			packetCount++
			if packetCount > 1 && p.SequenceNumber != previous+1 {
				t.Fatal("non-sequential packet")
			}
			previous = p.SequenceNumber
			if id == 0 && p.Extension {
				t.Fatal("extension not negotiated")
			}
			if id != 0 {
				var hint rtp.PlayoutDelayExtension
				if hint.Unmarshal(p.GetExtension(id)) != nil || hint.MinDelay != 0 || hint.MaxDelay != 0 {
					t.Fatal("incorrect playout hint")
				}
			}
			if p.Marker {
				stamps = append(stamps, p.Timestamp)
			}
			return nil
		}, id)
		buf := make([]byte, 4900)
		copy(buf, []byte{0, 0, 0, 1, 0x65, 1})
		initial := uint32(math.MaxUint32 - 2500)
		input := []uint32{0, 1500, 3000, 42113, 43500, 74500, 74500, 73900}
		for _, pts := range input {
			if err := write(buf, initial+pts); err != nil {
				t.Fatal(err)
			}
		}
		if len(stamps) != len(input) || packetCount <= len(input) {
			t.Fatal("packetization failed", stamps)
		}
		for i := 1; i < len(stamps); i++ {
			want := input[i] - input[i-1]
			if i >= 6 {
				want = 1
			}
			if got := stamps[i] - stamps[i-1]; got != want {
				t.Fatalf("frame %d interval %d, expected %d", i, got, want)
			}
		}
	}
}

func TestMotionChannelOrdering(t *testing.T) {
	var o inputOrder
	var seq []uint32
	emit := func(e Event) { seq = append(seq, e.Seq) }
	for _, e := range []Event{
		{T: "move", Seq: 2}, {T: "move", Seq: 1}, {T: "move", Seq: 2},
		{T: "move", Seq: 5, After: 3}, {T: "move", Seq: 4, After: 3},
		{T: "button", Down: true, Seq: 3}, {T: "move", Seq: 6, After: 3},
		{T: "button", Seq: 8}, {T: "move", Seq: 7, After: 3}, {T: "move", Seq: 9, After: 8},
		{T: "release", Seq: 10}, {T: "move", Seq: 9, After: 8}, {T: "move", Seq: 11, After: 10},
	} {
		o.deliver(e, emit)
	}
	if !slices.Equal(seq, []uint32{2, 3, 5, 6, 8, 9, 10, 11}) {
		t.Fatalf("received %v", seq)
	}
}

func TestFutureMoveDoesNotRaceButtonOrRelease(t *testing.T) {
	var o inputOrder
	var order []uint32
	emit := func(e Event) { order = append(order, e.Seq) }
	for _, e := range []Event{
		{T: "move", Seq: 6, After: 5}, {T: "move", Seq: 4, After: 2},
		{T: "button", Seq: 2, Down: true}, {T: "button", Seq: 5},
		{T: "move", Seq: 6, After: 5}, {T: "move", Seq: 8, After: 7},
		{T: "release", Seq: 9}, {T: "move", Seq: 10, After: 9},
	} {
		o.deliver(e, emit)
	}
	if !slices.Equal(order, []uint32{2, 5, 6, 9, 10}) {
		t.Fatalf("incorrect order %v", order)
	}
	if o.future.Seq != 0 {
		t.Fatal("stale predicted state")
	}
}
func TestInputPacketCompatibilityAndFinalCorrection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out []Event
	s := &Session{ctx: ctx, opt: Request{InputVersion: 1, View: true}, control: func(e Event) { out = append(out, e) }}
	b := make([]byte, moveSize)
	b[0] = moveTag
	binary.BigEndian.PutUint32(b[1:], 1)
	binary.BigEndian.PutUint16(b[9:], 65535)
	binary.BigEndian.PutUint16(b[11:], 32768)
	s.receive(b, nil)
	s.opt.View = false
	s.receive(b[:12], nil)
	s.receive(append(b, 0), nil)
	s.opt.InputVersion = 0
	s.receive(b, nil)
	if len(out) != 0 {
		t.Fatal("unexpected input accepted")
	}
	s.opt.InputVersion = 1
	s.receive(b, nil)
	s.receive(b, nil)
	if len(out) != 1 || out[0].T != "move" || out[0].X != 1 || math.Abs(out[0].Y-.5) > 0.00001 {
		t.Fatal(out)
	}
	// A reliable last-position correction can also be the first copy received.
	binary.BigEndian.PutUint32(b[1:], 4)
	s.receive(b, nil)
	binary.BigEndian.PutUint32(b[1:], 3)
	s.receive(b, nil)
	if len(out) != 2 || out[1].Seq != 4 {
		t.Fatal(out)
	}
}
func TestMotionWrap(t *testing.T) {
	o := inputOrder{last: math.MaxUint32 - 1, barrier: math.MaxUint32 - 2}
	var out []uint32
	for _, s := range []uint32{math.MaxUint32, 1, math.MaxUint32, 2} {
		o.deliver(Event{T: "move", Seq: s, After: o.barrier}, func(e Event) { out = append(out, e.Seq) })
	}
	if !slices.Equal(out, []uint32{math.MaxUint32, 1, 2}) {
		t.Fatal(out)
	}
}

func TestScreenFragmentsMatchPion(t *testing.T) {
	const mtu = videoMTU - 12
	var ref codecs.H264Payloader
	var fast screenPayloader
	test := func(frame []byte) {
		t.Helper()
		original := bytes.Clone(frame)
		want, got := ref.Payload(mtu, frame), fast.Payload(mtu, frame)
		if len(got) != len(want) || !bytes.Equal(frame, original) {
			t.Fatal("bad count or source mutation", len(got), len(want))
		}
		for i, w := range want {
			if !bytes.Equal(got[i], w) || len(got[i]) > mtu {
				t.Fatal("fragment mismatch", len(frame), i)
			}
		}
	}
	for _, n := range []int{0, 1, mtu - 1, mtu, mtu + 1, 2 * (mtu - 2), 2*(mtu-2) + 1, 12000, 48000, 65528, 65536, 128000} {
		body := bytes.Repeat([]byte{0x55}, n)
		for _, head := range [][]byte{{0, 0, 1, 0x41}, {0, 0, 0, 1, 0x65}, {0, 0, 1, 9, 16, 0, 0, 1, 0x41}, {0, 0, 1, 0x67, 12, 0, 0, 1, 0x68, 4, 0, 0, 0, 1, 0x65}, {0, 0, 1, 0x06}, {0x41}} {
			frame := append(bytes.Clone(head), body...)
			test(frame)
			test(append(frame, 0, 0, 1, 0x09, 16))
		}
		test([]byte{0, 0, 1, 0x67, 55})
		test([]byte{0, 0, 1, 0x68, 99})
		test(append([]byte{0, 0, 1, 0x65}, body...))
	}
	// Keep both payloaders alive across changes of size and NAL layout.
	// The generated sequence includes parameter sets on preceding calls,
	// escaped start codes inside slices, and frames outside the fast path.
	random := rand.New(rand.NewPCG(123, 456))
	for i := 0; i < 1000; i++ {
		switch i % 19 {
		case 0:
			test([]byte{0, 0, 0, 1, 0x67, 55})
			continue
		case 1:
			test([]byte{0, 0, 1, 0x68, 99})
			continue
		}
		data := bytes.Repeat([]byte{0x5e}, 32+random.IntN(130000))
		copy(data, []byte{0, 0, 0, 1, 9, 16, 0, 0, 1, 0x41})
		switch i % 19 {
		case 2:
			data[9] = 0x65
		case 3:
			copy(data, []byte{0, 0, 1, 0x67, 12, 0, 0, 1, 0x68, 4, 0, 0, 0, 1, 0x65})
		case 4:
			data = append(data, 0, 0, 1, 0x06, 1)
		case 5:
			data[9] = 0x0c
		case 6:
			copy(data[10+random.IntN(len(data)-15):], []byte{0, 0, 3, 1})
		case 7:
			copy(data[10+random.IntN(len(data)-15):], []byte{0, 0, 1, 0x41})
		}
		test(data)
	}
	if cap(fast.scratch) > 66<<10 {
		t.Fatal("frame scratch exceeded its limit")
	}
}

func BenchmarkScreenPackets(b *testing.B) {
	for _, size := range []int{900, 12000, 48000, 120000} {
		data := bytes.Repeat([]byte{0x5e}, size)
		copy(data, []byte{0, 0, 0, 1, 9, 16, 0, 0, 1, 0x41})
		benchmarkScreenPackets(b, data)
	}
}

func benchmarkScreenPackets(b *testing.B, data []byte) {
	for _, impl := range []struct {
		name string
		p    rtp.Payloader
	}{{"Pion", &codecs.H264Payloader{}}, {"Olanvia", &screenPayloader{}}} {
		b.Run(strconv.Itoa(len(data))+"/"+impl.name, func(b *testing.B) {
			source := rtp.NewPacketizerWithOptions(videoMTU, impl.p, rtp.NewRandomSequencer(), 90000)
			delay, _ := (rtp.PlayoutDelayExtension{}).Marshal()
			b.ReportAllocs()
			b.SetBytes(int64(len(data)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				for _, p := range source.Packetize(data, 1500) {
					if err := p.SetExtension(6, delay); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
