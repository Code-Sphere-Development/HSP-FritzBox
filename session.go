package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	// failuresBeforeUnavailable: a failed poll keeps the last values until
	// this many in a row have failed (an error that will not go away by
	// itself, such as a rejected password, counts at once).
	failuresBeforeUnavailable = 3
	// roundTimeout bounds one poll (many requests).
	roundTimeout = 2 * time.Minute
	// removalMisses: a smart home device missing from this many complete
	// lists in a row is removed.
	removalMisses = 2
	// authBackoffMin/Max: after a rejected login the box is left alone for
	// this long (doubling per consecutive failure). Every failed login makes
	// a FRITZ!Box block all logins for a while, the user's own included.
	authBackoffMin = 2 * time.Minute
	authBackoffMax = 30 * time.Minute
)

// authBackoff is the pause after the n-th consecutive rejected login (n >= 1).
func authBackoff(n int) time.Duration {
	d := authBackoffMin
	for i := 1; i < n && d < authBackoffMax; i++ {
		d *= 2
	}
	return min(d, authBackoffMax)
}

// routeFn executes a command of one capability.
type routeFn func(ctx context.Context, name string, args map[string]any) error

// devRec is what the session knows about a device it reported.
type devRec struct {
	json   string   // the device as last reported (JSON), "" = not yet reported by this session
	caps   []string // external IDs of its capabilities
	misses int      // consecutive complete polls without it (smart home)
}

// session is the state of one configuration: the clients, what was reported
// and the bookkeeping of the polling loop. Only the loop (or a test) calls
// round; mu covers the maps commands read.
type session struct {
	cfg    config
	out    sink
	pub    *publisher
	tr     *tr64
	aha    *aha
	locale string
	now    func() time.Time

	// loop state
	roundErr     error             // first failure of the round
	authSeen     bool              // a login was rejected in this round
	authStreak   int               // consecutive rounds with a rejected login
	authUntil    time.Time         // no requests before this time (zero = none)
	authErr      error             // the rejection that started the pause
	blockFor     time.Duration     // longest block time the box reported in this round
	abort        error             // set when the box cannot be reached: the rest of the round is skipped
	fails        map[string]int    // consecutive failures per block
	logged       map[string]string // last logged failure per block ("" = none)
	discovered   bool
	discoveredAt time.Time
	wan          string // service type of the WAN connection ("" = none)
	feat         routerFeatures
	connected    bool // the WAN connection was up in this round
	wanKnown     bool // the status of the WAN connection was read in this round
	presence     map[string]*presenceState
	names        map[string]string // lower-case host name -> MAC, for presence entries given by name
	lastScan     time.Time
	press        map[string]int64 // last button press timestamp per capability
	seq          map[string]int64 // event counter per capability

	mu      sync.Mutex
	routes  map[string]routeFn
	devices map[string]*devRec
	bools   map[string]bool // last reported on/off state per capability (for toggle)
	hkr     map[string]hkrInfo
}

func newSession(cfg config, out sink, tr *tr64, aha *aha, locale string, now func() time.Time) *session {
	return &session{
		cfg: cfg, out: out, pub: newPublisher(out), tr: tr, aha: aha, locale: locale, now: now,
		fails: map[string]int{}, logged: map[string]string{}, presence: map[string]*presenceState{},
		names: map[string]string{}, press: map[string]int64{}, seq: map[string]int64{},
		routes: map[string]routeFn{}, devices: map[string]*devRec{}, bools: map[string]bool{}, hkr: map[string]hkrInfo{},
	}
}

func capID(dev, key string) string { return dev + "-" + key }

