package platform

import (
	"unicode"
	"unicode/utf8"

	"github.com/wuji/cardputer-orca-bot/internal/input"
)

// Linux input-event-codes.h constants used by CardputerZero's tca8418c driver and USB keyboards.
const (
	EvTypeKey = 0x01

	KeyEsc        = 1
	Key1          = 2
	Key2          = 3
	Key3          = 4
	Key4          = 5
	Key5          = 6
	Key6          = 7
	Key7          = 8
	Key8          = 9
	Key9          = 10
	Key0          = 11
	KeyMinus      = 12
	KeyEqual      = 13
	KeyBackspace  = 14
	KeyTab        = 15
	KeyQ          = 16
	KeyW          = 17
	KeyE          = 18
	KeyR          = 19
	KeyT          = 20
	KeyY          = 21
	KeyU          = 22
	KeyI          = 23
	KeyO          = 24
	KeyP          = 25
	KeyLeftBrace  = 26
	KeyRightBrace = 27
	KeyEnter      = 28
	KeyLeftCtrl   = 29
	KeyA          = 30
	KeyS          = 31
	KeyD          = 32
	KeyF          = 33
	KeyG          = 34
	KeyH          = 35
	KeyJ          = 36
	KeyK          = 37
	KeyL          = 38
	KeySemicolon  = 39
	KeyApostrophe = 40
	KeyGrave      = 41
	KeyLeftShift  = 42
	KeyBackslash  = 43
	KeyZ          = 44
	KeyX          = 45
	KeyC          = 46
	KeyV          = 47
	KeyB          = 48
	KeyN          = 49
	KeyM          = 50
	KeyComma      = 51
	KeyDot              = 52
	KeySlash            = 53
	KeyRightShift       = 54
	KeyKPAsterisk       = 55
	KeyLeftAlt          = 56
	KeySpace            = 57
	KeyCapsLock         = 58
	KeyF1               = 59
	KeyF2               = 60
	KeyF3               = 61
	KeyF4               = 62
	KeyF5               = 63
	KeyF6               = 64
	KeyF7               = 65
	KeyF8               = 66
	KeyF9               = 67
	KeyF10              = 68
	KeyNumLock          = 69
	KeyScrollLock       = 70
	KeyKP7              = 71
	KeyKP8              = 72
	KeyKP9              = 73
	KeyKPMinus          = 74
	KeyKP4              = 75
	KeyKP5              = 76
	KeyKP6              = 77
	KeyKPPlus           = 78
	KeyKP1              = 79
	KeyKP2              = 80
	KeyKP3              = 81
	KeyKP0              = 82
	KeyKPDot            = 83
	KeyZenkakuHankaku   = 85
	Key102nd            = 86
	KeyF11              = 87
	KeyF12              = 88
	KeyRO               = 89
	KeyKatakana         = 90
	KeyHiragana         = 91
	KeyHenkan           = 92
	KeyKatakanaHiragana = 93
	KeyKPJPComma        = 94
	KeyKPEnter          = 96
	KeyRightCtrl        = 97
	KeyKPSlash          = 98
	KeyRightAlt         = 100
	KeyHome       = 102
	KeyUp         = 103
	KeyPageUp     = 104
	KeyLeft       = 105
	KeyRight      = 106
	KeyEnd        = 107
	KeyDown       = 108
	KeyPageDown   = 109
	KeyInsert     = 110
	KeyDelete     = 111
	KeyHelp       = 138
)

type keyRunePair struct {
	normal  rune
	shifted rune
}

