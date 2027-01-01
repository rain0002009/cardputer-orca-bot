package input

import "testing"

func TestTextInputEditingUTF8(t *testing.T) {
	in := NewTextInput(0)
	in.InsertText("你好World")
	if got := in.Value(); got != "你好World" {
		t.Fatalf("Value = %q", got)
	}
	if in.Cursor() != 7 {
		t.Fatalf("Cursor = %d, want 7", in.Cursor())
	}

	// Move left 5 runes to sit right after "你好"
	for i := 0; i < 5; i++ {
		in.HandleKey(KeyEvent{Code: KeyLeft})
	}
	in.HandleKey(KeyEvent{Code: KeyRune, Rune: ' '})
	if got := in.Value(); got != "你好 World" {
		t.Fatalf("after insert space: %q", got)
	}

	// Backspace deletes space
	in.HandleKey(KeyEvent{Code: KeyBackspace})
	if got := in.Value(); got != "你好World" {
		t.Fatalf("after backspace: %q", got)
	}

	// Delete deletes 'W'
	in.HandleKey(KeyEvent{Code: KeyDelete})
	if got := in.Value(); got != "你好orld" {
		t.Fatalf("after delete: %q", got)
	}

	// Home / End
	in.HandleKey(KeyEvent{Code: KeyHome})
	if in.Cursor() != 0 {
		t.Fatalf("Cursor after Home = %d", in.Cursor())
	}
	in.HandleKey(KeyEvent{Code: KeyEnd})
	if in.Cursor() != in.Len() {
		t.Fatalf("Cursor after End = %d", in.Cursor())
	}

	// Ctrl+U clears before cursor
	in.HandleKey(KeyEvent{Code: KeyRune, Rune: 'u', Mods: ModCtrl})
	if in.Value() != "" {
		t.Fatalf("expected empty after Ctrl+U, got %q", in.Value())
	}
}

func TestTextInputMaxLen(t *testing.T) {
	in := NewTextInput(4)
	in.InsertText("abcdef")
	if in.Value() != "abcd" {
		t.Fatalf("Value = %q, want abcd", in.Value())
	}
}
