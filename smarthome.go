package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const ahaPrefix = "aha-"

// Thermostat setpoints of the interface are half degrees: 16 (8 °C) to
// 56 (28 °C); 253 means off, 254 on.
const (
	hkrOff   = 253
	hkrOn    = 254
	hkrMin   = 16
	hkrMax   = 56
	minTemp  = 8.0
	maxTemp  = 28.0
	tempStep = 0.5
)

// hkrInfo is what commands need to know about a thermostat's last poll.
type hkrInfo struct {
	tsoll, komfort, absenk int
	known                  bool
}

// ahaID turns an AIN into a device ID: letters, digits, "-" and "_" only.
func ahaID(ain string) string {
	return ahaPrefix + strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '_'
	}, ain)
}

// unknownState marks a value the box does not know right now.
var unknownState = map[string]any{"unknown": true}

func isUnknown(m map[string]any) bool { return m["unknown"] == true }

// capState is a state to report after the device is known to the core.
type capState struct {
	id    string
	value map[string]any // nil: only available (events keep their last value)
}

// ahaSpec is the mapping of one smart home device.
type ahaSpec struct {
	dev    pluginsdk.Device
	states []capState
	routes map[string]routeFn
	absent bool // the box says the device is not connected
}

func ahaInt(s string) (int, bool) {
	f, ok := ahaNumber(s)
	if !ok {
		return 0, false
	}
	return int(f), true
}

// mapAHA maps a device of the device list to capabilities, states and
// commands by its function bitmask.
func (s *session) mapAHA(d ahaDevice) ahaSpec {
	id := ahaID(d.Identifier)
	b := capBuilder{dev: id, locale: s.locale}
	t := func(k string) string { return text(s.locale, k) }
	name := cleanText(d.Name, 64)
	if name == "" {
		name = cleanText(d.Product, 64)
	}
	if name == "" {
		name = d.Identifier
	}
	manuf := cleanText(d.Manuf, 32)
	if manuf == "" {
		manuf = "AVM"
	}
	spec := ahaSpec{routes: map[string]routeFn{}}
	spec.dev = pluginsdk.Device{ExternalID: id, Name: name, Manufacturer: manuf, Model: cleanText(d.Product, 64),
		Identifiers: []pluginsdk.Identifier{{Kind: "serial", Value: d.Identifier}}}
	if present, ok := ahaFlag(d.Present); ok && !present {
		spec.absent = true
	}
	ain := d.Identifier
	add := func(c pluginsdk.Capability, value map[string]any) {
		spec.dev.Capabilities = append(spec.dev.Capabilities, c)
		spec.states = append(spec.states, capState{id: c.ExternalID, value: value})
	}
	sensor := func(key string, attrs map[string]any, hint string, diag bool, v float64) {
		c := b.cap(key, t(key), pluginsdk.TypeSensor, attrs)
		c.DisplayHint, c.Diagnostic = hint, diag
		add(c, map[string]any{"value": round3(v)})
	}
	mask := d.mask()

	switch {
	case mask&fnLight != 0 && d.SimpleOnOff != nil:
		on, ok := ahaFlag(d.SimpleOnOff.State)
		c := b.cap("light", t("light"), pluginsdk.TypeLight, nil)
		c.ConfirmsState = true
		st := unknownState
		if ok {
			st = map[string]any{"on": on}
			if pct, ok := levelPercent(d); ok {
				st["brightness"] = pct
			}
			s.rememberOn(c.ExternalID, on)
		}
		add(c, st)
		spec.routes[c.ExternalID] = s.lightRoute(c.ExternalID, ain, d.Level != nil)
	case mask&fnOutlet != 0 && d.Switch != nil:
		on, ok := ahaFlag(d.Switch.State)
		c := b.cap("switch", t("switch"), pluginsdk.TypeSwitch, nil)
		c.DisplayHint, c.ConfirmsState = "outlet", true
		st := unknownState
		if ok {
			st = map[string]any{"on": on}
			s.rememberOn(c.ExternalID, on)
		}
		add(c, st)
		spec.routes[c.ExternalID] = s.switchRoute(c.ExternalID, func(ctx context.Context, on bool) error {
			return s.aha.setSwitch(ctx, ain, on)
		})
	case mask&fnOnOff != 0 && d.SimpleOnOff != nil:
		on, ok := ahaFlag(d.SimpleOnOff.State)
		c := b.cap("switch", t("switch"), pluginsdk.TypeSwitch, nil)
		c.ConfirmsState = true
		st := unknownState
		if ok {
			st = map[string]any{"on": on}
			s.rememberOn(c.ExternalID, on)
		}
		add(c, st)
		spec.routes[c.ExternalID] = s.switchRoute(c.ExternalID, func(ctx context.Context, on bool) error {
			return s.aha.setSimpleOnOff(ctx, ain, on)
		})
	}

	if mask&fnHKR != 0 && d.HKR != nil {
		s.mapThermostat(&spec, b, d)
	} else if mask&fnTemp != 0 && d.Temp != nil {
		if v, ok := ahaNumber(d.Temp.Celsius); ok {
			sensor("temperature", measurement("°C"), "temperature", false, v/10)
		} else {
			spec.unknown(b, "temperature", t("temperature"), pluginsdk.TypeSensor, measurement("°C"), "temperature")
		}
	}
	if hum := humidityNode(d); mask&fnHumidity != 0 && hum != "" {
		if v, ok := ahaNumber(hum); ok && v >= 0 && v <= 100 {
			sensor("humidity", measurement("%"), "humidity", false, v)
		} else {
			spec.unknown(b, "humidity", t("humidity"), pluginsdk.TypeSensor, measurement("%"), "humidity")
		}
	}
	if mask&fnEnergy != 0 && d.Power != nil {
		if v, ok := ahaNumber(d.Power.Power); ok {
			sensor("power", measurement("W"), "", false, v/1000)
		} else {
			spec.unknown(b, "power", t("power"), pluginsdk.TypeSensor, measurement("W"), "")
		}
		if v, ok := ahaNumber(d.Power.Energy); ok {
			sensor("energy", counter("Wh"), "", false, v)
		} else {
			spec.unknown(b, "energy", t("energy"), pluginsdk.TypeSensor, counter("Wh"), "")
		}
		if v, ok := ahaNumber(d.Power.Voltage); ok {
			sensor("voltage", measurement("V"), "", false, v/1000)
		} else {
			spec.unknown(b, "voltage", t("voltage"), pluginsdk.TypeSensor, measurement("V"), "")
		}
	}
	if mask&fnAlarm != 0 && d.Alert != nil {
		c := b.cap("alert", t("alert"), pluginsdk.TypeBinarySensor, nil)
		if on, ok := ahaFlag(d.Alert.State); ok {
			add(c, map[string]any{"on": on})
		} else {
			add(c, unknownState)
		}
	}
	if mask&fnButton != 0 {
		for i, btn := range d.Buttons {
			key := "button_" + strconv.Itoa(i+1)
			label := cleanText(btn.Name, 64)
			if label == "" {
				label = fmt.Sprintf(t("button"), i+1)
			}
			c := b.cap(key, label, pluginsdk.TypeEvent, nil)
			add(c, s.buttonState(c.ExternalID, btn.LastPress))
		}
	}
	if bat, ok := batteryOf(d); ok {
		sensor("battery", measurement("%"), "battery", false, bat)
	}
	if fw := cleanText(d.Firmware, 64); fw != "" {
		c := b.cap("firmware", t("firmware"), pluginsdk.TypeSensor, nil)
		c.Diagnostic = true
		add(c, map[string]any{"value": fw})
	}
	return spec
}