var evdevRuneTable = map[uint16]keyRunePair{
	Key1:          {'1', '!'},
	Key2:          {'2', '@'},
	Key3:          {'3', '#'},
	Key4:          {'4', '$'},
	Key5:          {'5', '%'},
	Key6:          {'6', '^'},
	Key7:          {'7', '&'},
	Key8:          {'8', '*'},
	Key9:          {'9', '('},
	Key0:          {'0', ')'},
	KeyMinus:      {'-', '_'},
	KeyEqual:      {'=', '+'},
	KeyQ:          {'q', 'Q'},
	KeyW:          {'w', 'W'},
	KeyE:          {'e', 'E'},
	KeyR:          {'r', 'R'},
	KeyT:          {'t', 'T'},
	KeyY:          {'y', 'Y'},
	KeyU:          {'u', 'U'},
	KeyI:          {'i', 'I'},
	KeyO:          {'o', 'O'},
	KeyP:          {'p', 'P'},
	KeyLeftBrace:  {'[', '{'},
	KeyRightBrace: {']', '}'},
	KeyA:          {'a', 'A'},
	KeyS:          {'s', 'S'},
	KeyD:          {'d', 'D'},
	KeyF:          {'f', 'F'},
	KeyG:          {'g', 'G'},
	KeyH:          {'h', 'H'},
	KeyJ:          {'j', 'J'},
	KeyK:          {'k', 'K'},
	KeyL:          {'l', 'L'},
	KeySemicolon:  {';', ':'},
	KeyApostrophe: {'\'', '"'},
	KeyGrave:      {'`', '~'},
	KeyBackslash:  {'\\', '|'},
	KeyZ:          {'z', 'Z'},
	KeyX:          {'x', 'X'},
	KeyC:          {'c', 'C'},
	KeyV:          {'v', 'V'},
	KeyB:          {'b', 'B'},
	KeyN:          {'n', 'N'},
	KeyM:          {'m', 'M'},
	KeyComma:      {',', '<'},
	KeyDot:        {'.', '>'},
	KeySlash:      {'/', '?'},
	KeySpace:      {' ', ' '},
	KeyKPAsterisk: {'*', '*'},
	KeyKP7:        {'7', '7'},
	KeyKP8:        {'8', '8'},
	KeyKP9:        {'9', '9'},
	KeyKPMinus:    {'-', '-'},
	KeyKP4:        {'4', '4'},
	KeyKP5:        {'5', '5'},
	KeyKP6:        {'6', '6'},
	KeyKPPlus:     {'+', '+'},
	KeyKP1:        {'1', '1'},
	KeyKP2:        {'2', '2'},
	KeyKP3:        {'3', '3'},
	KeyKP0:        {'0', '0'},
	KeyKPDot:      {'.', '.'},
	KeyKPSlash:    {'/', '/'},
}

// cardputerZeroSymTable maps the SYM-layer keycodes emitted by CardputerZero's
// m5stack,tca8418c driver (linux,keymap1 + /usr/share/keymaps/tca8418_keypad_m5stack_keymap.map).
// None of these keycodes are used by the normal layer (linux,keymap) on tca8418c.
var cardputerZeroSymTable = map[uint16]keyRunePair{
	// Row 4 / Row 0 (SYM + 1..0)
	KeyLeftBrace:  {'!', '!'},
	KeyRightBrace: {'@', '@'},
	KeySemicolon:  {'#', '#'},
	KeyApostrophe: {'$', '$'},
	KeyGrave:      {'%', '%'},
	KeyBackslash:  {'^', '^'},
	KeyComma:      {'&', '&'},
	KeyDot:        {'*', '*'},
	KeySlash:      {'(', '('},
	KeyKPJPComma:  {')', ')'},
	// Row 1 (SYM + Q..P)
	KeyKPAsterisk: {'~', '~'},
	KeyNumLock:    {'`', '`'},
	KeyScrollLock: {'_', '_'},
	KeyKP7:        {'-', '-'},
	KeyKP8:        {'+', '+'},
	KeyKP9:        {'=', '='},
	KeyKPMinus:    {'[', '['},
	KeyKP4:        {']', ']'},
	KeyKP5:        {'{', '{'},
	KeyKP6:        {'}', '}'},
	// Row 2 (SYM + A..L)
	KeyKP1:            {';', ';'},
	KeyKP2:            {':', ':'},
	KeyKP3:            {'\'', '\''},
	KeyKP0:            {'"', '"'},
	KeyKPDot:          {'<', '<'},
	KeyZenkakuHankaku: {'>', '>'},
	Key102nd:          {'\\', '\\'},
	KeyRO:             {'|', '|'},
	// Row 3 (SYM + V..M)
	KeyKatakana:         {',', ','},
	KeyHiragana:         {'.', '.'},
	KeyHenkan:           {'/', '/'},
	KeyKatakanaHiragana: {'?', '?'},
}

// EvdevLayout selects the hardware keycode-to-rune mapping table.
type EvdevLayout int

