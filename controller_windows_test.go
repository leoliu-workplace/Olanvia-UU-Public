package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// Test doubles only. None of these cases send keys to the desktop.
func TestWindowsLocalKeyBoundary(t *testing.T) {
	var moves [][2]int
	var buttons []uint32
	var keys []keyboardInput
	input := windowsController(Panel{Left: -2360, Top: 0, Width: 2360, Height: 1640},
		func(x, y int) { moves = append(moves, [2]int{x, y}) },
		func(f uint32, _ int32) { buttons = append(buttons, f) },
		func(k, scan uint16, flags uint32) {
			keys = append(keys, keyboardInput{VK: k, Scan: scan, Flags: flags})
		},
		func([]keyboardInput) int { t.Fatal("unexpected text"); return 0 })
	up := Event{T: "key", Code: "ControlRight"}
	mouseUp := Event{T: "button", B: 2, X: 1, Y: 1}
	input(up)
	input(mouseUp)
	input(Event{T: "release"})
	if len(moves)+len(keys)+len(buttons) != 0 {
		t.Fatal("unrelated input changed")
	}
	input(Event{T: "key", Code: "ControlRight", Down: true})
	input(Event{T: "button", B: 2, Down: true, X: 1, Y: 1})
	input(Event{T: "move", X: 0, Y: 0})
	input(Event{T: "release"})
	input(up)
	input(mouseUp)
	input(Event{T: "release"})
	if !reflect.DeepEqual(moves, [][2]int{{-1, 1639}, {-2360, 0}}) || !reflect.DeepEqual(buttons, []uint32{8, 16}) {
		t.Fatal("unexpected duplicate release or incorrect extended display coordinates")
	}
	if !reflect.DeepEqual(keys, []keyboardInput{{VK: 163, Flags: 1}, {VK: 163, Flags: 3}}) {
		t.Fatal("incorrect modifier release")
	}
}

func TestWindowsUnicodeTextBatches(t *testing.T) {
	text := strings.Repeat("中", 31) + "🖥️" + strings.Repeat("abc中文🧩", 130)
	var got []uint16
	calls := 0
	new(windowsInputBatch).sendUnicodeText(text, func(batch []keyboardInput) int {
		if len(batch) > 64 || len(batch)%2 != 0 || len(batch) == 0 {
			t.Fatal("unexpected batch length")
		}
		calls++
		for i := 0; i < len(batch); i += 2 {
			a, b := batch[i], batch[i+1]
			if a.Type != 1 || b.Type != 1 || a.Flags != 4 || b.Flags != 6 || a.Scan != b.Scan || a.VK != 0 || b.VK != 0 {
				t.Fatal("invalid key pair")
			}
			got = append(got, a.Scan)
		}
		if last := got[len(got)-1]; last >= 0xd800 && last <= 0xdbff {
			t.Fatal("split surrogate pair")
		}
		return len(batch)
	})
	if string(utf16.Decode(got)) != text || calls > 32 {
		t.Fatal("text altered or excess calls")
	}
	var partial []int
	new(windowsInputBatch).sendUnicodeText(strings.Repeat("文", 90), func(batch []keyboardInput) int {
		partial = append(partial, len(batch))
		if len(partial) == 1 {
			return 3
		}
		if len(batch) != 1 || batch[0].Flags != 6 {
			t.Fatal("unexpected partial retry")
		}
		return 1
	})
	if !reflect.DeepEqual(partial, []int{64, 1}) {
		t.Fatal("partial insertion must not replay text")
	}
	new(windowsInputBatch).sendUnicodeText("", func([]keyboardInput) int { t.Fatal("empty input sent"); return 0 })
}

