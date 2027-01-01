package platform

import (
	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

// Options configures the display and input backend for the current OS.
type Options struct {
	Title       string
	Scale       int
	FBDevice    string
	InputMode   string // "auto", "evdev", "tty"
	InputDevice string
}

// Backend abstracts presenting the 320x170 canvas and receiving input events.
type Backend interface {
	Present(c *render.Canvas) error
	Events() <-chan input.Event
	Close() error
	Name() string
}
