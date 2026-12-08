package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// health is what the status action tells.
type health struct {
	mu       sync.Mutex
	lastErr  string
	lastOK   time.Time
	retryAt  time.Time // next login attempt after a rejected one
	connects bool
}

func (h *health) reset() {
	h.mu.Lock()
	h.lastErr, h.lastOK, h.connects, h.retryAt = "", time.Time{}, false, time.Time{}
	h.mu.Unlock()
}

func (h *health) ok(now time.Time) {
	h.mu.Lock()
	h.lastErr, h.lastOK, h.connects, h.retryAt = "", now, true, time.Time{}
	h.mu.Unlock()
}

func (h *health) fail(err error, retryAt time.Time) {
	h.mu.Lock()
	h.lastErr, h.connects, h.retryAt = err.Error(), false, retryAt
	h.mu.Unlock()
}

func (h *health) retry() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.retryAt
}

func (h *health) get() (lastErr string, lastOK time.Time, connected bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastErr, h.lastOK, h.connects
}

// poll polls once and records the outcome in the status.
func (h *handler) poll(ctx context.Context, s *session) {
	err := s.round(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		h.health.fail(err, s.retryAfter())
		return
	}
	h.health.ok(h.clock())
}

// run polls until ctx ends, every `every` or when asked. When it ends it logs
// out of the Smart Home session.
func (h *handler) run(ctx context.Context, s *session, refresh <-chan struct{}, every time.Duration, done chan<- struct{}) {
	defer close(done)
	defer s.close()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		h.poll(ctx, s)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-refresh:
		}
	}
}

// requestRefresh asks the polling loop to poll now; false if not configured.
func (h *handler) requestRefresh() bool {
	h.mu.Lock()
	ch, configured := h.refresh, h.configured
	h.mu.Unlock()
	if !configured || ch == nil {
		return false
	}
	select {
	case ch <- struct{}{}:
	default: // a poll is already requested
	}
	return true
}

// markAllUnavailable reports every capability of the session as unavailable.
func (s *session) markAllUnavailable(reason string) {
	for _, id := range s.capIDsOf("") {
		s.pub.unavailable(id, reason)
	}
}

func (h *handler) Action(_ context.Context, action string, _ json.RawMessage) (json.RawMessage, error) {
	switch action {
	case "status":
		return json.Marshal(h.status())
	case "refresh":
		return json.Marshal(map[string]any{"requested": h.requestRefresh()})
	}
	return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
}

// status is {configured, connected, last_error, last_success, auth_failed,
// retry_after}. last_error is the plain-text message of the last failure (an
// authentication failure says so), never a response body. auth_failed is true
// while the login is rejected; retry_after then holds the time of the next
// attempt (RFC 3339).
func (h *handler) status() map[string]any {
	h.mu.Lock()
	configured := h.configured
	h.mu.Unlock()
	lastErr, lastOK, connected := h.health.get()
	st := map[string]any{"configured": configured, "connected": connected, "last_error": lastErr, "last_success": ""}
	st["auth_failed"], st["retry_after"] = false, ""
	if t := h.health.retry(); !t.IsZero() && !connected {
		st["auth_failed"], st["retry_after"] = true, t.UTC().Format(time.RFC3339)
	}
	if !lastOK.IsZero() {
		st["last_success"] = lastOK.UTC().Format(time.RFC3339)
	}
	return st
}