func TestMobileTapAndReceipts(t *testing.T) {
	var calls [][]keyboardInput
	accepted := -1
	send := func(input []keyboardInput) int {
		calls = append(calls, append([]keyboardInput(nil), input...))
		if accepted >= 0 {
			n := accepted
			accepted = -1
			return n
		}
		return len(input)
	}
	s := &Session{ctx: context.Background(), opt: Request{Keyboard: 1}}
	s.setInput(windowsController(Panel{}, nil, nil, func(uint16, uint16, uint32) {}, send))
	var replies []string
	reply := func(b []byte) { replies = append(replies, string(b)) }
	event := func(wire string) { s.receive([]byte(wire), reply) }
	event("{\"t\":\"tap\",\"code\":\"KeyC\",\"mods\":3,\"inputID\":4}")
	if len(calls) != 1 || len(calls[0]) != 6 || len(replies) != 1 || replies[0] != "{\"t\":\"input\",\"inputID\":4,\"ok\":true}" {
		t.Fatalf("tap receipt shape %v", replies)
	}
	for i, k := range []uint16{162, 160, 67, 67, 160, 162} {
		v := calls[0][i]
		if v.VK != k || v.Type != 1 || (v.Flags&2 != 0) != (i >= 3) {
			t.Fatal("modifier order")
		}
	}
	calls = nil
	accepted = 1
	event("{\"t\":\"tap\",\"code\":\"ArrowRight\",\"mods\":8,\"inputID\":5}")
	if len(calls) != 2 || len(calls[1]) != 1 || calls[1][0].VK != 91 || calls[1][0].Flags != 3 ||
		replies[1] != "{\"t\":\"input\",\"inputID\":5,\"ok\":false}" {
		t.Fatal("modifier repair or failure receipt")
	}
	calls = nil
	event("{\"t\":\"text\",\"text\":\"输入🧭\",\"inputID\":6}")
	if len(calls) != 1 || len(calls[0]) != 8 || replies[2] != "{\"t\":\"input\",\"inputID\":6,\"ok\":true}" {
		t.Fatal("Unicode receipt contained extra data")
	}
	accepted = 0
	event("{\"t\":\"text\",\"text\":\"private\",\"inputID\":7}")
	if replies[3] != "{\"t\":\"input\",\"inputID\":7,\"ok\":false}" {
		t.Fatal("OS rejection was not reported")
	}
	s.setInput(nil)
	event("{\"t\":\"text\",\"text\":\"warmup\",\"inputID\":8}")
	if replies[4] != "{\"t\":\"input\",\"inputID\":8,\"ok\":false}" {
		t.Fatal("warmup input")
	}
}

func TestKeyboardWireGuards(t *testing.T) {
	actions := 0
	replies := 0
	s := &Session{ctx: context.Background(), opt: Request{Keyboard: 1}}
	s.setInput(func(e Event) { actions++; e.confirm(true) })
	reply := func([]byte) { replies++ }
	for _, wire := range []string{
		"{\"t\":\"tap\",\"code\":\"KeyX\",\"mods\":16,\"inputID\":3}",
		"{\"t\":\"tap\",\"code\":\"KeyX\"}",
		"{\"t\":\"tap\",\"code\":\"KeyX\",\"seq\":4,\"inputID\":3}",
		"{\"t\":\"tap\",\"code\":\"KeyX\",\"text\":\"ignored\",\"inputID\":3}",
	} {
		s.receive([]byte(wire), reply)
	}
	tap := []byte("{\"t\":\"tap\",\"code\":\"KeyX\",\"inputID\":3}")
	s.receiveChannel(tap, reply, false)
	s.opt.View = true
	s.receive(tap, reply)
	s.receive([]byte("{\"t\":\"text\",\"text\":\"q\",\"inputID\":4}"), reply)
	s.opt.View = false
	s.opt.Keyboard = 0
	s.receive(tap, reply)
	if actions != 0 || replies != 0 {
		t.Fatal("non-negotiated or read-only control")
	}
	s.receive([]byte("{\"t\":\"text\",\"text\":\"legacy\",\"inputID\":4}"), reply)
	if actions != 1 || replies != 0 {
		t.Fatal("legacy text format broken")
	}
}

