package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFrameTimingBoundedAndCleared(t *testing.T) {
	epoch := time.Now()
	h := &frameTiming{epoch: epoch}
	for i := 0; i < 250; i++ {
		h.nativeAge = uint32(i * 10)
		h.nativeEncode = uint32(2000 + i)
		h.picture(epoch.Add(time.Duration(i)*20*time.Millisecond), 1<<63|uint64(0xf0000000+i)<<16)
	}
	st := map[string]any{}
	h.report(st)
	marks := st["marks"].([][3]int64)
	if len(marks) != 12 || marks[0] != [3]int64{0xf0000000, 0, 2000} || marks[1][1] != 100000 {
		t.Fatal(marks)
	}
	if st["sourceUs"] != uint32(890) || st["encode95"] != uint32(2170) || st["workFrames"] != 180 {
		t.Fatal(st)
	}
	next := map[string]any{}
	h.report(next)
	if len(next) != 0 || h.lastEncode != 0 || h.lastSource != 0 {
		t.Fatal(next)
	}
	h.nativeAge, h.nativeEncode = 0, 0
	h.picture(epoch.Add(10*time.Second), 1<<63|uint64(3)<<16)
	h.report(next)
	if next["marks"].([][3]int64)[0][2] != -1 || marks[0][0] != 0xf0000000 {
		t.Fatal(next)
	}
}

func TestFrameTimingReadback(t *testing.T) {
	epoch := time.Now()
	h := &frameTiming{epoch: epoch}
	ping := []byte(`{"t":"ping","time":43.5,"bench":true,"meters":{"Played":57,"Decoded":59,"Width":1554,"Height":1080,"Decode":-1,"RTT":12,"Callback95":50},"text":"test marker"}`)
	got := string(h.ping(ping, epoch.Add(time.Second)))
	if !json.Valid([]byte(got)) || !strings.Contains(got, `"clock":1000000`) || !strings.Contains(got, `"time":43.5`) ||
		strings.Contains(got, "marker") || strings.Contains(got, "meters") || h.viewer.Played != 57 || h.viewer.Callback95 != 50 {
		t.Fatal(got, h.viewer)
	}
	for _, data := range []string{
		`{"t":"ping","time":3,"meters":{"Played":1,"Width":1554,"Height":1080}}`,
		`{"t":"ping","time":3,"meters":{"Played":99999,"Width":1554,"Height":1080}}`,
		`{"t":"ping","time":3,"meters":{"Played":1,"Width":1554,"Height":1080,"LossBP":10001}}`,
		`{"t":"ping","time":3,"meters":{"Played":1,"Width":1554,"Height":1080,"Callback95":10001}}`,
	} {
		now := epoch.Add(1050 * time.Millisecond)
		if strings.Contains(data, "99999") || strings.Contains(data, "10001") {
			now = epoch.Add(2 * time.Second)
		}
		h.ping([]byte(data), now)
		if h.viewer.Played != 57 {
			t.Fatal(h.viewer)
		}
	}
}
