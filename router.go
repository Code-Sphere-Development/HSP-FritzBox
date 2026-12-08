package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	routerID = "fritzbox"
	// rediscoverEvery: how often the service list of the box is read again.
	rediscoverEvery = 6 * time.Hour
)

// wlanAP is one WLAN access point of the box (WLANConfiguration:n).
type wlanAP struct {
	n     int
	guest bool
	band  string // "2400", "5000", "6000" or ""
}

// routerFeatures are the parts of the router device that depend on the box:
// they are known after discovery (or, for IPv6, after the first answer).
type routerFeatures struct {
	dsl    bool
	ipv6   bool
	wlans  []wlanAP
	model  string
	serial string
}

// capBuilder fills in what every capability of the plugin shares.
type capBuilder struct {
	dev    string
	locale string
}

func (b capBuilder) cap(key, name, typ string, attrs map[string]any) pluginsdk.Capability {
	return pluginsdk.Capability{ExternalID: capID(b.dev, key), Key: key, Name: name, Type: typ, Attributes: attrs}
}

// measurement is the attribute set of a numeric sensor.
func measurement(unit string) map[string]any {
	return map[string]any{"unit": unit, "state_class": "measurement"}
}

func counter(unit string) map[string]any {
	return map[string]any{"unit": unit, "state_class": "total_increasing"}
}

func (s *session) routerCap(key string) string { return capID(routerID, key) }

func wlanKey(n int) string { return "wlan_" + strconv.Itoa(n) }

// wlanName names an access point after its band, or as the guest network.
func (s *session) wlanName(ap wlanAP) string {
	if ap.guest {
		guests := 0
		for _, o := range s.feat.wlans {
			if o.guest {
				guests++
			}
		}
		if guests > 1 {
			return fmt.Sprintf(text(s.locale, "wlan_guest_n"), ap.n)
		}
		return text(s.locale, "wlan_guest")
	}
	switch ap.band {
	case "2400":
		return text(s.locale, "wlan_24")
	case "5000":
		return text(s.locale, "wlan_5")
	case "6000":
		return text(s.locale, "wlan_6")
	}
	return fmt.Sprintf(text(s.locale, "wlan"), ap.n)
}

