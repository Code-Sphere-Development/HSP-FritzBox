package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const wrongPwCfg = `{"host":"fritz.box","username":"smart","password":"wrong","smarthome":false,"presence":false}`

func (f *fakeTR) requests() int { f.mu.Lock(); defer f.mu.Unlock(); return f.challenge + len(f.calls) }

func TestAuthBackoffDurations(t *testing.T) {
	want := []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	for i, w := range want {
		if got := authBackoff(i + 1); got != w {
			t.Errorf("authBackoff(%d) = %v, want %v", i+1, got, w)
		}
	}
}

func TestAuthFailureBacksOffWithoutRequests(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, wrongPwCfg)
	t0 := b.now
	b.round()
	first := r.requests()
	if first == 0 {
		t.Fatal("the first round must try the box")
	}
	// Inside the pause: polls and refreshes send nothing.
	for i := 0; i < 3; i++ {
		b.advance(30 * time.Second)
		b.round()
	}
	if got := r.requests(); got != first {
		t.Fatalf("requests during the pause: %d -> %d", first, got)
	}
	if st := b.out.state(rid + "connected"); st.avail != pluginsdk.Unavailable || st.reason != "auth_failed" {
		t.Errorf("connected: %+v", st)
	}
	// Status says so plainly, with the time of the next attempt.
	st := b.h.status()
	if st["auth_failed"] != true || st["connected"] != false || st["retry_after"] != t0.Add(2*time.Minute).UTC().Format(time.RFC3339) {
		t.Errorf("status: %v", st)
	}
	if !strings.Contains(st["last_error"].(string), "authentication failed") {
		t.Errorf("last_error: %v", st["last_error"])
	}
	// The failure is logged once, as a warning.
	if n := strings.Count(b.out.logText(), "login rejected"); n != 1 {
		t.Errorf("logged %d times:\n%s", n, b.out.logText())
	}
	// After the pause the box is tried again, with a doubled pause.
	b.advance(time.Minute) // 150 s since the failure
	b.round()
	if r.requests() == first {
		t.Fatal("no attempt after the pause")
	}
	if b.h.sess.authStreak != 2 {
		t.Errorf("streak %d", b.h.sess.authStreak)
	}
	if got := b.h.sess.retryAfter().Sub(b.now); got != 4*time.Minute {
		t.Errorf("second pause %v", got)
	}
	if n := strings.Count(b.out.logText(), "login rejected"); n != 1 {
		t.Errorf("a second failure of the streak was logged again (%d)", n)
	}
	// No capability is marked "not supported" because of the rejected login.
	for _, id := range b.h.sess.capIDsOf("") {
		if st := b.out.state(id); st.reason == "not_supported" {
			t.Errorf("%s: not_supported after a rejected login", id)
		}
	}
}

func TestAuthBackoffEndsOnSuccessAndConfigChange(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, wrongPwCfg)
	b.round()
	if b.h.sess.authStreak != 1 {
		t.Fatalf("streak %d", b.h.sess.authStreak)
	}
	// A changed configuration starts afresh, at once.
	if err := b.h.ConfigChanged(context.Background(), []byte(cfgWith(`"smarthome":false,"presence":false`))); err != nil {
		t.Fatal(err)
	}
	if b.h.sess.authStreak != 0 || !b.h.sess.retryAfter().IsZero() {
		t.Fatal("the pause survived a configuration change")
	}
	b.round()
	b.assertAvail(rid+"connected", pluginsdk.Available)
	if st := b.h.status(); st["auth_failed"] != false || st["connected"] != true {
		t.Errorf("status: %v", st)
	}

	// Success after a pause resets the streak: the password is fixed on the box.
	r2 := newRouterFake(t)
	b2 := newTestBox(t, r2.fakeTR, nil, wrongPwCfg)
	b2.round()
	r2.mu.Lock()
	r2.pass = "wrong"
	r2.mu.Unlock()
	b2.advance(3 * time.Minute)
	b2.round()
	if b2.h.sess.authStreak != 0 || !b2.h.sess.retryAfter().IsZero() {
		t.Fatalf("streak %d after success", b2.h.sess.authStreak)
	}
	b2.assertAvail(rid+"connected", pluginsdk.Available)
	if !strings.Contains(b2.out.logText(), "login works again") {
		t.Errorf("no recovery log:\n%s", b2.out.logText())
	}
}

