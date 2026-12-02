package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const rid = "fritzbox-"

func TestRouterDeviceAndStates(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	dev, ok := b.out.device("fritzbox")
	if !ok {
		t.Fatal("no router device")
	}
	if dev.Name != "FRITZ!Box" || dev.Manufacturer != "AVM" || dev.Model != "FRITZ!Box 7590" ||
		len(dev.Identifiers) != 1 || dev.Identifiers[0] != (pluginsdk.Identifier{Kind: "serial", Value: "3CA62F000001"}) {
		t.Fatalf("device %+v", dev)
	}
	for _, k := range []string{"connected", "external_ip", "external_ipv6", "rate_down", "rate_up", "max_down", "max_up", "total_received",
		"total_sent", "wan_uptime", "uptime", "model", "firmware", "update_available", "wlan_1", "wlan_2", "wlan_3", "reconnect", "reboot"} {
		if !hasCap(dev, k) {
			t.Errorf("missing capability %s (have %v)", k, capKeys(dev))
		}
	}
	if hasCap(dev, "dsl_down") {
		t.Error("DSL values must not exist on a box without the DSL service")
	}
	b.assertAvail(rid+"connected", pluginsdk.Available)
	checks := map[string]any{"connected": true, "update_available": true, "wlan_1": true, "wlan_3": false}
	for k, want := range checks {
		if got := b.val(rid + k)["on"]; got != want {
			t.Errorf("%s: %v, want %v", k, got, want)
		}
	}
	nums := map[string]float64{"rate_down": 1.0, "rate_up": 0.01, "max_down": 109.999, "max_up": 46.999, "total_received": 90, "total_sent": 5,
		"wan_uptime": 86400, "uptime": 7200}
	for k, want := range nums {
		if got, _ := b.val(rid + k)["value"].(float64); !approx(got, want) {
			t.Errorf("%s: %v, want %v", k, got, want)
		}
	}
	strs := map[string]string{"external_ip": "84.150.1.2", "external_ipv6": "2003:de:1::1", "model": "FRITZ!Box 7590", "firmware": "154.07.57"}
	for k, want := range strs {
		if got := b.val(rid + k)["value"]; got != want {
			t.Errorf("%s: %v, want %v", k, got, want)
		}
	}
	// Types, units, flags and names (German is the default).
	if c := capByKey(t, dev, "rate_down"); c.Type != pluginsdk.TypeSensor || c.Attributes["unit"] != "Mbit/s" || c.Attributes["state_class"] != "measurement" || c.Name != "Download-Rate" {
		t.Errorf("rate_down %+v", c)
	}
	if c := capByKey(t, dev, "total_received"); c.Attributes["state_class"] != "total_increasing" || c.Attributes["unit"] != "GB" {
		t.Errorf("total_received %+v", c)
	}
	if c := capByKey(t, dev, "connected"); c.Type != pluginsdk.TypeBinarySensor || c.Name != "Internetverbindung" || c.Diagnostic {
		t.Errorf("connected %+v", c)
	}
	for _, k := range []string{"external_ip", "external_ipv6", "model", "firmware", "reconnect", "reboot"} {
		if !capByKey(t, dev, k).Diagnostic {
			t.Errorf("%s must be diagnostic", k)
		}
	}
	for _, k := range []string{"reconnect", "reboot"} {
		if capByKey(t, dev, k).Type != pluginsdk.TypeButton {
			t.Errorf("%s must be a button", k)
		}
	}
	if capByKey(t, dev, "reconnect").Name != "Neu verbinden" || capByKey(t, dev, "reboot").Name != "Neustart" {
		t.Error("button names")
	}
	names := map[string]string{"wlan_1": "WLAN 2,4 GHz", "wlan_2": "WLAN 5 GHz", "wlan_3": "Gast-WLAN"}
	for k, want := range names {
		if c := capByKey(t, dev, k); c.Name != want || c.Type != pluginsdk.TypeSwitch || !c.ConfirmsState {
			t.Errorf("%s: %+v", k, c)
		}
	}
	if connected, _, ok := b.h.health.get(); !ok || connected != "" {
		t.Errorf("status after a good round: %q %v", connected, ok)
	}
}

