package main

import "encoding/binary"

// Pointer packets use a latest-wins, unordered channel. Button transitions and
// releases use the ordered control channel. "After" identifies the last ordered
// transition a move depends on. Hold at most one future position during jitter.
// Final idle positions are duplicated reliably with the SAME sequence number.
const moveTag byte = 0x4d
const sideMoveTag byte = 0x58
const moveSize = 13

func unpackMove(b []byte) Event {
	return Event{T: "move", Side: b[0] == sideMoveTag, Seq: binary.BigEndian.Uint32(b[1:5]), After: binary.BigEndian.Uint32(b[5:9]),
		X: float64(binary.BigEndian.Uint16(b[9:11])) / 65535,
		Y: float64(binary.BigEndian.Uint16(b[11:13])) / 65535}
}

type inputOrder struct {
	barrier, last uint32
	future        Event
}

func newer(a, b uint32) bool { return a != 0 && (b == 0 || int32(a-b) > 0) }

// Called with Session.inMu held. Version 0 packets and non-positional events
// keep the original wire format and cannot drop a key-up or a wheel delta.
func (o *inputOrder) deliver(e Event, emit func(Event)) {
	if e.Seq == 0 {
		emit(e)
		return
	}
	switch e.T {
	case "move":
		if !newer(e.Seq, o.last) || !newer(e.Seq, e.After) {
			return
		}
		if e.After != o.barrier {
			if newer(e.After, o.barrier) && newer(e.Seq, o.future.Seq) {
				o.future = e
			}
			return
		}
		o.last = e.Seq
		emit(e)
	case "button", "release":
		if !newer(e.Seq, o.barrier) {
			return
		}
		o.barrier = e.Seq
		o.last = e.Seq
		emit(e)
		pending := o.future
		if pending.Seq != 0 && !newer(pending.After, o.barrier) {
			o.future = Event{}
			if pending.After == o.barrier {
				o.deliver(pending, emit)
			}
		}
	default:
		emit(e)
	}
}