func TestUnknownActionBeforeLoginIsNotUnsupported(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", allServices...)
	f.noAuth = true // answers every call; the action itself is unknown
	f.ok("UserInterface:1#GetInfo", "UpgradeAvailable", "0")
	tr := newTR(t, f, "pw")
	if err := tr.discover(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := tr.call(context.Background(), svcDeviceInfo, "Nope")
	if !errors.Is(err, errAuth) || errors.Is(err, errUnsupported) {
		t.Fatalf("before any successful call: %v", err)
	}
	if _, err := tr.call(context.Background(), svcUserInterface, "GetInfo"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.call(context.Background(), svcDeviceInfo, "Nope"); !errors.Is(err, errUnsupported) {
		t.Fatalf("after a successful call: %v", err)
	}
}

func TestBlockedLoginPausesAtLeastBlockTime(t *testing.T) {
	r := newRouterFake(t)
	a := newTestAHA(t)
	a.blocked = 600 // the box reports 10 minutes
	b := newTestBox(t, r.fakeTR, a, cfgWith(`"presence":false`))
	b.round()
	s := b.h.sess
	if s.authStreak != 1 {
		t.Fatalf("streak %d\n%s", s.authStreak, b.out.logText())
	}
	if got := s.retryAfter().Sub(b.now); got != 10*time.Minute {
		t.Fatalf("pause %v, want the reported 10 min", got)
	}
	a.mu.Lock()
	logins := a.logins
	a.mu.Unlock()
	reqs := r.requests()
	b.advance(9 * time.Minute)
	b.round()
	a.mu.Lock()
	again := a.logins
	a.mu.Unlock()
	if again != logins || r.requests() != reqs {
		t.Fatal("requests during the block time")
	}
	if n := strings.Count(b.out.logText(), "login rejected"); n != 1 {
		t.Errorf("logged %d times:\n%s", n, b.out.logText())
	}
	if st := b.h.status(); st["auth_failed"] != true {
		t.Errorf("status: %v", st)
	}
	// After the block time (and with the block lifted) it works again.
	a.mu.Lock()
	a.blocked = 0
	a.mu.Unlock()
	b.advance(2 * time.Minute)
	b.round()
	if b.h.sess.authStreak != 0 {
		t.Errorf("streak %d after the block", b.h.sess.authStreak)
	}
}

func TestBlockedErrorIsClampedAndCountsAsAuthFailure(t *testing.T) {
	for in, want := range map[int]int{-5: 0, 0: 0, 30: 30, 1800: 1800, 1801: 1800, 1 << 40: 1800} {
		if got := newBlockedError(in).seconds; got != want {
			t.Errorf("newBlockedError(%d).seconds = %d, want %d", in, got, want)
		}
	}
	err := fmt.Errorf("smart home: %w", newBlockedError(30))
	if !errors.Is(err, errAuth) {
		t.Fatal("a blocked login is not an authentication failure")
	}
	if reasonFor(err) != "auth_failed" || !immediate(err) {
		t.Errorf("reason %q, immediate %v", reasonFor(err), immediate(err))
	}

	// A huge reported block time never suspends polling for more than 30 min.
	r := newRouterFake(t)
	a := newTestAHA(t)
	a.blocked = 1 << 40
	b := newTestBox(t, r.fakeTR, a, cfgWith(`"presence":false`))
	b.round()
	if got := b.h.sess.retryAfter().Sub(b.now); got != authBackoffMax {
		t.Errorf("pause %v, want %v", got, authBackoffMax)
	}
	// And the Smart Home devices carry auth_failed, not no_response.
	for _, id := range b.h.sess.capIDsOf("aha-") {
		if st := b.out.state(id); st.avail == pluginsdk.Unavailable && st.reason != "auth_failed" {
			t.Errorf("%s: %+v", id, st)
		}
	}
}