// unknown adds a capability whose value the box does not know right now.
func (sp *ahaSpec) unknown(b capBuilder, key, name, typ string, attrs map[string]any, hint string) {
	c := b.cap(key, name, typ, attrs)
	c.DisplayHint = hint
	sp.dev.Capabilities = append(sp.dev.Capabilities, c)
	sp.states = append(sp.states, capState{id: c.ExternalID, value: unknownState})
}

func humidityNode(d ahaDevice) string {
	if d.Humidity != nil {
		return d.Humidity.Rel
	}
	if d.AVMButton != nil && d.AVMButton.Humidity != nil {
		return d.AVMButton.Humidity.Rel
	}
	return ""
}

func batteryOf(d ahaDevice) (float64, bool) {
	if v, ok := ahaNumber(d.Battery); ok && v >= 0 && v <= 100 {
		return v, true
	}
	if d.HKR != nil {
		if v, ok := ahaNumber(d.HKR.Battery); ok && v >= 0 && v <= 100 {
			return v, true
		}
	}
	return 0, false
}

func levelPercent(d ahaDevice) (int, bool) {
	if d.Level == nil {
		return 0, false
	}
	if v, ok := ahaNumber(d.Level.Percent); ok && v >= 0 && v <= 100 {
		return int(math.Round(v)), true
	}
	if v, ok := ahaNumber(d.Level.Level); ok && v >= 0 && v <= 255 {
		return int(math.Round(v * 100 / 255)), true
	}
	return 0, false
}

func (s *session) rememberOn(id string, on bool) {
	s.mu.Lock()
	s.bools[id] = on
	s.mu.Unlock()
}

