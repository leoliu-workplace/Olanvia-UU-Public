package main

import (
	"reflect"
	"strings"
	"testing"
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
	sendUnicodeText(text, func(batch []keyboardInput) int {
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
	sendUnicodeText(strings.Repeat("文", 90), func(batch []keyboardInput) int {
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
	sendUnicodeText("", func([]keyboardInput) int { t.Fatal("empty input sent"); return 0 })
}