const (
	// EvdevLayoutStandard decodes standard US PC/USB keyboards.
	EvdevLayoutStandard EvdevLayout = iota
	// EvdevLayoutCardputerZero decodes CardputerZero's built-in tca8418c keyboard,
	// including its SYM-layer keycodes from tca8418_keypad_m5stack_keymap.map.
	EvdevLayoutCardputerZero
)

// EvdevDecoder translates Linux evdev EV_KEY events into platform-neutral input.Event values.
type EvdevDecoder struct {
	layout     EvdevLayout
	leftShift  bool
	rightShift bool
	leftCtrl   bool
	rightCtrl  bool
	leftAlt    bool
	rightAlt   bool
	capsLock   bool
}

// NewEvdevDecoder creates an EvdevDecoder configured for the given keyboard layout.
func NewEvdevDecoder(layout EvdevLayout) *EvdevDecoder {
	return &EvdevDecoder{layout: layout}
}

func (d *EvdevDecoder) modifiers() input.Modifiers {
	var m input.Modifiers
	if d.leftShift || d.rightShift {
		m |= input.ModShift
	}
	if d.leftCtrl || d.rightCtrl {
		m |= input.ModCtrl
	}
	if d.leftAlt || d.rightAlt {
		m |= input.ModAlt
	}
	return m
}

// Decode processes one raw Linux input_event (type, code, value).
// value: 0 = release, 1 = press, 2 = repeat.
func (d *EvdevDecoder) Decode(evType, code uint16, value int32) (input.Event, bool) {
	if evType != EvTypeKey {
		return input.Event{}, false
	}

	pressed := value != 0
	switch code {
	case KeyLeftShift:
		d.leftShift = pressed
		return input.Event{}, false
	case KeyRightShift:
		d.rightShift = pressed
		return input.Event{}, false
	case KeyLeftCtrl:
		d.leftCtrl = pressed
		return input.Event{}, false
	case KeyRightCtrl:
		d.rightCtrl = pressed
		return input.Event{}, false
	case KeyLeftAlt:
		d.leftAlt = pressed
		return input.Event{}, false
	case KeyRightAlt:
		d.rightAlt = pressed
		return input.Event{}, false
	case KeyCapsLock:
		if value == 1 {
			d.capsLock = !d.capsLock
		}
		return input.Event{}, false
	}

	// Only emit on key press (1) or auto-repeat (2).
	if value != 1 && value != 2 {
		return input.Event{}, false
	}

	mods := d.modifiers()
	special := mapSpecialEvdevKey(code)
	if special != input.KeyNone {
		return input.Event{
			Kind: input.EventKey,
			Key: input.KeyEvent{
				Code: special,
				Mods: mods,
			},
		}, true
	}

	var (
		pair keyRunePair
		ok   bool
	)
	if d.layout == EvdevLayoutCardputerZero {
		pair, ok = cardputerZeroSymTable[code]
	}
	if !ok {
		pair, ok = evdevRuneTable[code]
	}
	if !ok {
		return input.Event{}, false
	}

	r := pair.normal
	shift := mods&input.ModShift != 0
	if unicode.IsLetter(pair.normal) {
		if shift != d.capsLock {
			r = pair.shifted
		}
	} else if shift {
		r = pair.shifted
	}
	if mods&input.ModCtrl != 0 {
		r = pair.normal
	}

	return input.Event{
		Kind: input.EventKey,
		Key: input.KeyEvent{
			Code: input.KeyRune,
			Rune: r,
			Mods: mods,
		},
	}, true
}

func mapSpecialEvdevKey(code uint16) input.KeyCode {
	switch code {
	case KeyEsc:
		return input.KeyEscape
	case KeyEnter, KeyKPEnter:
		return input.KeyEnter
	case KeyTab:
		return input.KeyTab
	case KeyBackspace:
		return input.KeyBackspace
	case KeyDelete:
		return input.KeyDelete
	case KeyUp:
		return input.KeyUp
	case KeyDown:
		return input.KeyDown
	case KeyLeft:
		return input.KeyLeft
	case KeyRight:
		return input.KeyRight
	case KeyHome:
		return input.KeyHome
	case KeyEnd:
		return input.KeyEnd
	case KeyPageUp:
		return input.KeyPageUp
	case KeyPageDown:
		return input.KeyPageDown
	case KeyInsert:
		return input.KeyInsert
	case KeyHelp:
		return input.KeyHelp
	case KeyF1:
		return input.KeyF1
	case KeyF2:
		return input.KeyF2
	case KeyF3:
		return input.KeyF3
	case KeyF4:
		return input.KeyF4
	case KeyF5:
		return input.KeyF5
	case KeyF6:
		return input.KeyF6
	case KeyF7:
		return input.KeyF7
	case KeyF8:
		return input.KeyF8
	case KeyF9:
		return input.KeyF9
	case KeyF10:
		return input.KeyF10
	case KeyF11:
		return input.KeyF11
	case KeyF12:
		return input.KeyF12
	default:
		return input.KeyNone
	}
}