// run executes one block of a round. Failures are counted per block, logged
// once per change of the message and turn the block's capabilities
// unavailable (see failed). After an error that says the box cannot be
// reached the other blocks are not even tried.
func (s *session) run(ctx context.Context, key string, ids []string, fn func() error) bool {
	if s.abort != nil {
		s.failed(key, ids, s.abort, true)
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	err := fn()
	if err == nil {
		s.succeeded(key)
		return true
	}
	if ctx.Err() != nil {
		return false // shutting down, not a failure of the box
	}
	if connectionLevel(err) {
		s.abort = err
	}
	s.failed(key, ids, err, false)
	return false
}

func (s *session) failed(key string, ids []string, err error, quiet bool) {
	s.fails[key]++
	if s.roundErr == nil {
		s.roundErr = err
	}
	var be *blockedError
	isBlock := errors.As(err, &be)
	if isBlock {
		s.blockFor = max(s.blockFor, min(time.Duration(max(be.seconds, 0))*time.Second, authBackoffMax))
	}
	isAuth := errors.Is(err, errAuth)
	if isAuth {
		if !s.authSeen {
			s.authErr = err
		}
		s.authSeen = true
	}
	if msg := err.Error(); s.logged[key] != msg {
		s.logged[key] = msg
		if !quiet && !isAuth { // a rejected login is logged once per streak (round)
			s.out.Logf("warn", "FRITZ!Box %s: %v", key, err)
		}
	}
	if immediate(err) || s.fails[key] >= failuresBeforeUnavailable {
		reason := reasonFor(err)
		for _, id := range ids {
			s.pub.unavailable(id, reason)
		}
	}
}

func (s *session) succeeded(key string) {
	if s.logged[key] != "" {
		s.out.Logf("info", "FRITZ!Box %s: working again", key)
		delete(s.logged, key)
	}
	s.fails[key] = 0
}

// upsert reports a device if it differs from what this session reported
// before. It returns whether it was reported.
func (s *session) upsert(d pluginsdk.Device) bool {
	b, err := json.Marshal(d)
	if err != nil {
		return false
	}
	js := string(b)
	s.mu.Lock()
	rec := s.devices[d.ExternalID]
	if rec != nil && rec.json == js {
		rec.misses = 0
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	if err := s.out.UpsertDevice(d); err != nil {
		s.out.Logf("warn", "reporting a device failed: %v", err)
		return false
	}
	ids := make([]string, 0, len(d.Capabilities))
	for _, c := range d.Capabilities {
		ids = append(ids, c.ExternalID)
	}
	s.mu.Lock()
	if rec == nil {
		rec = &devRec{}
		s.devices[d.ExternalID] = rec
	}
	rec.json, rec.caps, rec.misses = js, ids, 0
	s.mu.Unlock()
	return true
}

// capIDsOf returns the capability IDs of the devices whose ID starts with
// prefix.
func (s *session) capIDsOf(prefix string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for id, rec := range s.devices {
		if strings.HasPrefix(id, prefix) {
			out = append(out, rec.caps...)
		}
	}
	return out
}

// retire removes the devices with the prefix that are not in desired. With
// grace > 0 a device must be missing that many times in a row (a complete
// list that lacks it); each call counts once.
func (s *session) retire(prefix string, desired map[string]bool, grace int) {
	s.mu.Lock()
	var gone []string
	for id, rec := range s.devices {
		if !strings.HasPrefix(id, prefix) || desired[id] {
			continue
		}
		rec.misses++
		if rec.misses >= grace {
			gone = append(gone, id)
		}
	}
	s.mu.Unlock()
	for _, id := range gone {
		if err := s.out.RemoveDevice(id); err != nil {
			s.out.Logf("warn", "removing a device failed: %v", err)
			continue
		}
		s.mu.Lock()
		rec := s.devices[id]
		delete(s.devices, id)
		if rec != nil {
			for _, c := range rec.caps {
				delete(s.routes, c)
				delete(s.bools, c)
				s.pub.forget(c)
			}
		}
		s.mu.Unlock()
	}
}

func (s *session) setRoute(id string, fn routeFn) {
	s.mu.Lock()
	s.routes[id] = fn
	s.mu.Unlock()
}

func (s *session) route(id string) routeFn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routes[id]
}

// setBool reports an on/off capability and remembers the value for toggle.
func (s *session) setBool(id string, on bool) {
	s.mu.Lock()
	s.bools[id] = on
	s.mu.Unlock()
	s.pub.set(id, map[string]any{"on": on})
}

func (s *session) lastBool(id string) (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.bools[id]
	return v, ok
}

// switchRoute builds the commands of a switch: turn_on, turn_off, toggle
// (against the last reported state).
func (s *session) switchRoute(id string, set func(ctx context.Context, on bool) error) routeFn {
	return func(ctx context.Context, name string, _ map[string]any) error {
		switch name {
		case "turn_on":
			return set(ctx, true)
		case "turn_off":
			return set(ctx, false)
		case "toggle":
			cur, ok := s.lastBool(id)
			if !ok {
				return pluginsdk.ErrUnavailable
			}
			return set(ctx, !cur)
		}
		return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
	}
}

// close ends the sessions with the box (best effort).
func (s *session) close() {
	if s.aha == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s.aha.logout(ctx)
}

// round polls everything once. It returns the first error of a block, nil
// if everything worked.
func (s *session) round(ctx context.Context) error {
	if s.now().Before(s.authUntil) {
		return s.authErr // pause after a rejected login: no request at all
	}
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	s.roundErr, s.authSeen, s.blockFor = nil, false, 0
	// TR-064: router values and presence share one login to the box.
	s.abort = nil
	s.routerRound(ctx)
	s.presenceRound(ctx)
	// AHA: a separate interface; it can work while TR-064 is switched off.
	s.abort = nil
	s.smarthomeRound(ctx)
	s.trackAuth()
	return s.roundErr
}

// trackAuth starts, extends or ends the pause after rejected logins.
func (s *session) trackAuth() {
	if !s.authSeen {
		if s.authStreak > 0 {
			s.out.Logf("info", "FRITZ!Box login works again")
		}
		s.authStreak, s.authUntil = 0, time.Time{}
		return
	}
	s.authStreak++
	// At least what the box says it blocks logins for.
	s.authUntil = s.now().Add(min(max(authBackoff(s.authStreak), s.blockFor), authBackoffMax))
	if s.authStreak == 1 {
		s.out.Logf("warn", "FRITZ!Box login rejected (%v); no further attempts before %s, then with growing pauses up to %s. "+
			"A FRITZ!Box user with the rights \"FRITZ!Box Einstellungen\" and \"Smart Home\" is needed (System > FRITZ!Box-Benutzer)",
			s.authErr, s.authUntil.UTC().Format(time.RFC3339), authBackoffMax)
	}
}

// retryAfter is when the next attempt follows a rejected login (zero if none).
func (s *session) retryAfter() time.Time { return s.authUntil }