// routerDevice is the router device with the capabilities the box offers.
func (s *session) routerDevice() pluginsdk.Device {
	b := capBuilder{dev: routerID, locale: s.locale}
	t := func(k string) string { return text(s.locale, k) }
	d := pluginsdk.Device{ExternalID: routerID, Name: t("router"), Manufacturer: "AVM", Model: s.feat.model}
	if s.feat.serial != "" {
		d.Identifiers = []pluginsdk.Identifier{{Kind: "serial", Value: s.feat.serial}}
	} else {
		d.Identifiers = []pluginsdk.Identifier{{Kind: "name", Value: routerID}}
	}
	add := func(c pluginsdk.Capability, diag bool) {
		c.Diagnostic = diag
		d.Capabilities = append(d.Capabilities, c)
	}
	add(b.cap("connected", t("connected"), pluginsdk.TypeBinarySensor, map[string]any{"device_class": "connectivity"}), false)
	add(b.cap("external_ip", t("external_ip"), pluginsdk.TypeSensor, nil), true)
	if s.feat.ipv6 {
		add(b.cap("external_ipv6", t("external_ipv6"), pluginsdk.TypeSensor, nil), true)
	}
	add(b.cap("rate_down", t("rate_down"), pluginsdk.TypeSensor, measurement("Mbit/s")), false)
	add(b.cap("rate_up", t("rate_up"), pluginsdk.TypeSensor, measurement("Mbit/s")), false)
	add(b.cap("max_down", t("max_down"), pluginsdk.TypeSensor, measurement("Mbit/s")), false)
	add(b.cap("max_up", t("max_up"), pluginsdk.TypeSensor, measurement("Mbit/s")), false)
	add(b.cap("total_received", t("total_received"), pluginsdk.TypeSensor, counter("GB")), false)
	add(b.cap("total_sent", t("total_sent"), pluginsdk.TypeSensor, counter("GB")), false)
	add(b.cap("wan_uptime", t("wan_uptime"), pluginsdk.TypeSensor, measurement("s")), false)
	add(b.cap("uptime", t("uptime"), pluginsdk.TypeSensor, measurement("s")), false)
	add(b.cap("model", t("model"), pluginsdk.TypeSensor, nil), true)
	add(b.cap("firmware", t("firmware"), pluginsdk.TypeSensor, nil), true)
	add(b.cap("update_available", t("update_available"), pluginsdk.TypeBinarySensor, nil), false)
	if s.feat.dsl {
		add(b.cap("dsl_down", t("dsl_down"), pluginsdk.TypeSensor, measurement("Mbit/s")), false)
		add(b.cap("dsl_up", t("dsl_up"), pluginsdk.TypeSensor, measurement("Mbit/s")), false)
		add(b.cap("dsl_margin_down", t("dsl_margin_down"), pluginsdk.TypeSensor, measurement("dB")), false)
		add(b.cap("dsl_margin_up", t("dsl_margin_up"), pluginsdk.TypeSensor, measurement("dB")), false)
	}
	for _, ap := range s.feat.wlans {
		c := b.cap(wlanKey(ap.n), s.wlanName(ap), pluginsdk.TypeSwitch, nil)
		c.ConfirmsState = true
		add(c, false)
	}
	// Reconnect and reboot change the state of the network: diagnostic, so
	// they exist only when an administrator enables them. (The SDK has no
	// "security relevant" flag; an administrator sets it in the core.)
	add(b.cap("reconnect", t("reconnect"), pluginsdk.TypeButton, nil), true)
	add(b.cap("reboot", t("reboot"), pluginsdk.TypeButton, nil), true)
	return d
}

// publishRouter reports the router device if it changed and (re)registers its
// commands.
func (s *session) publishRouter() {
	s.upsert(s.routerDevice())
	s.setRoute(s.routerCap("reconnect"), s.pressRoute(func(ctx context.Context) error {
		s.mu.Lock()
		wan := s.wan
		s.mu.Unlock()
		if wan == "" {
			return errUnsupported
		}
		return s.tr.forceTermination(ctx, wan)
	}))
	s.setRoute(s.routerCap("reboot"), s.pressRoute(s.tr.reboot))
	for _, ap := range s.feat.wlans {
		n := ap.n
		id := s.routerCap(wlanKey(n))
		s.setRoute(id, s.switchRoute(id, func(ctx context.Context, on bool) error { return s.tr.setWLAN(ctx, n, on) }))
	}
}

func (s *session) pressRoute(do func(ctx context.Context) error) routeFn {
	return func(ctx context.Context, name string, _ map[string]any) error {
		if name != "press" {
			return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
		}
		return do(ctx)
	}
}

