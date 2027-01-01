package input

// EventKind identifies the type of user input event delivered to the UI loop.
type EventKind int

const (
	// EventKey represents a keyboard press event.
	EventKey EventKind = iota
	// EventTextCommit represents a committed UTF-8 string from an IME or future
	// alternative input source (such as a voice ASR provider).
	EventTextCommit
	// EventQuit signals that the application window or process should exit cleanly.
	EventQuit
)

// KeyCode enumerates logical keys supported across CardputerZero evdev, TTY, and Win32.
type KeyCode int

const (
	KeyNone KeyCode = iota
	KeyRune
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyEnter
	KeyEscape
	KeyTab
	KeyBackspace
	KeyDelete
	KeyHome
	KeyEnd
	KeyPageUp
	KeyPageDown
	KeyInsert
	KeyHelp
	KeyF1
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
)

// Modifiers tracks modifier keys held during a key press.
type Modifiers uint8

const (
	ModShift Modifiers = 1 << iota
	ModCtrl
	ModAlt
)

// KeyEvent describes a single key press.
type KeyEvent struct {
	Code KeyCode
	Rune rune
	Mods Modifiers
}

// Event is the unified input event consumed by the UI state machine.
type Event struct {
	Kind EventKind
	Key  KeyEvent
	Text string // Used when Kind == EventTextCommit
}

// EventSource abstracts any asynchronous input producer (physical keyboard,
// Windows IME, TTY stdin, or a future VoiceInputSource for PipeWire + ASR).
// Adding voice input later only requires implementing EventSource and emitting
// Event{Kind: EventTextCommit, Text: transcript} into the UI event multiplexer.
type EventSource interface {
	Events() <-chan Event
	Close() error
}
