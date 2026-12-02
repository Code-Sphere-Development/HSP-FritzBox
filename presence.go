package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	presencePrefix = "presence-"
	// scanEvery is how often unresolved host names are looked up in the
	// box's host list again.
	scanEvery = 5 * time.Minute
	// maxHostScan bounds the requests of one lookup.
	maxHostScan = 1000
)

// debounce implements consider_home: a device that stops being active still
// counts as home for a while.
type debounce struct {
	lastSeen time.Time
	seen     bool
}

func (d *debounce) home(now time.Time, active bool, consider time.Duration) bool {
	if active {
		d.lastSeen, d.seen = now, true
		return true
	}
	return d.seen && now.Sub(d.lastSeen) < consider
}

// presenceState is a tracked entry with what the box told about it.
type presenceState struct {
	entry trackEntry
	deb   debounce
	name  string // host name as the box knows it
}

func presenceID(e trackEntry) string { return presencePrefix + e.key() }

// interfaceName turns the interface type of the box into a short text.
func interfaceName(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "ethernet":
		return "LAN"
	case "802.11":
		return "WLAN"
	case "homeplug":
		return "Powerline"
	}
	return ""
}

func (s *session) presenceDevice(e trackEntry, name string) pluginsdk.Device {
	b := capBuilder{dev: presenceID(e), locale: s.locale}
	label := name
	if label == "" {
		label = e.Name
	}
	if label == "" {
		label = e.MAC
	}
	d := pluginsdk.Device{ExternalID: presenceID(e), Name: label, Manufacturer: "AVM FRITZ!Box"}
	if e.MAC != "" {
		d.Identifiers = []pluginsdk.Identifier{{Kind: "mac", Value: e.MAC}}
	} else if mac := s.names[strings.ToLower(e.Name)]; mac != "" {
		d.Identifiers = []pluginsdk.Identifier{{Kind: "mac", Value: mac}}
	}
	home := b.cap("presence", text(s.locale, "home"), pluginsdk.TypeBinarySensor, map[string]any{"device_class": "presence"})
	ip := b.cap("ip", text(s.locale, "ip"), pluginsdk.TypeSensor, nil)
	ip.Diagnostic = true
	iface := b.cap("interface", text(s.locale, "interface"), pluginsdk.TypeSensor, nil)
	iface.Diagnostic = true
	d.Capabilities = []pluginsdk.Capability{home, ip, iface}
	return d
}

func presenceCaps(e trackEntry) []string {
	id := presenceID(e)
	return []string{capID(id, "presence"), capID(id, "ip"), capID(id, "interface")}
}

// publishPresence reports a device for every tracked entry (and removes the
// ones that are no longer tracked).
func (s *session) publishPresence() {
	desired := map[string]bool{}
	if s.cfg.Presence {
		for _, e := range s.cfg.Tracked {
			st := s.presence[e.key()]
			if st == nil {
				st = &presenceState{entry: e}
				s.presence[e.key()] = st
			}
			desired[presenceID(e)] = true
			s.upsert(s.presenceDevice(e, st.name))
		}
	}
	s.retire(presencePrefix, desired, 0)
}

// resolveNames looks up the MAC addresses of entries given by host name. It
// reads the box's host list entry by entry and keeps only the hosts that are
// tracked: nothing of the other devices is stored.
func (s *session) resolveNames(ctx context.Context) error {
	want := map[string]bool{}
	for _, e := range s.cfg.Tracked {
		if e.Name != "" && s.names[strings.ToLower(e.Name)] == "" {
			want[strings.ToLower(e.Name)] = true
		}
	}
	if len(want) == 0 || (!s.lastScan.IsZero() && s.now().Sub(s.lastScan) < scanEvery) {
		return nil
	}
	n, err := s.tr.hostCount(ctx)
	if err != nil {
		return err
	}
	if n > maxHostScan {
		n = maxHostScan
	}
	for i := 0; i < n && len(want) > 0; i++ {
		h, err := s.tr.hostByIndex(ctx, i)
		if errors.Is(err, errNoSuchHost) {
			continue
		}
		if err != nil {
			return err
		}
		lower := strings.ToLower(strings.TrimSpace(h.name))
		if want[lower] {
			if mac, ok := normalizeMAC(h.mac); ok {
				s.names[lower] = mac
				delete(want, lower)
			}
		}
	}
	s.lastScan = s.now()
	return nil
}

// presenceRound asks the box about the tracked entries, and only about them.
func (s *session) presenceRound(ctx context.Context) {
	s.publishPresence()
	if !s.cfg.Presence || len(s.cfg.Tracked) == 0 || !s.discovered {
		return
	}
	var all []string
	for _, e := range s.cfg.Tracked {
		all = append(all, presenceCaps(e)...)
	}
	if !s.tr.has(svcHosts) {
		s.run(ctx, "presence", all, func() error { return errUnsupported })
		return
	}
	s.run(ctx, "host lookup", nil, func() error { return s.resolveNames(ctx) })
	for _, e := range s.cfg.Tracked {
		e := e
		st := s.presence[e.key()]
		mac := e.MAC
		if mac == "" {
			mac = s.names[strings.ToLower(e.Name)]
		}
		ids := presenceCaps(e)
		if mac == "" {
			// The box does not know a host with this name (yet).
			for _, id := range ids {
				s.pub.unavailable(id, "unknown_host")
			}
			continue
		}
		s.run(ctx, "presence "+e.key(), ids, func() error {
			h, err := s.tr.hostByMAC(ctx, mac)
			if err != nil && !errors.Is(err, errNoSuchHost) {
				return err
			}
			active := err == nil && h.active
			home := st.deb.home(s.now(), active, s.cfg.considerHome())
			if err == nil && strings.TrimSpace(h.name) != "" && cleanText(h.name, 63) != st.name {
				st.name = cleanText(h.name, 63)
				s.upsert(s.presenceDevice(e, st.name))
			}
			id := presenceID(e)
			state := map[string]any{"on": home}
			if active {
				state["ip"], state["interface"] = cleanText(h.ip, 64), interfaceName(h.iface)
			}
			s.pub.set(capID(id, "presence"), state)
			if active && h.ip != "" {
				s.pub.set(capID(id, "ip"), map[string]any{"value": cleanText(h.ip, 64)})
			} else {
				s.pub.unavailable(capID(id, "ip"), "not_home")
			}
			if iface := interfaceName(h.iface); active && iface != "" {
				s.pub.set(capID(id, "interface"), map[string]any{"value": iface})
			} else {
				s.pub.unavailable(capID(id, "interface"), "not_home")
			}
			return nil
		})
	}
}
