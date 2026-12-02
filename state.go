package main

import (
	"encoding/json"
	"errors"
	"math"
	"sync"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// sink is what the plugin reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	RemoveDevice(extID string) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	Logf(level, format string, args ...any)
}

// publisher reports capability states and sends only what changed: the same
// value (or the same unavailability) is not sent twice.
type publisher struct {
	out  sink
	mu   sync.Mutex
	last map[string]stateRec
}

type stateRec struct {
	avail  pluginsdk.Availability
	reason string
	value  string // JSON of the reported value
}

func newPublisher(out sink) *publisher { return &publisher{out: out, last: map[string]stateRec{}} }

// set reports an available capability with its value.
func (p *publisher) set(id string, value map[string]any) {
	b, err := json.Marshal(value)
	if err != nil {
		return
	}
	p.send(id, stateRec{avail: pluginsdk.Available, value: string(b)}, value)
}

// available reports a capability as reachable without a value (events keep
// the last one).
func (p *publisher) available(id string) {
	p.send(id, stateRec{avail: pluginsdk.Available}, nil)
}

// unavailable reports a capability as not reachable, with the reason.
func (p *publisher) unavailable(id, reason string) {
	p.send(id, stateRec{avail: pluginsdk.Unavailable, reason: reason}, nil)
}

func (p *publisher) send(id string, rec stateRec, value any) {
	p.mu.Lock()
	if old, ok := p.last[id]; ok && old == rec {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	if err := p.out.StateWithReason(id, rec.avail, rec.reason, value); err != nil {
		p.out.Logf("warn", "reporting a state failed: %v", err)
		return
	}
	p.mu.Lock()
	p.last[id] = rec
	p.mu.Unlock()
}

// forget drops what is known about a capability (its device was removed).
func (p *publisher) forget(id string) {
	p.mu.Lock()
	delete(p.last, id)
	p.mu.Unlock()
}

// round3 rounds to three decimals: measurements without float noise.
func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

// reasonFor maps an error to the availability reason shown to the user.
func reasonFor(err error) string {
	switch {
	case errors.Is(err, errAuth):
		return "auth_failed"
	case errors.Is(err, errNoPermission):
		return "no_permission"
	case errors.Is(err, errUnsupported):
		return "not_supported"
	}
	return pluginsdk.ReasonNoResponse
}

// immediate says whether an error makes capabilities unavailable at once
// instead of after several failed polls: it will not go away by itself.
func immediate(err error) bool {
	return errors.Is(err, errAuth) || errors.Is(err, errNoPermission) || errors.Is(err, errUnsupported)
}

// connectionLevel says whether an error means the box (or the login) cannot
// be reached at all: further requests of the round would fail the same way,
// so the round stops after it.
func connectionLevel(err error) bool {
	var se *statusError
	var fe *soapError
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNoPermission), errors.Is(err, errUnsupported), errors.Is(err, errInvalidReply),
		errors.Is(err, errTooLarge), errors.As(err, &fe), errors.As(err, &se):
		return false
	}
	return true
}