func TestWindowsTapRepair(t *testing.T) {
	for n := 0; n <= 10; n++ {
		var down = map[uint16]bool{}
		writes := 0
		ok := new(windowsInputBatch).windowsTap(Event{Code: "ArrowRight", Modifiers: 15}, nil, func(in []keyboardInput) int {
			writes++
			if writes == 1 {
				in = in[:n]
			}
			for _, k := range in {
				if k.Flags&2 == 0 {
					if writes > 1 || down[k.VK] {
						t.Fatal("unexpected repeat")
					}
					down[k.VK] = true
				} else {
					if !down[k.VK] {
						t.Fatal("unrelated release")
					}
					delete(down, k.VK)
				}
			}
			return len(in)
		})
		if ok != (n == 10) || len(down) > 0 {
			t.Fatalf("partial %d", n)
		}
	}
	held := map[uint16]uint32{162: 0}
	if !new(windowsInputBatch).windowsTap(Event{Code: "KeyA", Modifiers: 1}, held, func(b []keyboardInput) int {
		if len(b) != 2 || b[0].VK != 65 {
			t.Fatal("held Ctrl touched")
		}
		return len(b)
	}) {
		t.Fatal("tap failed")
	}
	for _, bad := range []string{"MetaLeft", "ShiftRight", "FakeKey", "ControlLeft"} {
		if new(windowsInputBatch).windowsTap(Event{Code: bad}, nil, nil) {
			t.Fatal("unrecognized tap accepted")
		}
	}
}

func TestWindowsInputDoesNotBlockControl(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{ctx: ctx, cancel: cancel, opt: Request{Keyboard: 1}}
	gate := make(chan struct{})
	seen := make(chan string, 9)
	s.startWindowsInput(func(e Event) {
		seen <- e.T
		if e.T == "text" {
			<-gate
		}
		e.confirm(true)
	})
	defer func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
		s.close()
	}()
	ack := make(chan string, 2)
	s.receive([]byte("{\"t\":\"text\",\"text\":\"a\",\"inputID\":1}"), func(b []byte) { ack <- string(b) })
	check := func(kind string) {
		select {
		case x := <-seen:
			if x != kind {
				t.Fatalf("got %q expected %q", x, kind)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing %q", kind)
		}
	}
	check("text")
	advanced := make(chan struct{})
	go func() {
		for i := 0; i < 300; i++ {
			s.push(Event{T: "move", X: float64(i) / 300})
		}
		s.push(Event{T: "button", Down: true})
		s.push(Event{T: "move"})
		s.push(Event{T: "button"})
		s.receive([]byte("{\"t\":\"ping\"}"), func(b []byte) {})
		close(advanced)
	}()
	select {
	case <-advanced:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("slow edit stalled the input channel")
	}
	select {
	case <-ack:
		t.Fatal("acknowledged before OS submission")
	default:
	}
	close(gate)
	for _, kind := range []string{"move", "button", "move", "button"} {
		check(kind)
	}
	select {
	case b := <-ack:
		if b != "{\"t\":\"input\",\"inputID\":1,\"ok\":true}" {
			t.Fatal("invalid delayed receipt")
		}
	case <-time.After(time.Second):
		t.Fatal("missing delayed receipt")
	}
	s.close()
	check("release")
}

func TestInputScratchCleared(t *testing.T) {
	var batch windowsInputBatch
	empty := windowsInputBatch{}
	for _, partial := range []bool{false, true} {
		write := func(v []keyboardInput) int {
			if partial {
				return 1
			}
			return len(v)
		}
		batch.sendUnicodeText("a中🙂", write)
		if batch != empty {
			t.Fatal("Unicode retained after submit")
		}
		batch.windowsTap(Event{Code: "ArrowRight", Modifiers: 15}, nil, write)
		if batch != empty {
			t.Fatal("tap retained after submit")
		}
	}
}