// buttonState turns the timestamp of the last press into an event state: the
// first poll only sets the baseline, a newer timestamp is a press.
func (s *session) buttonState(id, ts string) map[string]any {
	n, ok := ahaNumber(ts)
	if !ok || n <= 0 {
		return nil
	}
	cur := int64(n)
	prev, seen := s.press[id]
	s.press[id] = cur
	if !seen || cur == prev {
		return nil
	}
	s.seq[id]++
	return map[string]any{"event": pluginsdk.EventPress, "seq": s.seq[id]}
}

// mapThermostat adds the climate capability and its companions.
func (s *session) mapThermostat(spec *ahaSpec, b capBuilder, d ahaDevice) {
	t := func(k string) string { return text(s.locale, k) }
	h := d.HKR
	info := hkrInfo{}
	tsoll, okT := ahaInt(h.Tsoll)
	info.tsoll, info.known = tsoll, okT
	info.komfort, _ = ahaInt(h.Komfort)
	info.absenk, _ = ahaInt(h.Absenk)
	s.mu.Lock()
	s.hkr[d.Identifier] = info
	s.mu.Unlock()

	attrs := map[string]any{
		"modes": climateModes, "mode_labels": modeLabels(s.locale),
		"min_temperature": minTemp, "max_temperature": maxTemp, "temperature_step": tempStep,
	}
	c := b.cap("climate", t("climate"), pluginsdk.TypeClimate, attrs)
	c.ConfirmsState = true
	st := map[string]any{}
	if okT {
		st["mode"] = hkrMode(info)
		if tsoll != hkrOff && tsoll != hkrOn {
			st["target_temperature"] = float64(clampInt(tsoll, hkrMin, hkrMax)) / 2
		}
	}
	if tist, ok := ahaInt(h.Tist); ok && tist >= 0 && tist <= 120 {
		st["current_temperature"] = float64(tist) / 2
	} else if v, ok := tempOf(d); ok {
		st["current_temperature"] = v
	}
	if len(st) == 0 {
		st = unknownState
	}
	spec.dev.Capabilities = append(spec.dev.Capabilities, c)
	spec.states = append(spec.states, capState{id: c.ExternalID, value: st})
	spec.routes[c.ExternalID] = s.climateRoute(d.Identifier)

	win := h.WindowOpen
	if strings.TrimSpace(win) == "" {
		win = h.WindowAlt
	}
	if on, ok := ahaFlag(win); ok {
		w := b.cap("window_open", t("window_open"), pluginsdk.TypeBinarySensor, nil)
		w.DisplayHint = "window"
		spec.dev.Capabilities = append(spec.dev.Capabilities, w)
		spec.states = append(spec.states, capState{id: w.ExternalID, value: map[string]any{"on": on}})
	}
	if on, ok := ahaFlag(h.Boost); ok {
		bo := b.cap("boost", t("boost"), pluginsdk.TypeBinarySensor, nil)
		spec.dev.Capabilities = append(spec.dev.Capabilities, bo)
		spec.states = append(spec.states, capState{id: bo.ExternalID, value: map[string]any{"on": on}})
	}
	for _, p := range []struct{ key, raw string }{{"comfort_temperature", h.Komfort}, {"eco_temperature", h.Absenk}} {
		n, ok := ahaInt(p.raw)
		if !ok {
			continue
		}
		c := b.cap(p.key, t(p.key), pluginsdk.TypeSensor, measurement("°C"))
		c.DisplayHint = "temperature"
		st := unknownState // 253/254 (off/on) and anything out of range have no temperature
		if n >= hkrMin && n <= hkrMax {
			st = map[string]any{"value": float64(n) / 2}
		}
		spec.dev.Capabilities = append(spec.dev.Capabilities, c)
		spec.states = append(spec.states, capState{id: c.ExternalID, value: st})
	}
	if code, ok := ahaInt(h.ErrorCode); ok {
		raw := "code_" + strconv.Itoa(code)
		if code >= 0 && code < len(hkrErrors) {
			raw = hkrErrors[code]
		}
		labels := errorLabels(s.locale)
		e := b.cap("error_code", t("error_code"), pluginsdk.TypeSensor, map[string]any{"value_labels": labels})
		e.Diagnostic = true
		spec.dev.Capabilities = append(spec.dev.Capabilities, e)
		spec.states = append(spec.states, capState{id: e.ExternalID, value: map[string]any{"value": raw}})
	}
}