func TestRouterNamesInEnglish(t *testing.T) {
	r := newRouterFake(t)
	box := newTestBoxLocale(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`), "en")
	box.round()
	dev, _ := box.out.device("fritzbox")
	if capByKey(t, dev, "connected").Name != "Internet connection" || capByKey(t, dev, "wlan_3").Name != "Guest Wi-Fi" ||
		capByKey(t, dev, "reboot").Name != "Reboot" || capByKey(t, dev, "reconnect").Name != "Reconnect" {
		t.Errorf("English names: %+v", dev.Capabilities)
	}
}

func TestRouterWithDSL(t *testing.T) {
	r := newRouterFake(t, svcWANDSL)
	r.ok("WANDSLInterfaceConfig:1#GetInfo", "Status", "Up", "DownstreamCurrRate", "108000", "UpstreamCurrRate", "46000",
		"DownstreamNoiseMargin", "95", "UpstreamNoiseMargin", "60")
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	dev, _ := b.out.device("fritzbox")
	for _, k := range []string{"dsl_down", "dsl_up", "dsl_margin_down", "dsl_margin_up"} {
		if !hasCap(dev, k) {
			t.Fatalf("missing %s", k)
		}
	}
	if got, _ := b.val(rid + "dsl_down")["value"].(float64); !approx(got, 108) {
		t.Errorf("dsl_down %v", got)
	}
	if got, _ := b.val(rid + "dsl_margin_down")["value"].(float64); !approx(got, 9.5) {
		t.Errorf("margin %v", got)
	}
	r.ok("WANDSLInterfaceConfig:1#GetInfo", "Status", "NoSignal")
	b.round()
	st := b.out.state(rid + "dsl_down")
	if st.avail != pluginsdk.Unavailable || st.reason != "link_down" {
		t.Errorf("DSL without signal: %+v", st)
	}
}

func TestRouterDisconnected(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	r.ok("WANIPConnection:1#GetStatusInfo", "ConnectionStatus", "Disconnected", "LastConnectionError", "ERROR_ISP_DISCONNECT", "Uptime", "0")
	b.round()
	if b.val(rid + "connected")["on"] != false {
		t.Error("connected must be false")
	}
	if st := b.out.state(rid + "external_ip"); st.avail != pluginsdk.Unavailable || st.reason != "disconnected" {
		t.Errorf("external ip while disconnected: %+v", st)
	}
	if r.called("GetExternalIPAddress") != 0 {
		t.Error("the external address must not be asked for while disconnected")
	}
}

func TestRouterUsesPPPWhenIPIsUnconfigured(t *testing.T) {
	r := newRouterFake(t, svcWANPPP)
	r.ok("WANIPConnection:1#GetStatusInfo", "ConnectionStatus", "Unconfigured", "Uptime", "0")
	r.ok("WANPPPConnection:1#GetStatusInfo", "ConnectionStatus", "Connected", "Uptime", "555")
	r.ok("WANPPPConnection:1#GetExternalIPAddress", "ExternalIPAddress", "91.1.2.3")
	r.ok("WANPPPConnection:1#X_AVM-DE_GetExternalIPv6Address", "ExternalIPv6Address", "")
	r.ok("WANPPPConnection:1#ForceTermination")
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	if got, _ := b.val(rid + "wan_uptime")["value"].(float64); got != 555 {
		t.Errorf("uptime %v", got)
	}
	if b.val(rid + "external_ip")["value"] != "91.1.2.3" {
		t.Errorf("ip %v", b.val(rid+"external_ip"))
	}
	if dev, _ := b.out.device("fritzbox"); hasCap(dev, "external_ipv6") {
		t.Error("an empty IPv6 answer must not create the capability")
	}
	if err := b.h.Command(context.Background(), rid+"reconnect", "press", nil); err != nil {
		t.Fatal(err)
	}
	if r.called("ForceTermination") != 1 {
		t.Errorf("calls %v", r.callLog())
	}
}

func TestRouterCommands(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	ctx := context.Background()
	if err := b.h.Command(ctx, rid+"wlan_3", "turn_on", nil); err != nil {
		t.Fatal(err)
	}
	if !r.wlanOn(3) {
		t.Fatal("guest WLAN not switched on")
	}
	if len(b.h.refresh) != 1 {
		t.Fatal("a command must ask for a refresh right after")
	}
	b.round()
	if b.val(rid + "wlan_3")["on"] != true {
		t.Errorf("state after refresh: %v", b.val(rid+"wlan_3"))
	}
	if err := b.h.Command(ctx, rid+"wlan_1", "toggle", nil); err != nil || r.wlanOn(1) {
		t.Fatalf("toggle of an enabled WLAN: %v on=%v", err, r.wlanOn(1))
	}
	if err := b.h.Command(ctx, rid+"wlan_2", "turn_off", nil); err != nil || r.wlanOn(2) {
		t.Fatalf("turn_off: %v", err)
	}
	if err := b.h.Command(ctx, rid+"reconnect", "press", nil); err != nil {
		t.Fatal(err)
	}
	if err := b.h.Command(ctx, rid+"reboot", "press", nil); err != nil {
		t.Fatal(err)
	}
	if r.called("ForceTermination") != 1 || r.called("Reboot") != 1 {
		t.Errorf("calls %v", r.callLog())
	}
	// Mistakes get codes.
	var pe *pluginsdk.Error
	for _, tc := range []struct {
		id, name string
	}{{rid + "reboot", "turn_on"}, {rid + "wlan_1", "explode"}, {rid + "connected", "turn_on"}, {"nope", "press"}} {
		err := b.h.Command(ctx, tc.id, tc.name, nil)
		if !errors.As(err, &pe) || pe.Code != "invalid_args" {
			t.Errorf("%s %s: %v", tc.id, tc.name, err)
		}
	}
	r.fail("DeviceConfig:1#Reboot", 606, "Action not authorized")
	if err := b.h.Command(ctx, rid+"reboot", "press", nil); !errors.As(err, &pe) || pe.Code != "no_permission" {
		t.Errorf("606: %v", err)
	}
	r.fail("DeviceConfig:1#Reboot", 820, "Internal Error")
	if err := b.h.Command(ctx, rid+"reboot", "press", nil); !errors.As(err, &pe) || pe.Code != "unavailable" {
		t.Errorf("820: %v", err)
	}
}

func TestRouterTogglesAgainstTheLastState(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	// The state is not known, so toggle cannot decide.
	b.h.sess.mu.Lock()
	delete(b.h.sess.bools, rid+"wlan_1")
	b.h.sess.mu.Unlock()
	var pe *pluginsdk.Error
	if err := b.h.Command(context.Background(), rid+"wlan_1", "toggle", nil); !errors.As(err, &pe) || pe.Code != "unavailable" {
		t.Errorf("toggle without a state: %v", err)
	}
}

func TestRouterBlockFailureIsIsolated(t *testing.T) {
	r := newRouterFake(t)
	r.fail("UserInterface:1#GetInfo", 401, "Invalid Action")
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	if st := b.out.state(rid + "update_available"); st.avail != pluginsdk.Unavailable || st.reason != "not_supported" {
		t.Errorf("update_available: %+v", st)
	}
	b.assertAvail(rid+"connected", pluginsdk.Available)
	b.assertAvail(rid+"rate_down", pluginsdk.Available)
	lastErr, _, connected := b.h.health.get()
	if connected || !strings.Contains(lastErr, "not supported") {
		t.Errorf("status: %q connected=%v", lastErr, connected)
	}
}

func TestRouterMissingRightIsReported(t *testing.T) {
	r := newRouterFake(t)
	r.fail("WANCommonInterfaceConfig:1#GetCommonLinkProperties", 606, "Action not authorized")
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	if st := b.out.state(rid + "max_down"); st.avail != pluginsdk.Unavailable || st.reason != "no_permission" {
		t.Errorf("max_down: %+v", st)
	}
	b.assertAvail(rid+"connected", pluginsdk.Available)
}

func TestWrongPasswordMakesEverythingUnavailable(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, `{"host":"fritz.box","username":"smart","password":"wrong-S3CRET","smarthome":false,"presence":false}`)
	b.round()
	st := b.out.state(rid + "connected")
	if st.avail != pluginsdk.Unavailable || st.reason != "auth_failed" {
		t.Fatalf("connected: %+v", st)
	}
	lastErr, _, connected := b.h.health.get()
	if connected || !strings.Contains(lastErr, "authentication failed") {
		t.Errorf("status %q", lastErr)
	}
	assertNoSecrets(t, b, "wrong-S3CRET", "1example!")
}

func TestRouterTransientFailuresKeepValuesThenGoUnavailable(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	b.assertAvail(rid+"connected", pluginsdk.Available)
	r.setDown(true)
	b.round()
	b.round()
	b.assertAvail(rid+"connected", pluginsdk.Available) // two failures: the last values stay
	b.round()
	st := b.out.state(rid + "connected")
	if st.avail != pluginsdk.Unavailable || st.reason != pluginsdk.ReasonNoResponse {
		t.Fatalf("after three failures: %+v", st)
	}
	b.round()
	b.round()
	// The failure is logged once, not once per round and block.
	warns := 0
	for _, l := range b.out.logs {
		if strings.HasPrefix(l, "warn:") {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d warnings for one outage:\n%s", warns, b.out.logText())
	}
	// The round stops at the first failed request instead of timing out ten times.
	if n := r.called("GetInfo"); n > 8 {
		t.Errorf("%d requests during an outage", n)
	}
	r.setDown(false)
	b.round()
	b.assertAvail(rid+"connected", pluginsdk.Available)
	if !strings.Contains(b.out.logText(), "working again") {
		t.Errorf("recovery not logged:\n%s", b.out.logText())
	}
	if _, _, connected := b.h.health.get(); !connected {
		t.Error("status must be connected again")
	}
}

func TestUnchangedStatesAreNotReportedAgain(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	n := b.out.sentCount()
	b.round()
	if m := b.out.sentCount(); m != n {
		t.Fatalf("%d states re-sent although nothing changed", m-n)
	}
}

func TestNoSecretsInAnythingPublished(t *testing.T) {
	r := newRouterFake(t)
	a := newTestAHA(t)
	b := newTestBox(t, r.fakeTR, a, cfgWith(`"presence_devices":["AA:BB:CC:DD:EE:01"]`))
	b.round()
	r.setDown(true)
	b.round()
	assertNoSecrets(t, b, "1example!", "0123456789abcdef", ahaPBKDF2Response, "5A1722", "F758BE72FB999C")
	// Not even in the status of the plugin.
	st, _ := b.h.Action(context.Background(), "status", nil)
	for _, s := range []string{"1example!", "0123456789abcdef", "F758BE72"} {
		if strings.Contains(string(st), s) {
			t.Errorf("status leaks %q: %s", s, st)
		}
	}
}

func assertNoSecrets(t *testing.T, b *testBox, secrets ...string) {
	t.Helper()
	all := b.out.dump()
	for _, s := range secrets {
		if strings.Contains(all, s) {
			t.Errorf("published or logged text contains %q", s)
		}
	}
}

func TestFailedDiscoveryMakesPresenceUnavailableToo(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, `{"host":"fritz.box","username":"smart","password":"wrong","smarthome":false,"presence_devices":["AA:BB:CC:DD:EE:01"]}`)
	b.round()
	if st := b.out.state("presence-aabbccddee01-presence"); st.avail != pluginsdk.Unavailable || st.reason != "auth_failed" {
		t.Fatalf("presence with a rejected password: %+v", st)
	}
	_ = r
}

func TestServiceListIsReadAgainAfterAWhile(t *testing.T) {
	r := newRouterFake(t)
	r.ok("WANDSLInterfaceConfig:1#GetInfo", "Status", "Up", "DownstreamCurrRate", "50000", "UpstreamCurrRate", "10000",
		"DownstreamNoiseMargin", "100", "UpstreamNoiseMargin", "100")
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	if dev, _ := b.out.device("fritzbox"); hasCap(dev, "dsl_down") {
		t.Fatal("no DSL yet")
	}
	r.setServices(append(allServices, svcWANDSL)...)
	b.round()
	if dev, _ := b.out.device("fritzbox"); hasCap(dev, "dsl_down") {
		t.Fatal("the service list must not be read on every poll")
	}
	b.advance(7 * 60 * 60 * 1e9)
	b.round()
	dev, _ := b.out.device("fritzbox")
	if !hasCap(dev, "dsl_down") {
		t.Fatalf("after the firmware added the DSL service: %v", capKeys(dev))
	}
	b.round()
	if got, _ := b.val(rid + "dsl_down")["value"].(float64); !approx(got, 50) {
		t.Errorf("dsl_down %v", got)
	}
}

func TestCommandsAfterAnInvalidConfigurationAreRefused(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	_ = b.h.ConfigChanged(context.Background(), []byte(`{"password":"x","poll_seconds":1}`))
	var pe *pluginsdk.Error
	if err := b.h.Command(context.Background(), rid+"reboot", "press", nil); !errors.As(err, &pe) || pe.Code != "unavailable" {
		t.Fatalf("%v", err)
	}
	if r.called("Reboot") != 0 {
		t.Fatal("the reboot must not reach the box")
	}
}
