package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	socketID = "aha-08761_0000434"
	hkrID    = "aha-11960_0000001"
	lampID   = "aha-13077_0000258-1"
)

func shBox(t *testing.T) (*testBox, *fakeAHA) {
	t.Helper()
	r := newRouterFake(t)
	a := newTestAHA(t)
	b := newTestBox(t, r.fakeTR, a, cfgWith(`"presence":false`))
	b.round()
	return b, a
}

func TestSmartHomeSocket(t *testing.T) {
	b, _ := shBox(t)
	dev, ok := b.out.device(socketID)
	if !ok {
		t.Fatalf("no socket device, have %v", b.out.deviceIDs())
	}
	if dev.Name != "Steckdose" || dev.Model != "FRITZ!DECT 200" || dev.Manufacturer != "AVM" ||
		len(dev.Identifiers) != 1 || dev.Identifiers[0].Value != "08761 0000434" {
		t.Fatalf("device %+v", dev)
	}
	if !slices.Equal(capKeys(dev), []string{"switch", "temperature", "power", "energy", "voltage", "firmware"}) {
		t.Fatalf("capabilities %v", capKeys(dev))
	}
	sw := capByKey(t, dev, "switch")
	if sw.Type != pluginsdk.TypeSwitch || sw.DisplayHint != "outlet" || !sw.ConfirmsState || sw.Name != "Schalter" {
		t.Errorf("switch %+v", sw)
	}
	if b.val(socketID + "-switch")["on"] != true {
		t.Error("switch state")
	}
	vals := map[string]float64{"temperature": 28.5, "power": 12.5, "energy": 707, "voltage": 230.252}
	for k, want := range vals {
		if got, _ := b.val(socketID + "-" + k)["value"].(float64); !approx(got, want) {
			t.Errorf("%s: %v, want %v", k, got, want)
		}
	}
	if c := capByKey(t, dev, "energy"); c.Attributes["unit"] != "Wh" || c.Attributes["state_class"] != "total_increasing" {
		t.Errorf("energy %+v", c.Attributes)
	}
	if c := capByKey(t, dev, "power"); c.Attributes["unit"] != "W" || c.Attributes["state_class"] != "measurement" {
		t.Errorf("power %+v", c.Attributes)
	}
	if c := capByKey(t, dev, "temperature"); c.DisplayHint != "temperature" || c.Attributes["unit"] != "°C" {
		t.Errorf("temperature %+v", c)
	}
	// The repeater has a temperature sensor and nothing else; the group is no device.
	rep, ok := b.out.device("aha-08761_1048079")
	if !ok || !slices.Equal(capKeys(rep), []string{"temperature", "firmware"}) {
		t.Errorf("repeater %+v", rep)
	}
	for _, id := range b.out.deviceIDs() {
		if strings.Contains(id, "65_3A") {
			t.Errorf("group reported as a device: %s", id)
		}
	}
}

func TestSmartHomeThermostat(t *testing.T) {
	b, _ := shBox(t)
	dev, _ := b.out.device(hkrID)
	if !slices.Equal(capKeys(dev), []string{"climate", "window_open", "boost", "comfort_temperature", "eco_temperature", "error_code", "battery", "firmware"}) {
		t.Fatalf("capabilities %v", capKeys(dev))
	}
	c := capByKey(t, dev, "climate")
	if c.Type != pluginsdk.TypeClimate || !c.ConfirmsState || c.Name != "Heizkörperregler" {
		t.Fatalf("climate %+v", c)
	}
	modes, _ := c.Attributes["modes"].([]string)
	if !slices.Equal(modes, []string{"off", "heat", "comfort", "eco", "on"}) {
		t.Errorf("modes %v", c.Attributes["modes"])
	}
	labels, _ := c.Attributes["mode_labels"].(map[string]any)
	if labels["comfort"] != "Komfort" || labels["off"] != "Aus" || labels["eco"] != "Absenken" {
		t.Errorf("mode labels %v", labels)
	}
	if c.Attributes["min_temperature"] != 8.0 || c.Attributes["max_temperature"] != 28.0 || c.Attributes["temperature_step"] != 0.5 {
		t.Errorf("ranges %v", c.Attributes)
	}
	// tsoll 44 = 22 °C equals the comfort temperature; tist 42 = 21 °C.
	st := b.val(hkrID + "-climate")
	if st["mode"] != "comfort" || st["target_temperature"] != 22.0 || st["current_temperature"] != 21.0 {
		t.Errorf("state %v", st)
	}
	if b.val(hkrID + "-window_open")["on"] != false {
		t.Error("window")
	}
	if b.val(hkrID + "-battery")["value"] != 80.0 {
		t.Errorf("battery %v", b.val(hkrID+"-battery"))
	}
	if e := capByKey(t, dev, "error_code"); !e.Diagnostic || e.Attributes["value_labels"] == nil {
		t.Errorf("error_code %+v", e)
	}
	if b.val(hkrID + "-error_code")["value"] != "none" {
		t.Errorf("error %v", b.val(hkrID+"-error_code"))
	}
}

