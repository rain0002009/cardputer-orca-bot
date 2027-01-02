package ui

import (
	"strings"
	"time"

	"github.com/wuji/cardputer-orca-bot/internal/lanpairing"
)

// receiveUpdate is a typed asynchronous payload scoped to one receiver
// generation. Concrete variants keep lifecycle events distinct from lifetime
// ticks without widening the general asyncResult tagged union.
type receiveUpdate interface {
	receiveGeneration() uint64
	applyTo(*App)
}

type receiveEventUpdate struct {
	gen   uint64
	event lanpairing.Event
}

func (u receiveEventUpdate) receiveGeneration() uint64 {
	return u.gen
}

func (u receiveEventUpdate) applyTo(a *App) {
	a.handleReceiveEvent(u.event)
}

type receiveLifetimeUpdate struct {
	gen       uint64
	remaining time.Duration
}

func (u receiveLifetimeUpdate) receiveGeneration() uint64 {
	return u.gen
}

func (u receiveLifetimeUpdate) applyTo(a *App) {
	a.receiveRemaining = u.remaining
}

// finishReceive owns the repeated receiver teardown and ViewPair transition.
// An empty status and error prefix clears the status line.
func (a *App) finishReceive(focus int, status, errorPrefix string, cause error) {
	a.cancelActiveReceiver()
	a.view = ViewPair
	a.pairFocus = focus

	switch {
	case errorPrefix != "":
		message := errorPrefix
		if cause != nil && strings.TrimSpace(cause.Error()) != "" {
			message += ": " + cause.Error()
		}
		a.setError(message)
	case status != "":
		a.setStatus(status)
	default:
		a.statusError = false
		a.statusText = ""
		a.dirty = true
	}
}
