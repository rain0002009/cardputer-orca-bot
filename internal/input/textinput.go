package input

import "unicode"

// TextInput manages editable UTF-8 text with a rune cursor.
type TextInput struct {
	runes  []rune
	cursor int
	maxLen int
}

// NewTextInput creates a text buffer with an optional maximum rune count (0 = unlimited).
func NewTextInput(maxLen int) *TextInput {
	return &TextInput{maxLen: maxLen}
}

func (t *TextInput) Value() string {
	return string(t.runes)
}

func (t *TextInput) SetValue(s string) {
	t.runes = []rune(s)
	if t.maxLen > 0 && len(t.runes) > t.maxLen {
		t.runes = t.runes[:t.maxLen]
	}
	t.cursor = len(t.runes)
}

func (t *TextInput) Clear() {
	t.runes = nil
	t.cursor = 0
}

func (t *TextInput) Cursor() int {
	return t.cursor
}

func (t *TextInput) Len() int {
	return len(t.runes)
}

func (t *TextInput) InsertRune(r rune) bool {
	if r == 0 || !unicode.IsPrint(r) {
		return false
	}
	if t.maxLen > 0 && len(t.runes) >= t.maxLen {
		return false
	}
	t.runes = append(t.runes, 0)
	copy(t.runes[t.cursor+1:], t.runes[t.cursor:])
	t.runes[t.cursor] = r
	t.cursor++
	return true
}

// InsertText inserts a UTF-8 string (e.g., from IME commit or future voice ASR).
func (t *TextInput) InsertText(s string) bool {
	changed := false
	for _, r := range s {
		if r == '\r' || r == '\n' {
			r = ' '
		}
		if t.InsertRune(r) {
			changed = true
		}
	}
	return changed
}

// HandleKey processes editing keys and returns true if text or cursor changed.
func (t *TextInput) HandleKey(ev KeyEvent) bool {
	if ev.Mods&ModCtrl != 0 {
		switch unicode.ToLower(ev.Rune) {
		case 'a':
			if t.cursor != 0 {
				t.cursor = 0
				return true
			}
			return false
		case 'e':
			if t.cursor != len(t.runes) {
				t.cursor = len(t.runes)
				return true
			}
			return false
		case 'u':
			if t.cursor > 0 {
				t.runes = append([]rune(nil), t.runes[t.cursor:]...)
				t.cursor = 0
				return true
			}
			return false
		case 'k':
			if t.cursor < len(t.runes) {
				t.runes = append([]rune(nil), t.runes[:t.cursor]...)
				return true
			}
			return false
		}
		return false
	}

	switch ev.Code {
	case KeyRune:
		return t.InsertRune(ev.Rune)
	case KeyBackspace:
		if t.cursor > 0 {
			t.runes = append(t.runes[:t.cursor-1], t.runes[t.cursor:]...)
			t.cursor--
			return true
		}
	case KeyDelete:
		if t.cursor < len(t.runes) {
			t.runes = append(t.runes[:t.cursor], t.runes[t.cursor+1:]...)
			return true
		}
	case KeyLeft:
		if t.cursor > 0 {
			t.cursor--
			return true
		}
	case KeyRight:
		if t.cursor < len(t.runes) {
			t.cursor++
			return true
		}
	case KeyHome:
		if t.cursor != 0 {
			t.cursor = 0
			return true
		}
	case KeyEnd:
		if t.cursor != len(t.runes) {
			t.cursor = len(t.runes)
			return true
		}
	}
	return false
}

// BeforeCursor returns the text before the caret.
func (t *TextInput) BeforeCursor() string {
	return string(t.runes[:t.cursor])
}

// AfterCursor returns the text after the caret.
func (t *TextInput) AfterCursor() string {
	return string(t.runes[t.cursor:])
}
