package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newAHAClient(f *fakeAHA, pass string) *aha {
	return newAHA(f.URL, newTestClient(), f.user, pass)
}

// The documented vectors of "HTTP_Session-ID_DE.pdf".
func TestLoginResponseVectors(t *testing.T) {
	got, err := loginResponse(ahaPBKDF2Challenge, ahaPBKDF2Password)
	if err != nil || got != ahaPBKDF2Response {
		t.Fatalf("PBKDF2: %q %v", got, err)
	}
	got, err = loginResponse(ahaMD5Challenge, ahaMD5Password)
	if err != nil || got != ahaMD5Response {
		t.Fatalf("MD5: %q %v", got, err)
	}
	// Characters above U+00FF are replaced by "." before hashing.
	if md5Response("c", "a€b") != md5Response("c", "a.b") {
		t.Error("euro sign must hash like a dot")
	}
	if md5Response("c", "aäb") == md5Response("c", "a.b") {
		t.Error("umlaut must not be replaced")
	}
}

func TestPBKDF2ChallengeIsValidated(t *testing.T) {
	for _, ch := range []string{"2$10000$5A1711$2000", "2$x$5A1711$2000$5A1722", "2$10000$ZZ$2000$5A1722", "2$0$5A1711$2000$5A1722",
		"2$99999999$5A1711$2000$5A1722", "2$10000$5A1711$99999999$5A1722", "2$10000$5A1711$2000$5A1722$extra"} {
		if _, err := loginResponse(ch, "pw"); !errors.Is(err, errInvalidReply) {
			t.Errorf("%q: %v", ch, err)
		}
	}
}

func TestLoginPBKDF2AndSessionReuse(t *testing.T) {
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.setList(deviceListXML)
	a := newAHAClient(f, ahaPBKDF2Password)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if _, err := a.deviceList(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if logins, _ := f.counts(); logins != 1 {
		t.Fatalf("%d logins for 4 requests, want 1", logins)
	}
}

func TestLoginMD5Fallback(t *testing.T) {
	f := newFakeAHA(t, ahaMD5Challenge, ahaMD5Response)
	f.setList(deviceListXML)
	a := newAHAClient(f, ahaMD5Password)
	if devs, err := a.deviceList(context.Background()); err != nil || len(devs) == 0 {
		t.Fatalf("%d devices, %v", len(devs), err)
	}
}

func TestReloginWhenSessionExpired(t *testing.T) {
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.setList(deviceListXML)
	a := newAHAClient(f, ahaPBKDF2Password)
	ctx := context.Background()
	if _, err := a.deviceList(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.expireNext = true
	f.mu.Unlock()
	if _, err := a.deviceList(ctx); err != nil {
		t.Fatalf("after the session expired: %v", err)
	}
	if logins, _ := f.counts(); logins != 2 {
		t.Fatalf("%d logins, want 2", logins)
	}
	if _, err := a.deviceList(ctx); err != nil {
		t.Fatal(err)
	}
	if logins, _ := f.counts(); logins != 2 {
		t.Fatalf("the new session must be reused, %d logins", logins)
	}
}

func TestLoginErrors(t *testing.T) {
	ctx := context.Background()
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.setList(deviceListXML)
	a := newAHAClient(f, "wrong-pw-s3cret")
	_, err := a.deviceList(ctx)
	if !errors.Is(err, errAuth) {
		t.Fatalf("wrong password: %v", err)
	}
	for _, secret := range []string{"wrong-pw-s3cret", ahaPBKDF2Response, "5A1722", f.user} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaks %q: %v", secret, err)
		}
	}

	f2 := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f2.noHomeAuto = true
	if _, err := newAHAClient(f2, ahaPBKDF2Password).deviceList(ctx); !errors.Is(err, errNoPermission) {
		t.Errorf("no Smart Home right: %v", err)
	}

	f3 := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f3.blocked = 30
	_, err = newAHAClient(f3, ahaPBKDF2Password).deviceList(ctx)
	var be *blockedError
	if !errors.As(err, &be) || be.seconds != 30 {
		t.Errorf("blocked login: %v", err)
	}

	f4 := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f4.forbidAll = true
	if _, err := newAHAClient(f4, ahaPBKDF2Password).deviceList(ctx); !errors.Is(err, errNoPermission) {
		t.Errorf("403 after a fresh login: %v", err)
	}
	if logins, _ := f4.counts(); logins != 2 {
		t.Errorf("one re-login, then give up: %d logins", logins)
	}
}

func TestAHARedirectAndSizeLimit(t *testing.T) {
	var leaked int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked++ }))
	defer other.Close()
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.redirect = other.URL
	if _, err := newAHAClient(f, ahaPBKDF2Password).deviceList(context.Background()); !errors.Is(err, errRedirect) || leaked != 0 {
		t.Fatalf("redirect: %v, %d requests to the target", err, leaked)
	}
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxResponse+5)))
	}))
	defer big.Close()
	if _, err := newAHA(big.URL, newTestClient(), "u", "p").deviceList(context.Background()); !errors.Is(err, errTooLarge) {
		t.Fatalf("size limit: %v", err)
	}
}

