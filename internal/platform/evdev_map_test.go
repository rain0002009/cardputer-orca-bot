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

func TestEvdevDecoderCardputerZeroSymLayer(t *testing.T) {
	dec := NewEvdevDecoder(EvdevLayoutCardputerZero)

	// Verify all 32 SYM-layer keycodes from /usr/share/keymaps/tca8418_keypad_m5stack_keymap.map
	symCases := map[uint16]rune{
		KeyLeftBrace:        '!',
		KeyRightBrace:       '@',
		KeySemicolon:        '#',
		KeyApostrophe:       '$',
		KeyGrave:            '%',
		KeyBackslash:        '^',
		KeyComma:            '&',
		KeyDot:              '*',
		KeySlash:            '(',
		KeyKPJPComma:        ')',
		KeyKPAsterisk:       '~',
		KeyNumLock:          '`',
		KeyScrollLock:       '_',
		KeyKP7:              '-',
		KeyKP8:              '+',
		KeyKP9:              '=',
		KeyKPMinus:          '[',
		KeyKP4:              ']',
		KeyKP5:              '{',
		KeyKP6:              '}',
		KeyKP1:              ';',
		KeyKP2:              ':',
		KeyKP3:              '\'',
		KeyKP0:              '"',
		KeyKPDot:            '<',
		KeyZenkakuHankaku:   '>',
		Key102nd:            '\\',
		KeyRO:               '|',
		KeyKatakana:         ',',
		KeyHiragana:         '.',
		KeyHenkan:           '/',
		KeyKatakanaHiragana: '?',
	}

	for code, want := range symCases {
		ev, ok := dec.Decode(EvTypeKey, code, 1)
		if !ok || ev.Key.Code != input.KeyRune || ev.Key.Rune != want {
			t.Errorf("tca8418c SYM code %d -> got %+v (ok=%v), want rune %q", code, ev, ok, want)
		}
	}

	// Verify typing a full proxy URL like "192.168.1.2:7890" works on tca8418c
	seq := []uint16{Key1, Key9, Key2, KeyHiragana, Key1, Key6, Key8, KeyHiragana, Key1, KeyHiragana, Key2, KeyKP2, Key7, Key8, Key9, Key0}
	var got []rune
	for _, code := range seq {
		ev, ok := dec.Decode(EvTypeKey, code, 1)
		if !ok || ev.Key.Code != input.KeyRune {
			t.Fatalf("expected rune for code %d, got %+v ok=%v", code, ev, ok)
		}
		got = append(got, ev.Key.Rune)
	}
	if string(got) != "192.168.1.2:7890" {
		t.Fatalf("typed proxy = %q, want %q", string(got), "192.168.1.2:7890")
	}

	// Standard USB keyboard layout remains unchanged
	std := NewEvdevDecoder(EvdevLayoutStandard)
	if ev, ok := std.Decode(EvTypeKey, KeyDot, 1); !ok || ev.Key.Rune != '.' {
		t.Fatalf("standard KeyDot -> %+v ok=%v, want '.'", ev, ok)
	}
	if ev, ok := std.Decode(EvTypeKey, KeySlash, 1); !ok || ev.Key.Rune != '/' {
		t.Fatalf("standard KeySlash -> %+v ok=%v, want '/'", ev, ok)
	}
	if ev, ok := std.Decode(EvTypeKey, KeyKP2, 1); !ok || ev.Key.Rune != '2' {
		t.Fatalf("standard KeyKP2 -> %+v ok=%v, want '2'", ev, ok)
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