// ParseTTYBytes decodes raw terminal input bytes (including UTF-8 and ANSI CSI/SS3
// escape sequences) into input.Event slices for the Linux TTY fallback backend.
func ParseTTYBytes(buf []byte) []input.Event {
	var events []input.Event
	for i := 0; i < len(buf); {
		b := buf[i]
		if b == 0x1B { // ESC or escape sequence
			if i+1 >= len(buf) {
				events = append(events, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEscape}})
				i++
				continue
			}
			if buf[i+1] == '[' && i+2 < len(buf) {
				if ev, consumed := parseCSI(buf[i+2:]); consumed > 0 {
					events = append(events, ev)
					i += 2 + consumed
					continue
				}
			}
			if buf[i+1] == 'O' && i+2 < len(buf) {
				if ev, ok := parseSS3(buf[i+2]); ok {
					events = append(events, ev)
					i += 3
					continue
				}
			}
			// Alt+key
			r, sz := utf8.DecodeRune(buf[i+1:])
			if r != utf8.RuneError && sz > 0 {
				events = append(events, input.Event{
					Kind: input.EventKey,
					Key:  input.KeyEvent{Code: input.KeyRune, Rune: r, Mods: input.ModAlt},
				})
				i += 1 + sz
				continue
			}
			events = append(events, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEscape}})
			i++
			continue
		}

		switch b {
		case '\r', '\n':
			events = append(events, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEnter}})
			i++
		case '\t':
			events = append(events, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyTab}})
			i++
		case 0x7F, 0x08:
			events = append(events, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyBackspace}})
			i++
		default:
			if b >= 1 && b <= 26 {
				events = append(events, input.Event{
					Kind: input.EventKey,
					Key:  input.KeyEvent{Code: input.KeyRune, Rune: rune('a' + b - 1), Mods: input.ModCtrl},
				})
				i++
				continue
			}
			r, sz := utf8.DecodeRune(buf[i:])
			if r != utf8.RuneError && sz > 0 && unicode.IsPrint(r) {
				events = append(events, input.Event{
					Kind: input.EventKey,
					Key:  input.KeyEvent{Code: input.KeyRune, Rune: r},
				})
				i += sz
			} else {
				i++
			}
		}
	}
	return events
}

func parseCSI(rest []byte) (input.Event, int) {
	if len(rest) == 0 {
		return input.Event{}, 0
	}
	switch rest[0] {
	case 'A':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyUp}}, 1
	case 'B':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyDown}}, 1
	case 'C':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyRight}}, 1
	case 'D':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyLeft}}, 1
	case 'H':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyHome}}, 1
	case 'F':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEnd}}, 1
	}
	// Tilde sequences: 1~ Home, 3~ Delete, 4~ End, 5~ PageUp, 6~ PageDown, 15~ F5
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end > 0 && end < len(rest) && rest[end] == '~' {
		num := string(rest[:end])
		var code input.KeyCode
		switch num {
		case "1", "7":
			code = input.KeyHome
		case "2":
			code = input.KeyInsert
		case "3":
			code = input.KeyDelete
		case "4", "8":
			code = input.KeyEnd
		case "5":
			code = input.KeyPageUp
		case "6":
			code = input.KeyPageDown
		case "11":
			code = input.KeyF1
		case "15":
			code = input.KeyF5
		}
		if code != input.KeyNone {
			return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: code}}, end + 1
		}
	}
	return input.Event{}, 0
}

func parseSS3(ch byte) (input.Event, bool) {
	switch ch {
	case 'P':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyF1}}, true
	case 'Q':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyF2}}, true
	case 'H':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyHome}}, true
	case 'F':
		return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEnd}}, true
	default:
		return input.Event{}, false
	}
}