// discover reads the service list of the box and what depends on it: the WAN
// connection service, the model, the WLAN access points.
func (s *session) discover(ctx context.Context) error {
	if err := s.tr.discover(ctx); err != nil {
		return err
	}
	// Probe with an authenticated call first: a rejected login must not show
	// up as a string of "not supported" answers below.
	if _, err := s.tr.deviceInfo(ctx); errors.Is(err, errAuth) {
		return err
	}
	var wan string
	var candidates []string
	for _, svc := range []string{svcWANIP, svcWANPPP} {
		if s.tr.has(svc) {
			candidates = append(candidates, svc)
		}
	}
	if len(candidates) > 0 {
		wan = candidates[0]
	}
	// With both services listed, the configured one is the one in use.
	for _, svc := range candidates {
		if w, err := s.tr.wanStatus(ctx, svc); err == nil && w.status != "" && w.status != "Unconfigured" {
			wan = svc
			break
		} else if err != nil && connectionLevel(err) {
			return err
		}
	}
	feat := routerFeatures{dsl: s.tr.has(svcWANDSL), ipv6: s.feat.ipv6}
	if di, err := s.tr.deviceInfo(ctx); err == nil {
		feat.model, feat.serial = cleanText(di.model, 64), cleanText(di.serial, 64)
	} else if connectionLevel(err) {
		return err
	}
	for _, n := range s.tr.wlanIndexes() {
		ap := wlanAP{n: n}
		guest, band, err := s.tr.wlanKind(ctx, n)
		switch {
		case err == nil:
			ap.guest, ap.band = guest, band
		case connectionLevel(err):
			return err
		default:
			if st, err := s.tr.wlan(ctx, n); err == nil {
				ap.band = st.band
			} else if connectionLevel(err) {
				return err
			}
		}
		feat.wlans = append(feat.wlans, ap)
	}
	s.mu.Lock()
	s.wan = wan
	s.mu.Unlock()
	s.feat = feat
	s.publishRouter()
	s.discovered, s.discoveredAt = true, s.now()
	return nil
}

