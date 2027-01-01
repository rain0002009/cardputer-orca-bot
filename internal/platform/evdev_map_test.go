package platform

import (
	"testing"

	"github.com/wuji/cardputer-orca-bot/internal/input"
)

func TestEvdevDecoderKeysAndModifiers(t *testing.T) {
	var dec EvdevDecoder

	// Lowercase 'a'
	ev, ok := dec.Decode(EvTypeKey, KeyA, 1)
	if !ok || ev.Key.Code != input.KeyRune || ev.Key.Rune != 'a' {
		t.Fatalf("unexpected event for 'a': %+v ok=%v", ev, ok)
	}

	// Shift + '1' -> '!'
	dec.Decode(EvTypeKey, KeyLeftShift, 1)
	ev, ok = dec.Decode(EvTypeKey, Key1, 1)
	if !ok || ev.Key.Rune != '!' || ev.Key.Mods&input.ModShift == 0 {
		t.Fatalf("unexpected Shift+1: %+v ok=%v", ev, ok)
	}
	dec.Decode(EvTypeKey, KeyLeftShift, 0)

	// Ctrl + R -> refresh shortcut
	dec.Decode(EvTypeKey, KeyLeftCtrl, 1)
	ev, ok = dec.Decode(EvTypeKey, KeyR, 1)
	if !ok || ev.Key.Rune != 'r' || ev.Key.Mods&input.ModCtrl == 0 {
		t.Fatalf("unexpected Ctrl+R: %+v ok=%v", ev, ok)
	}
	dec.Decode(EvTypeKey, KeyLeftCtrl, 0)

	// Arrow & Help & Delete
	for code, want := range map[uint16]input.KeyCode{
		KeyUp:       input.KeyUp,
		KeyDown:     input.KeyDown,
		KeyLeft:     input.KeyLeft,
		KeyRight:    input.KeyRight,
		KeyDelete:   input.KeyDelete,
		KeyPageUp:   input.KeyPageUp,
		KeyPageDown: input.KeyPageDown,
		KeyHelp:     input.KeyHelp,
		KeyF1:       input.KeyF1,
		KeyEsc:      input.KeyEscape,
	} {
		ev, ok := dec.Decode(EvTypeKey, code, 1)
		if !ok || ev.Key.Code != want {
			t.Errorf("code %d -> got %+v (ok=%v), want %v", code, ev, ok, want)
		}
	}
}

func TestParseTTYBytes(t *testing.T) {
	raw := []byte("\x1b[A\x1b[3~\x1bOP\x12你好\r")
	evs := ParseTTYBytes(raw)
	if len(evs) != 7 {
		t.Fatalf("got %d events: %+v", len(evs), evs)
	}
	if evs[0].Key.Code != input.KeyUp {
		t.Errorf("ev[0] = %+v, want Up", evs[0])
	}
	if evs[1].Key.Code != input.KeyDelete {
		t.Errorf("ev[1] = %+v, want Delete", evs[1])
	}
	if evs[2].Key.Code != input.KeyF1 {
		t.Errorf("ev[2] = %+v, want F1", evs[2])
	}
	if evs[3].Key.Rune != 'r' || evs[3].Key.Mods&input.ModCtrl == 0 {
		t.Errorf("ev[3] = %+v, want Ctrl+R", evs[3])
	}
	if evs[4].Key.Rune != '你' || evs[5].Key.Rune != '好' {
		t.Errorf("ev[4..5] = %+v %+v, want 你好", evs[4], evs[5])
	}
	if evs[6].Key.Code != input.KeyEnter {
		t.Errorf("ev[6] = %+v, want Enter", evs[6])
	}
}