func TestSmartHomeSingleValues(t *testing.T) {
	b, a := shBox(t)
	dev, _ := b.out.device(hkrID)
	if c := capByKey(t, dev, "firmware"); !c.Diagnostic || c.Type != pluginsdk.TypeSensor || c.Name != "Firmware" {
		t.Errorf("firmware %+v", c)
	}
	if b.val(hkrID + "-firmware")["value"] != "05.21" {
		t.Errorf("firmware %v", b.val(hkrID+"-firmware"))
	}
	if c := capByKey(t, dev, "boost"); c.Type != pluginsdk.TypeBinarySensor || c.Name != "Boost aktiv" {
		t.Errorf("boost %+v", c)
	}
	if b.val(hkrID + "-boost")["on"] != false {
		t.Errorf("boost %v", b.val(hkrID+"-boost"))
	}
	for key, want := range map[string]float64{"comfort_temperature": 22.0, "eco_temperature": 18.0} {
		c := capByKey(t, dev, key)
		if c.Type != pluginsdk.TypeSensor || c.DisplayHint != "temperature" || c.Attributes["unit"] != "°C" || c.Attributes["state_class"] != "measurement" {
			t.Errorf("%s %+v", key, c)
		}
		if got := b.val(hkrID + "-" + key)["value"]; got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	if c := capByKey(t, dev, "comfort_temperature"); c.Name != "Komforttemperatur" {
		t.Errorf("name %q", c.Name)
	}

	// Boost on, comfort "on" (254), eco half degree.
	xml := strings.Replace(deviceListXML, "<boostactive>0</boostactive>", "<boostactive>1</boostactive>", 1)
	xml = strings.Replace(xml, "<komfort>44</komfort>", "<komfort>254</komfort>", 1)
	xml = strings.Replace(xml, "<absenk>36</absenk>", "<absenk>35</absenk>", 1)
	a.setList(xml)
	b.round()
	if b.val(hkrID + "-boost")["on"] != true {
		t.Errorf("boost %v", b.val(hkrID+"-boost"))
	}
	if st := b.out.state(hkrID + "-comfort_temperature"); st.avail != pluginsdk.Unavailable || st.reason != "no_value" {
		t.Errorf("comfort 254 must be unknown: %+v", st)
	}
	if b.val(hkrID + "-eco_temperature")["value"] != 17.5 {
		t.Errorf("eco %v", b.val(hkrID+"-eco_temperature"))
	}

	// Missing data: no capabilities.
	xml = strings.Replace(deviceListXML, "<boostactive>0</boostactive>", "", 1)
	xml = strings.Replace(xml, "<komfort>44</komfort>", "", 1)
	xml = strings.Replace(xml, "<absenk>36</absenk>", "", 1)
	xml = strings.Replace(xml, ` fwversion="05.21"`, "", 1)
	b3, a3 := shBox(t)
	a3.setList(xml)
	b3.round()
	dev, _ = b3.out.device(hkrID)
	for _, k := range []string{"boost", "comfort_temperature", "eco_temperature", "firmware"} {
		if hasCap(dev, k) {
			t.Errorf("%s without data", k)
		}
	}
	if !hasCap(dev, "climate") {
		t.Error("climate lost")
	}
}

func TestThermostatSpecialValuesAndHalfDegrees(t *testing.T) {
	cases := []struct {
		tsoll, tist string
		mode        string
		target      any // nil: no target
		current     any
	}{
		{"253", "42", "off", nil, 21.0},
		{"254", "42", "on", nil, 21.0},
		{"41", "43", "heat", 20.5, 21.5},
		{"36", "42", "eco", 18.0, 21.0},
		{"16", "42", "heat", 8.0, 21.0},
		{"56", "", "heat", 28.0, 21.0}, // tist unknown: falls back to the temperature node (210 = 21 °C)
	}
	for _, tc := range cases {
		b, a := shBox(t)
		xml := strings.Replace(deviceListXML, "<tsoll>44</tsoll>", "<tsoll>"+tc.tsoll+"</tsoll>", 1)
		xml = strings.Replace(xml, "<tist>42</tist>", "<tist>"+tc.tist+"</tist>", 1)
		a.setList(xml)
		b.round()
		st := b.val(hkrID + "-climate")
		if st["mode"] != tc.mode || st["target_temperature"] != tc.target || st["current_temperature"] != tc.current {
			t.Errorf("tsoll %s tist %q: %v, want mode %s target %v current %v", tc.tsoll, tc.tist, st, tc.mode, tc.target, tc.current)
		}
	}
}

func TestThermostatCommands(t *testing.T) {
	b, a := shBox(t)
	ctx := context.Background()
	id := hkrID + "-climate"
	var pe *pluginsdk.Error
	steps := []struct {
		name string
		args map[string]any
		want string
	}{
		{"set_target_temperature", map[string]any{"value": 21.5}, "sethkrtsoll ain=11960 0000001 param=43"},
		{"set_target_temperature", map[string]any{"value": 8.0}, "sethkrtsoll ain=11960 0000001 param=16"},
		{"set_target_temperature", map[string]any{"value": 28.0}, "sethkrtsoll ain=11960 0000001 param=56"},
		{"set_mode", map[string]any{"mode": "off"}, "sethkrtsoll ain=11960 0000001 param=253"},
		{"set_mode", map[string]any{"mode": "on"}, "sethkrtsoll ain=11960 0000001 param=254"},
		{"set_mode", map[string]any{"mode": "comfort"}, "sethkrtsoll ain=11960 0000001 param=44"},
		{"set_mode", map[string]any{"mode": "eco"}, "sethkrtsoll ain=11960 0000001 param=36"},
	}
	for _, s := range steps {
		before := len(a.cmdLog())
		if err := b.h.Command(ctx, id, s.name, s.args); err != nil {
			t.Fatalf("%s %v: %v", s.name, s.args, err)
		}
		got := a.cmdLog()
		if len(got) != before+1 || got[before] != s.want {
			t.Errorf("%s %v: sent %v, want %q", s.name, s.args, got[before:], s.want)
		}
	}
	// heat while a normal setpoint is set keeps it (no command); no command is sent for it.
	before := len(a.cmdLog())
	if err := b.h.Command(ctx, id, "set_mode", map[string]any{"mode": "heat"}); err != nil || len(a.cmdLog()) != before {
		t.Errorf("heat on a normal setpoint: %v, %v", err, a.cmdLog()[before:])
	}
	for _, bad := range []struct {
		name string
		args map[string]any
	}{
		{"set_target_temperature", map[string]any{"value": 7.9}},
		{"set_target_temperature", map[string]any{"value": 28.5}},
		{"set_target_temperature", map[string]any{"value": "warm"}},
		{"set_target_temperature", nil},
		{"set_mode", map[string]any{"mode": "turbo"}},
		{"set_mode", nil},
		{"explode", nil},
	} {
		if err := b.h.Command(ctx, id, bad.name, bad.args); !errors.As(err, &pe) || pe.Code != "invalid_args" {
			t.Errorf("%s %v: %v", bad.name, bad.args, err)
		}
	}
	if n := len(a.cmdLog()); n != before {
		t.Errorf("rejected commands must not reach the box: %v", a.cmdLog()[before:])
	}
	// Off first, then heat: the comfort temperature is the fallback.
	a.setList(strings.Replace(deviceListXML, "<tsoll>44</tsoll>", "<tsoll>253</tsoll>", 1))
	b.round()
	if err := b.h.Command(ctx, id, "set_mode", map[string]any{"mode": "heat"}); err != nil {
		t.Fatal(err)
	}
	if got := a.cmdLog(); got[len(got)-1] != "sethkrtsoll ain=11960 0000001 param=44" {
		t.Errorf("heat after off: %v", got[len(got)-1])
	}
	if len(b.h.refresh) != 1 {
		t.Error("refresh after a command")
	}
}

func TestSmartHomeSwitchCommands(t *testing.T) {
	b, a := shBox(t)
	ctx := context.Background()
	id := socketID + "-switch"
	for _, name := range []string{"turn_off", "turn_on", "toggle"} {
		if err := b.h.Command(ctx, id, name, nil); err != nil {
			t.Fatal(err)
		}
	}
	got := a.cmdLog()
	want := []string{"setswitchoff ain=08761 0000434", "setswitchon ain=08761 0000434", "setswitchoff ain=08761 0000434"}
	if !slices.Equal(got[len(got)-3:], want) {
		t.Errorf("commands %v", got[len(got)-3:])
	}
	var pe *pluginsdk.Error
	if err := b.h.Command(ctx, id, "dim", nil); !errors.As(err, &pe) || pe.Code != "invalid_args" {
		t.Errorf("dim: %v", err)
	}
	// A dead session is renewed transparently.
	a.mu.Lock()
	a.expireNext = true
	a.mu.Unlock()
	if err := b.h.Command(ctx, id, "turn_on", nil); err != nil {
		t.Fatalf("after the session expired: %v", err)
	}
	// No right: reported with a code.
	a.mu.Lock()
	a.forbidAll = true
	a.mu.Unlock()
	if err := b.h.Command(ctx, id, "turn_on", nil); !errors.As(err, &pe) || pe.Code != "no_permission" {
		t.Errorf("403: %v", err)
	}
}

func TestSmartHomeLight(t *testing.T) {
	b, a := shBox(t)
	dev, ok := b.out.device(lampID)
	if !ok || !slices.Equal(capKeys(dev), []string{"light", "firmware"}) {
		t.Fatalf("lamp %+v", dev)
	}
	if c := capByKey(t, dev, "light"); c.Type != pluginsdk.TypeLight || !c.ConfirmsState {
		t.Errorf("light %+v", c)
	}
	if st := b.val(lampID + "-light"); st["on"] != true || st["brightness"] != 50.0 {
		t.Errorf("state %v", st)
	}
	ctx := context.Background()
	if err := b.h.Command(ctx, lampID+"-light", "set_brightness", map[string]any{"value": 30.0}); err != nil {
		t.Fatal(err)
	}
	if err := b.h.Command(ctx, lampID+"-light", "turn_off", nil); err != nil {
		t.Fatal(err)
	}
	got := a.cmdLog()
	if got[len(got)-2] != "setlevelpercentage ain=13077 0000258-1 level=30" || got[len(got)-1] != "setsimpleonoff ain=13077 0000258-1 onoff=0" {
		t.Errorf("commands %v", got[len(got)-2:])
	}
	var pe *pluginsdk.Error
	if err := b.h.Command(ctx, lampID+"-light", "set_brightness", map[string]any{"value": 101.0}); !errors.As(err, &pe) || pe.Code != "invalid_args" {
		t.Errorf("brightness out of range: %v", err)
	}
}

func TestSmartHomeSensorsAndButtons(t *testing.T) {
	b, a := shBox(t)
	// FRITZ!DECT 440: button, temperature, humidity, battery.
	d440 := "aha-11960_0000003"
	dev, _ := b.out.device(d440)
	if !slices.Equal(capKeys(dev), []string{"temperature", "humidity", "button_1", "battery", "firmware"}) {
		t.Fatalf("440 capabilities %v", capKeys(dev))
	}
	if b.val(d440 + "-humidity")["value"] != 48.0 || b.val(d440 + "-battery")["value"] != 55.0 {
		t.Error("humidity/battery")
	}
	if c := capByKey(t, dev, "humidity"); c.DisplayHint != "humidity" || c.Attributes["unit"] != "%" {
		t.Errorf("humidity %+v", c)
	}
	if c := capByKey(t, dev, "battery"); c.DisplayHint != "battery" {
		t.Errorf("battery %+v", c)
	}
	// FRITZ!DECT 400: two buttons, named by the box or numbered.
	d400 := "aha-11960_0000002"
	dev, _ = b.out.device(d400)
	if !slices.Equal(capKeys(dev), []string{"button_1", "button_2", "battery", "firmware"}) {
		t.Fatalf("400 capabilities %v", capKeys(dev))
	}
	if c := capByKey(t, dev, "button_1"); c.Type != pluginsdk.TypeEvent || c.Name != "Taster Flur: Oben" {
		t.Errorf("button_1 %+v", c)
	}
	if capByKey(t, dev, "button_2").Name != "Taste 2" {
		t.Errorf("button_2 %+v", capByKey(t, dev, "button_2"))
	}
	// The first poll is the baseline: no press is invented.
	if st := b.out.state(d400 + "-button_1"); st.value != nil || st.avail != pluginsdk.Available {
		t.Errorf("baseline %+v", st)
	}
	b.round()
	if st := b.out.state(d400 + "-button_1"); st.value != nil {
		t.Errorf("no press yet, got %+v", st)
	}
	// A newer timestamp is a press; the same timestamp again is not.
	a.setList(strings.Replace(deviceListXML, "<lastpressedtimestamp>1000</lastpressedtimestamp>", "<lastpressedtimestamp>2000</lastpressedtimestamp>", 1))
	b.round()
	if st := b.val(d400 + "-button_1"); st["event"] != "press" || st["seq"] != 1.0 {
		t.Fatalf("press: %v", st)
	}
	b.round()
	if st := b.val(d400 + "-button_1"); st["seq"] != 1.0 {
		t.Fatalf("the same press must not count twice: %v", st)
	}
	a.setList(strings.Replace(deviceListXML, "<lastpressedtimestamp>1000</lastpressedtimestamp>", "<lastpressedtimestamp>2500</lastpressedtimestamp>", 1))
	b.round()
	if st := b.val(d400 + "-button_1"); st["seq"] != 2.0 {
		t.Fatalf("second press: %v", st)
	}
	// Buttons take no commands.
	var pe *pluginsdk.Error
	if err := b.h.Command(context.Background(), d400+"-button_1", "press", nil); !errors.As(err, &pe) {
		t.Errorf("event command: %v", err)
	}
}

func TestSmartHomeAbsentDeviceAndAlarm(t *testing.T) {
	b, a := shBox(t)
	id := "aha-13077_0000300-1"
	st := b.out.state(id + "-alert")
	if st.avail != pluginsdk.Unavailable || st.reason != pluginsdk.ReasonNoResponse {
		t.Fatalf("a device that is not connected: %+v", st)
	}
	a.setList(strings.Replace(deviceListXML, "<present>0</present>", "<present>1</present>", 1))
	b.round()
	st = b.out.state(id + "-alert")
	if st.avail != pluginsdk.Available || st.value["on"] != true {
		t.Fatalf("connected alarm sensor: %+v", st)
	}
	if capByKey(t, mustDevice(t, b, id), "alert").Type != pluginsdk.TypeBinarySensor {
		t.Error("alert type")
	}
}

func TestSmartHomeUnknownValues(t *testing.T) {
	b, a := shBox(t)
	xml := strings.Replace(deviceListXML, "<power>12500</power>", "<power>inval</power>", 1)
	xml = strings.Replace(xml, "<state>1</state><mode>auto</mode><lock>0</lock>", "<state></state><mode>auto</mode><lock>0</lock>", 1)
	a.setList(xml)
	b.round()
	if st := b.out.state(socketID + "-power"); st.avail != pluginsdk.Unavailable {
		t.Errorf("power inval: %+v", st)
	}
	if st := b.out.state(socketID + "-switch"); st.avail != pluginsdk.Unavailable {
		t.Errorf("unknown switch state: %+v", st)
	}
	b.assertAvail(socketID+"-energy", pluginsdk.Available)
}

func mustDevice(t *testing.T, b *testBox, id string) pluginsdk.Device {
	t.Helper()
	d, ok := b.out.device(id)
	if !ok {
		t.Fatalf("no device %s", id)
	}
	return d
}

func TestSmartHomeDevicesComeAndGo(t *testing.T) {
	b, a := shBox(t)
	if _, ok := b.out.device(socketID); !ok {
		t.Fatal("socket")
	}
	without := deviceListXML[:strings.Index(deviceListXML, `<device identifier="08761 0000434"`)] + deviceListXML[strings.Index(deviceListXML, `<device identifier="08761 1048079"`):]
	a.setList(without)
	b.round()
	if _, ok := b.out.device(socketID); !ok || slices.Contains(b.out.removed, socketID) {
		t.Fatal("one list without the device must not remove it")
	}
	b.round()
	if _, ok := b.out.device(socketID); ok || !slices.Contains(b.out.removed, socketID) {
		t.Fatalf("two lists without the device: it must be removed (%v)", b.out.removed)
	}
	var pe *pluginsdk.Error
	if err := b.h.Command(context.Background(), socketID+"-switch", "turn_on", nil); !errors.As(err, &pe) || pe.Code != "invalid_args" {
		t.Errorf("command for a removed device: %v", err)
	}
	// It comes back.
	a.setList(deviceListXML)
	b.round()
	if _, ok := b.out.device(socketID); !ok {
		t.Fatal("device did not come back")
	}
	if b.val(socketID + "-switch")["on"] != true {
		t.Error("state after return")
	}
	// A failed list does not count as a missing device.
	a.mu.Lock()
	a.forbidAll = true
	a.mu.Unlock()
	for i := 0; i < 4; i++ {
		b.round()
	}
	if _, ok := b.out.device(hkrID); !ok {
		t.Error("devices must stay while the box does not answer")
	}
	if st := b.out.state(socketID + "-switch"); st.avail != pluginsdk.Unavailable || st.reason != "no_permission" {
		t.Errorf("after losing the right: %+v", st)
	}
}

func TestSmartHomeOffDoesNotLogIn(t *testing.T) {
	r := newRouterFake(t)
	a := newTestAHA(t)
	b := newTestBox(t, r.fakeTR, a, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	if logins, _ := a.counts(); logins != 0 || len(a.cmdLog()) != 0 {
		t.Errorf("Smart Home is off: %d logins", logins)
	}
	for _, id := range b.out.deviceIDs() {
		if strings.HasPrefix(id, "aha-") {
			t.Errorf("device %s", id)
		}
	}
	// Turning it on adds the devices, turning it off again removes them.
	if err := b.h.ConfigChanged(context.Background(), []byte(cfgWith(`"presence":false`))); err != nil {
		t.Fatal(err)
	}
	b.round()
	if _, ok := b.out.device(socketID); !ok {
		t.Fatal("devices after enabling")
	}
	if err := b.h.ConfigChanged(context.Background(), []byte(cfgWith(`"smarthome":false,"presence":false`))); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.out.device(socketID); ok || !slices.Contains(b.out.removed, socketID) {
		t.Fatalf("devices after disabling: %v", b.out.deviceIDs())
	}
}

func TestSmartHomeFailureDoesNotDisturbTheRouter(t *testing.T) {
	r := newRouterFake(t)
	a := newTestAHA(t)
	a.mu.Lock()
	a.forbidAll = true
	a.mu.Unlock()
	b := newTestBox(t, r.fakeTR, a, cfgWith(`"presence":false`))
	b.round()
	b.assertAvail(rid+"connected", pluginsdk.Available)
	b.assertAvail(rid+"rate_down", pluginsdk.Available)
	lastErr, _, connected := b.h.health.get()
	if connected || !strings.Contains(lastErr, "right") {
		t.Errorf("status %q connected=%v", lastErr, connected)
	}
}

func TestSmartHomeLogoutOnClose(t *testing.T) {
	b, a := shBox(t)
	b.h.sess.close()
	if _, logouts := a.counts(); logouts != 1 {
		t.Fatalf("%d logouts", logouts)
	}
}

func TestSmartHomeNothingUnchangedIsSentAgain(t *testing.T) {
	b, _ := shBox(t)
	n := b.out.sentCount()
	b.round()
	if m := b.out.sentCount(); m != n {
		t.Fatalf("%d states re-sent", m-n)
	}
}

func TestAHAIDs(t *testing.T) {
	for in, want := range map[string]string{"08761 0000434": "aha-08761_0000434", "13077 0000258-1": "aha-13077_0000258-1",
		"Z0017880108AFB58C0B": "aha-Z0017880108AFB58C0B", "a/b c": "aha-a_b_c"} {
		if got := ahaID(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
