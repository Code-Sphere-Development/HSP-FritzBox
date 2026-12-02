package main

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// ---------------------------------------------------------------- whole plugin

// testBox bundles the fakes and a handler wired to them.
type testBox struct {
	t   *testing.T
	tr  *fakeTR
	aha *fakeAHA
	out *recSink
	h   *handler
	now time.Time
	mu  sync.Mutex
}

func (b *testBox) clock() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.now }
func (b *testBox) advance(d time.Duration) {
	b.mu.Lock()
	b.now = b.now.Add(d)
	b.mu.Unlock()
}

// newTestBox starts the plugin against fakes; polling is manual (round).
func newTestBox(t *testing.T, tr *fakeTR, aha *fakeAHA, cfgJSON string) *testBox {
	t.Helper()
	return newTestBoxLocale(t, tr, aha, cfgJSON, "de")
}

func newTestBoxLocale(t *testing.T, tr *fakeTR, aha *fakeAHA, cfgJSON, locale string) *testBox {
	t.Helper()
	b := &testBox{t: t, tr: tr, aha: aha, out: newRecSink(), now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
	zero := time.Duration(0)
	b.h = &handler{manual: true, now: b.clock, settle: &zero}
	if tr != nil {
		b.h.urlTR = tr.URL
	}
	if aha != nil {
		b.h.urlAHA = aha.URL
	}
	b.h.locale = locale
	raw := json.RawMessage(cfgJSON)
	if err := b.h.start(context.Background(), b.out, raw); err != nil {
		t.Fatal(err)
	}
	if b.h.sess == nil {
		t.Fatalf("not configured: %s", b.out.logText())
	}
	return b
}

// round polls once through the handler (status included).
func (b *testBox) round() {
	b.t.Helper()
	b.h.poll(context.Background(), b.h.sess)
}

func (b *testBox) val(id string) map[string]any { return b.out.state(id).value }

func (b *testBox) assertAvail(id string, want pluginsdk.Availability) {
	b.t.Helper()
	if got := b.out.state(id).avail; got != want {
		b.t.Fatalf("%s: availability %q, want %q (reason %q)", id, got, want, b.out.state(id).reason)
	}
}

func approx(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-9
}

// hostTable is the host list of the fake box.
type hostTable struct {
	mu    sync.Mutex
	hosts []hostEntry
}

func (h *hostTable) set(mac string, active bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.hosts {
		if h.hosts[i].mac == mac {
			h.hosts[i].active = active
		}
	}
}

func (h *hostTable) add(e hostEntry) { h.mu.Lock(); h.hosts = append(h.hosts, e); h.mu.Unlock() }

func (h *hostTable) byMAC(mac string) (hostEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range h.hosts {
		if e.mac == mac {
			return e, true
		}
	}
	return hostEntry{}, false
}

func yn(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// routerFake is a complete fake router: every service answers, the WLAN
// switches and the host list can be changed.
type routerFake struct {
	*fakeTR
	hosts *hostTable
	wlan  [4]bool // index 1..3
	mu    sync.Mutex
}

func (r *routerFake) wlanOn(n int) bool { r.mu.Lock(); defer r.mu.Unlock(); return r.wlan[n] }

func newRouterFake(t *testing.T, extra ...string) *routerFake {
	t.Helper()
	services := append([]string{svcDeviceInfo, svcDeviceConfig, svcUserInterface, svcWANCommon, svcWANIP, svcHosts,
		svcWLANPrefix + "1", svcWLANPrefix + "2", svcWLANPrefix + "3"}, extra...)
	f := newFakeTR(t, "smart", "1example!", services...)
	r := &routerFake{fakeTR: f, hosts: &hostTable{}}
	r.wlan = [4]bool{false, true, true, false}
	f.ok("WANCommonInterfaceConfig:1#GetCommonLinkProperties", "WANAccessType", "DSL", "Layer1UpstreamMaxBitRate", "46999000",
		"Layer1DownstreamMaxBitRate", "109999000", "PhysicalLinkStatus", "Up")
	f.ok("WANCommonInterfaceConfig:1#GetAddonInfos", "ByteSendRate", "1250", "ByteReceiveRate", "125000",
		"X_AVM_DE_TotalBytesSent64", "5000000000", "X_AVM_DE_TotalBytesReceived64", "90000000000")
	f.ok("WANIPConnection:1#GetStatusInfo", "ConnectionStatus", "Connected", "LastConnectionError", "ERROR_NONE", "Uptime", "86400")
	f.ok("WANIPConnection:1#GetExternalIPAddress", "ExternalIPAddress", "84.150.1.2")
	f.ok("WANIPConnection:1#X_AVM-DE_GetExternalIPv6Address", "ExternalIPv6Address", "2003:de:1::1", "PrefixLength", "64")
	f.ok("WANIPConnection:1#ForceTermination")
	f.ok("DeviceInfo:1#GetInfo", "ModelName", "FRITZ!Box 7590", "SoftwareVersion", "154.07.57", "SerialNumber", "3CA62F000001", "UpTime", "7200")
	f.ok("UserInterface:1#GetInfo", "UpgradeAvailable", "1")
	f.ok("DeviceConfig:1#Reboot")
	bands := map[int]struct{ band, typ string }{1: {"2400", "normal"}, 2: {"5000", "normal"}, 3: {"5000", "guest"}}
	for n := 1; n <= 3; n++ {
		n := n
		svc := "WLANConfiguration:" + string(rune('0'+n))
		f.on(svc+"#GetInfo", func(map[string]string) (map[string]string, *fault) {
			return map[string]string{"Enable": yn(r.wlanOn(n)), "Status": "Up", "X_AVM-DE_FrequencyBand": bands[n].band}, nil
		})
		f.ok(svc+"#X_AVM-DE_GetWLANExtInfo", "X_AVM-DE_APType", bands[n].typ, "X_AVM-DE_FrequencyBand", bands[n].band)
		f.on(svc+"#SetEnable", func(a map[string]string) (map[string]string, *fault) {
			r.mu.Lock()
			r.wlan[n] = a["Enable"] == "1"
			r.mu.Unlock()
			return map[string]string{}, nil
		})
	}
	f.on("Hosts:1#GetSpecificHostEntry", func(a map[string]string) (map[string]string, *fault) {
		h, ok := r.hosts.byMAC(a["MACAddress"])
		if !ok {
			return nil, &fault{714, "NoSuchEntryInArray"}
		}
		return map[string]string{"IPAddress": h.ip, "InterfaceType": h.iface, "Active": yn(h.active), "HostName": h.name, "MACAddress": h.mac}, nil
	})
	f.on("Hosts:1#GetHostNumberOfEntries", func(map[string]string) (map[string]string, *fault) {
		r.hosts.mu.Lock()
		defer r.hosts.mu.Unlock()
		return map[string]string{"HostNumberOfEntries": string(rune('0' + len(r.hosts.hosts)))}, nil
	})
	f.on("Hosts:1#GetGenericHostEntry", func(a map[string]string) (map[string]string, *fault) {
		r.hosts.mu.Lock()
		defer r.hosts.mu.Unlock()
		i := int(a["Index"][0] - '0')
		if i >= len(r.hosts.hosts) {
			return nil, &fault{713, "SpecifiedArrayIndexInvalid"}
		}
		h := r.hosts.hosts[i]
		return map[string]string{"IPAddress": h.ip, "InterfaceType": h.iface, "Active": yn(h.active), "HostName": h.name, "MACAddress": h.mac}, nil
	})
	r.hosts.add(hostEntry{mac: "AA:BB:CC:DD:EE:01", ip: "192.168.178.24", name: "Laptop-Anna", iface: "Ethernet", active: true})
	r.hosts.add(hostEntry{mac: "AA:BB:CC:DD:EE:02", ip: "192.168.178.25", name: "phone-anna", iface: "802.11", active: true})
	r.hosts.add(hostEntry{mac: "AA:BB:CC:DD:EE:03", ip: "192.168.178.26", name: "Gast-Tablet", iface: "802.11", active: true})
	return r
}

const testCfg = `"host":"fritz.box","username":"smart","password":"1example!"`

func cfgWith(extra string) string {
	if extra == "" {
		return "{" + testCfg + "}"
	}
	return "{" + testCfg + "," + extra + "}"
}

func newTestAHA(t *testing.T) *fakeAHA {
	f := newFakeAHA(t, ahaPBKDF2Challenge, ahaPBKDF2Response)
	f.setList(deviceListXML)
	return f
}