// routerRound polls the TR-064 values of the router device.
func (s *session) routerRound(ctx context.Context) {
	s.wanKnown, s.connected = false, false
	if s.discovered && s.now().Sub(s.discoveredAt) > rediscoverEvery {
		s.discovered = false // a firmware update can add or remove services
	}
	if !s.discovered {
		ids := append(s.capIDsOf(routerID), s.capIDsOf(presencePrefix)...)
		if !s.run(ctx, "discovery", ids, func() error { return s.discover(ctx) }) {
			return
		}
	}
	ids := func(keys ...string) []string {
		out := make([]string, len(keys))
		for i, k := range keys {
			out[i] = s.routerCap(k)
		}
		return out
	}
	pub := s.pub
	num := func(key string, v float64) { pub.set(s.routerCap(key), map[string]any{"value": v}) }
	txt := func(key, v string) {
		if v == "" {
			pub.unavailable(s.routerCap(key), "no_value")
			return
		}
		pub.set(s.routerCap(key), map[string]any{"value": v})
	}

	s.run(ctx, "device info", ids("model", "firmware", "uptime"), func() error {
		di, err := s.tr.deviceInfo(ctx)
		if err != nil {
			return err
		}
		txt("model", cleanText(di.model, 64))
		txt("firmware", cleanText(di.firmware, 64))
		if di.hasUptime {
			num("uptime", float64(di.uptime))
		} else {
			pub.unavailable(s.routerCap("uptime"), "no_value")
		}
		return nil
	})
	s.run(ctx, "firmware update", ids("update_available"), func() error {
		up, err := s.tr.upgradeAvailable(ctx)
		if err != nil {
			return err
		}
		pub.set(s.routerCap("update_available"), map[string]any{"on": up})
		return nil
	})
	s.run(ctx, "internet connection", ids("connected", "wan_uptime"), func() error {
		if s.wan == "" {
			return fmt.Errorf("WAN connection: %w", errUnsupported)
		}
		w, err := s.tr.wanStatus(ctx, s.wan)
		if err != nil {
			return err
		}
		s.wanKnown, s.connected = true, w.status == "Connected"
		pub.set(s.routerCap("connected"), map[string]any{"on": s.connected})
		if w.hasUptime {
			num("wan_uptime", float64(w.uptime))
		}
		return nil
	})
	s.run(ctx, "external IP address", ids("external_ip"), func() error {
		if s.wanKnown && !s.connected {
			pub.unavailable(s.routerCap("external_ip"), "disconnected")
			return nil
		}
		ip, err := s.tr.externalIP(ctx, s.wan)
		if err != nil {
			return err
		}
		if ip == "" || ip == "0.0.0.0" {
			pub.unavailable(s.routerCap("external_ip"), "disconnected")
			return nil
		}
		txt("external_ip", cleanText(ip, 64))
		return nil
	})
	s.ipv6Block(ctx, txt)
	s.run(ctx, "link rates", ids("max_down", "max_up"), func() error {
		p, err := s.tr.linkProperties(ctx)
		if err != nil {
			return err
		}
		if !p.hasMax {
			pub.unavailable(s.routerCap("max_down"), "no_value")
			pub.unavailable(s.routerCap("max_up"), "no_value")
			return nil
		}
		num("max_down", round3(float64(p.maxDown)/1e6))
		num("max_up", round3(float64(p.maxUp)/1e6))
		return nil
	})
	s.run(ctx, "traffic", ids("rate_down", "rate_up", "total_received", "total_sent"), func() error {
		a, err := s.tr.addonInfos(ctx)
		if err != nil && !errors.Is(err, errUnsupported) {
			return err
		}
		if err == nil && a.hasRates {
			num("rate_down", round3(float64(a.recvRate)*8/1e6))
			num("rate_up", round3(float64(a.sendRate)*8/1e6))
		} else {
			pub.unavailable(s.routerCap("rate_down"), "not_supported")
			pub.unavailable(s.routerCap("rate_up"), "not_supported")
		}
		sent, recv := a.totalSent, a.totalRecv
		if err != nil || !a.hasTotals {
			var e2 error
			if sent, recv, e2 = s.tr.totalBytes(ctx); e2 != nil {
				return e2
			}
		}
		num("total_received", round3(float64(recv)/1e9))
		num("total_sent", round3(float64(sent)/1e9))
		return nil
	})
	if s.feat.dsl {
		s.run(ctx, "DSL", ids("dsl_down", "dsl_up", "dsl_margin_down", "dsl_margin_up"), func() error {
			d, err := s.tr.dsl(ctx)
			if err != nil {
				return err
			}
			if !strings.EqualFold(d.status, "Up") {
				for _, k := range []string{"dsl_down", "dsl_up", "dsl_margin_down", "dsl_margin_up"} {
					pub.unavailable(s.routerCap(k), "link_down")
				}
				return nil
			}
			num("dsl_down", round3(float64(d.downRate)/1e3))
			num("dsl_up", round3(float64(d.upRate)/1e3))
			num("dsl_margin_down", round3(float64(d.downMargin)/10))
			num("dsl_margin_up", round3(float64(d.upMargin)/10))
			return nil
		})
	}
	for _, ap := range s.feat.wlans {
		n := ap.n
		s.run(ctx, "WLAN "+strconv.Itoa(n), ids(wlanKey(n)), func() error {
			w, err := s.tr.wlan(ctx, n)
			if err != nil {
				return err
			}
			s.setBool(s.routerCap(wlanKey(n)), w.enabled)
			return nil
		})
	}
}

// ipv6Block reports the external IPv6 address. The capability exists only
// once the box has answered: boxes without IPv6 do not get an empty sensor.
func (s *session) ipv6Block(ctx context.Context, txt func(key, v string)) {
	id := s.routerCap("external_ipv6")
	if !s.feat.ipv6 {
		if s.wan == "" || (s.wanKnown && !s.connected) || s.abort != nil {
			return
		}
		ip, err := s.tr.externalIPv6(ctx, s.wan)
		if err != nil || ip == "" {
			return
		}
		s.feat.ipv6 = true
		s.publishRouter()
		txt("external_ipv6", cleanText(ip, 64))
		return
	}
	s.run(ctx, "external IPv6 address", []string{id}, func() error {
		if s.wanKnown && !s.connected {
			s.pub.unavailable(id, "disconnected")
			return nil
		}
		ip, err := s.tr.externalIPv6(ctx, s.wan)
		if err != nil {
			return err
		}
		if ip == "" {
			s.pub.unavailable(id, "no_value")
			return nil
		}
		txt("external_ipv6", cleanText(ip, 64))
		return nil
	})
}