func TestSessionIDIsNeverInErrors(t *testing.T) {
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.setList(deviceListXML)
	a := newAHAClient(f, ahaPBKDF2Password)
	ctx := context.Background()
	if _, err := a.deviceList(ctx); err != nil {
		t.Fatal(err)
	}
	f.Close() // the next request fails at the transport
	_, err := a.deviceList(ctx)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, leak := range []string{"0123456789abcdef", "sid=", "homeautoswitch"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("error leaks %q: %v", leak, err)
		}
	}
}

func TestLogoutEndsSession(t *testing.T) {
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.setList(deviceListXML)
	a := newAHAClient(f, ahaPBKDF2Password)
	ctx := context.Background()
	if _, err := a.deviceList(ctx); err != nil {
		t.Fatal(err)
	}
	a.logout(ctx)
	if _, logouts := f.counts(); logouts != 1 {
		t.Fatalf("%d logouts", logouts)
	}
	a.logout(ctx) // without a session nothing is sent
	if _, logouts := f.counts(); logouts != 1 {
		t.Fatalf("%d logouts", logouts)
	}
	if _, err := a.deviceList(ctx); err != nil {
		t.Fatalf("new login after logout: %v", err)
	}
}

func TestDeviceListParsing(t *testing.T) {
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.setList(deviceListXML)
	devs, err := newAHAClient(f, ahaPBKDF2Password).deviceList(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]ahaDevice{}
	for _, d := range devs {
		by[d.Identifier] = d
	}
	if len(devs) != 7 {
		t.Fatalf("%d devices (groups must be left out)", len(devs))
	}
	sock := by["08761 0000434"]
	if sock.Product != "FRITZ!DECT 200" || !sock.has(fnOutlet) || !sock.has(fnEnergy) || !sock.has(fnTemp) || sock.has(fnHKR) ||
		sock.Switch == nil || sock.Switch.State != "1" || sock.Power.Power != "12500" || sock.Temp.Celsius != "285" {
		t.Errorf("socket %+v", sock)
	}
	hkr := by["11960 0000001"]
	if !hkr.has(fnHKR) || hkr.HKR == nil || hkr.HKR.Tsoll != "44" || hkr.HKR.Komfort != "44" || hkr.HKR.Absenk != "36" || hkr.Battery != "80" {
		t.Errorf("thermostat %+v", hkr)
	}
	if b := by["11960 0000002"]; len(b.Buttons) != 2 || b.Buttons[0].LastPress != "1000" || b.Buttons[0].Name != "Taster Flur: Oben" {
		t.Errorf("buttons %+v", b.Buttons)
	}
	if h := by["11960 0000003"]; h.Humidity == nil || h.Humidity.Rel != "48" || !h.has(fnHumidity) {
		t.Errorf("humidity %+v", h)
	}
	if l := by["13077 0000258-1"]; l.SimpleOnOff == nil || l.Level == nil || l.Level.Percent != "50" || !l.has(fnLight) {
		t.Errorf("lamp %+v", l)
	}
	if by["13077 0000300-1"].Alert == nil {
		t.Error("alert node")
	}
	for _, bad := range []string{"", "<devicelist><device>", "garbage"} {
		f.setList(bad)
		if _, err := newAHAClient(f, ahaPBKDF2Password).deviceList(context.Background()); !errors.Is(err, errInvalidReply) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestAHACommands(t *testing.T) {
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	a := newAHAClient(f, ahaPBKDF2Password)
	ctx := context.Background()
	for _, err := range []error{
		a.setSwitch(ctx, "08761 0000434", true),
		a.setSwitch(ctx, "08761 0000434", false),
		a.setSimpleOnOff(ctx, "13077 0000258-1", true),
		a.setHKRTarget(ctx, "11960 0000001", 253),
		a.setHKRTarget(ctx, "11960 0000001", 41),
		a.setLevelPercentage(ctx, "13077 0000258-1", 30),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"setswitchon ain=08761 0000434", "setswitchoff ain=08761 0000434", "setsimpleonoff ain=13077 0000258-1 onoff=1",
		"sethkrtsoll ain=11960 0000001 param=253", "sethkrtsoll ain=11960 0000001 param=41", "setlevelpercentage ain=13077 0000258-1 level=30"}
	got := f.cmdLog()
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("command %d: %q, want %q", i, got[i], want[i])
		}
	}
}

func TestAHAValueParsing(t *testing.T) {
	for in, ok := range map[string]bool{"": false, "inval": false, " 12 ": true, "-9999": true, "x": false, "NaN": false} {
		if _, got := ahaNumber(in); got != ok {
			t.Errorf("number %q: %v", in, got)
		}
	}
	if v, ok := ahaFlag("1"); !ok || !v {
		t.Error("flag 1")
	}
	if v, ok := ahaFlag("0"); !ok || v {
		t.Error("flag 0")
	}
	if _, ok := ahaFlag(""); ok {
		t.Error("empty flag is unknown")
	}
}