func tempOf(d ahaDevice) (float64, bool) {
	if d.Temp == nil {
		return 0, false
	}
	v, ok := ahaNumber(d.Temp.Celsius)
	return v / 10, ok
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// hkrMode names the mode a setpoint stands for.
func hkrMode(i hkrInfo) string {
	switch {
	case i.tsoll == hkrOff:
		return "off"
	case i.tsoll == hkrOn:
		return "on"
	case i.komfort >= hkrMin && i.tsoll == i.komfort:
		return "comfort"
	case i.absenk >= hkrMin && i.tsoll == i.absenk:
		return "eco"
	}
	return "heat"
}

func numberArg(args map[string]any, name string) (float64, bool) {
	switch v := args[name].(type) {
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case int:
		return float64(v), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}

// climateRoute: set_target_temperature (8 to 28 °C in half degrees) and
// set_mode (off, on, comfort, eco, heat).
func (s *session) climateRoute(ain string) routeFn {
	return func(ctx context.Context, name string, args map[string]any) error {
		switch name {
		case "set_target_temperature":
			v, ok := numberArg(args, "value")
			if !ok || v < minTemp || v > maxTemp {
				return pluginsdk.Errorf("invalid_args", "target temperature must be between 8 and 28 °C")
			}
			return s.aha.setHKRTarget(ctx, ain, int(math.Round(v*2)))
		case "set_mode":
			mode, _ := args["mode"].(string)
			s.mu.Lock()
			info := s.hkr[ain]
			s.mu.Unlock()
			switch mode {
			case "off":
				return s.aha.setHKRTarget(ctx, ain, hkrOff)
			case "on":
				return s.aha.setHKRTarget(ctx, ain, hkrOn)
			case "comfort":
				if info.komfort < hkrMin || info.komfort > hkrMax {
					return pluginsdk.Errorf("unsupported", "the thermostat reports no comfort temperature")
				}
				return s.aha.setHKRTarget(ctx, ain, info.komfort)
			case "eco":
				if info.absenk < hkrMin || info.absenk > hkrMax {
					return pluginsdk.Errorf("unsupported", "the thermostat reports no economy temperature")
				}
				return s.aha.setHKRTarget(ctx, ain, info.absenk)
			case "heat":
				// Heating at a normal setpoint: keep one that is set, else
				// fall back to the comfort temperature.
				if info.known && info.tsoll >= hkrMin && info.tsoll <= hkrMax {
					return nil
				}
				if info.komfort < hkrMin || info.komfort > hkrMax {
					return pluginsdk.Errorf("unsupported", "the thermostat reports no comfort temperature")
				}
				return s.aha.setHKRTarget(ctx, ain, info.komfort)
			}
			return pluginsdk.Errorf("invalid_args", "unknown mode %q", mode)
		}
		return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
	}
}

// lightRoute: turn_on, turn_off, toggle and, if the lamp has a level,
// set_brightness (0 to 100 %).
func (s *session) lightRoute(id, ain string, dimmable bool) routeFn {
	onoff := s.switchRoute(id, func(ctx context.Context, on bool) error { return s.aha.setSimpleOnOff(ctx, ain, on) })
	return func(ctx context.Context, name string, args map[string]any) error {
		if name != "set_brightness" {
			return onoff(ctx, name, args)
		}
		v, ok := numberArg(args, "value")
		if !dimmable || !ok || v < 0 || v > 100 {
			return pluginsdk.Errorf("invalid_args", "brightness must be between 0 and 100")
		}
		return s.aha.setLevelPercentage(ctx, ain, int(math.Round(v)))
	}
}

// retireSmartHome removes the smart home devices of an earlier configuration
// when Smart Home is switched off.
func (s *session) retireSmartHome() {
	if !s.cfg.Smarthome {
		s.retire(ahaPrefix, nil, 0)
	}
}

// smarthomeRound reads the device list and reconciles devices, states and
// commands with it.
func (s *session) smarthomeRound(ctx context.Context) {
	if !s.cfg.Smarthome || s.aha == nil {
		s.retireSmartHome()
		return
	}
	var list []ahaDevice
	if !s.run(ctx, "smart home", s.capIDsOf(ahaPrefix), func() error {
		var err error
		list, err = s.aha.deviceList(ctx)
		return err
	}) {
		return
	}
	desired := map[string]bool{}
	for _, d := range list {
		spec := s.mapAHA(d)
		desired[spec.dev.ExternalID] = true
		if len(spec.dev.Capabilities) == 0 {
			delete(desired, spec.dev.ExternalID)
			continue
		}
		s.upsert(spec.dev)
		for id, fn := range spec.routes {
			s.setRoute(id, fn)
		}
		for _, st := range spec.states {
			switch {
			case spec.absent:
				s.pub.unavailable(st.id, pluginsdk.ReasonNoResponse)
			case st.value == nil:
				s.pub.available(st.id)
			case isUnknown(st.value):
				s.pub.unavailable(st.id, "no_value")
			default:
				s.pub.set(st.id, st.value)
			}
		}
	}
	s.retire(ahaPrefix, desired, removalMisses)
}
