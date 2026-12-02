package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	laptopID = "presence-aabbccddee01"
	phoneID  = "presence-name-phone-anna"
)

func presenceCfg(extra string) string {
	cfg := `"smarthome":false,"presence_devices":["AA:BB:CC:DD:EE:01","phone-anna"]`
	if extra != "" {
		cfg += "," + extra
	}
	return cfgWith(cfg)
}

func TestDebounceWithInjectedClock(t *testing.T) {
	var d debounce
	t0 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	consider := 180 * time.Second
	if d.home(t0, false, consider) {
		t.Error("a device never seen is not home")
	}
	if !d.home(t0.Add(time.Second), true, consider) {
		t.Error("active is home")
	}
	if !d.home(t0.Add(100*time.Second), false, consider) {
		t.Error("100 s after the last sighting still home")
	}
	if !d.home(t0.Add(180*time.Second), false, consider) {
		t.Error("179 s after the last sighting still home")
	}
	if d.home(t0.Add(182*time.Second), false, consider) {
		t.Error("182 s after the last sighting: away")
	}
	if !d.home(t0.Add(300*time.Second), true, consider) {
		t.Error("back again")
	}
	if d.home(t0.Add(301*time.Second), false, 0) {
		t.Error("with 0 the device is away at once")
	}
}

func TestPresenceTracksOnlyTheListedDevices(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, presenceCfg(`"presence":true`))
	b.round()
	ids := b.out.deviceIDs()
	want := []string{"fritzbox", laptopID, phoneID}
	if !slices.Equal(ids, want) {
		t.Fatalf("devices %v, want %v: nothing is created for the other hosts", ids, want)
	}
	// Only the tracked MACs are asked for; the third host is never queried.
	for _, c := range r.callLog() {
		if strings.HasPrefix(c, "GetSpecificHostEntry") && !strings.Contains(c, "AA:BB:CC:DD:EE:01") && !strings.Contains(c, "AA:BB:CC:DD:EE:02") {
			t.Errorf("unexpected query %s", c)
		}
	}
	if strings.Contains(b.out.dump(), "Gast-Tablet") || strings.Contains(b.out.dump(), "AA:BB:CC:DD:EE:03") || strings.Contains(b.out.dump(), "192.168.178.26") {
		t.Error("data of an untracked device was published")
	}
	if got := b.val(laptopID + "-presence"); got["on"] != true || got["ip"] != "192.168.178.24" || got["interface"] != "LAN" {
		t.Errorf("laptop: %v", got)
	}
	if got := b.val(phoneID + "-presence"); got["on"] != true || got["interface"] != "WLAN" {
		t.Errorf("phone (given by name): %v", got)
	}
	if got := b.val(laptopID + "-ip")["value"]; got != "192.168.178.24" {
		t.Errorf("ip sensor %v", got)
	}
	dev, _ := b.out.device(laptopID)
	if dev.Name != "Laptop-Anna" || len(dev.Identifiers) != 1 || dev.Identifiers[0].Value != "AA:BB:CC:DD:EE:01" {
		t.Errorf("device %+v", dev)
	}
	if c := capByKey(t, dev, "presence"); c.Type != pluginsdk.TypeBinarySensor || c.Name != "Zuhause" {
		t.Errorf("presence %+v", c)
	}
	if !capByKey(t, dev, "ip").Diagnostic || !capByKey(t, dev, "interface").Diagnostic {
		t.Error("ip and interface are diagnostics")
	}
	phone, _ := b.out.device(phoneID)
	if len(phone.Identifiers) != 1 || phone.Identifiers[0].Value != "AA:BB:CC:DD:EE:02" || phone.Name != "phone-anna" {
		t.Errorf("phone device %+v", phone)
	}
}

func TestPresenceConsiderHome(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, presenceCfg(`"consider_home_seconds":180`))
	b.round()
	if b.val(laptopID + "-presence")["on"] != true {
		t.Fatal("home")
	}
	r.hosts.set("AA:BB:CC:DD:EE:01", false)
	b.advance(30 * time.Second)
	b.round()
	if got := b.val(laptopID + "-presence"); got["on"] != true {
		t.Fatalf("30 s after it disappeared: %v", got)
	}
	b.advance(100 * time.Second)
	b.round()
	if b.val(laptopID + "-presence")["on"] != true {
		t.Fatal("130 s: still home")
	}
	b.advance(60 * time.Second)
	b.round()
	got := b.val(laptopID + "-presence")
	if got["on"] != false {
		t.Fatalf("190 s: away, got %v", got)
	}
	if _, has := got["ip"]; has {
		t.Error("an absent device must not report an address")
	}
	if st := b.out.state(laptopID + "-ip"); st.avail != pluginsdk.Unavailable {
		t.Errorf("ip while away: %+v", st)
	}
	r.hosts.set("AA:BB:CC:DD:EE:01", true)
	b.round()
	if b.val(laptopID + "-presence")["on"] != true {
		t.Fatal("back home")
	}
}

func TestPresenceWithoutConsiderHome(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, presenceCfg(`"consider_home_seconds":0`))
	b.round()
	r.hosts.set("AA:BB:CC:DD:EE:01", false)
	b.round()
	if b.val(laptopID + "-presence")["on"] != false {
		t.Fatal("must be away at once")
	}
}

func TestPresenceUnknownMACIsAway(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence_devices":["11:22:33:44:55:66"]`))
	b.round()
	st := b.out.state("presence-112233445566-presence")
	if st.avail != pluginsdk.Available || st.value["on"] != false {
		t.Fatalf("a host the box never saw is away: %+v", st)
	}
}

func TestPresenceNameResolvesLater(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence_devices":["new-watch"]`))
	b.round()
	id := "presence-name-new-watch"
	if st := b.out.state(id + "-presence"); st.avail != pluginsdk.Unavailable || st.reason != "unknown_host" {
		t.Fatalf("unknown name: %+v", st)
	}
	scans := r.called("GetHostNumberOfEntries")
	b.round() // within the scan interval: no new scan
	if r.called("GetHostNumberOfEntries") != scans {
		t.Error("the host list must not be scanned every poll")
	}
	r.hosts.add(hostEntry{mac: "AA:BB:CC:DD:EE:09", ip: "192.168.178.40", name: "New-Watch", iface: "802.11", active: true})
	b.advance(6 * time.Minute)
	b.round()
	if st := b.out.state(id + "-presence"); st.avail != pluginsdk.Available || st.value["on"] != true {
		t.Fatalf("after the box learned the host: %+v", st)
	}
	dev, _ := b.out.device(id)
	if len(dev.Identifiers) != 1 || dev.Identifiers[0].Value != "AA:BB:CC:DD:EE:09" {
		t.Errorf("the device must carry the MAC once known: %+v", dev.Identifiers)
	}
}

func TestPresenceOffOrEmptyDoesNotTouchHosts(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false`))
	b.round()
	if r.called("GetSpecificHostEntry")+r.called("GetGenericHostEntry")+r.called("GetHostNumberOfEntries") != 0 {
		t.Errorf("an empty list must not read hosts: %v", r.callLog())
	}
	r2 := newRouterFake(t)
	b2 := newTestBox(t, r2.fakeTR, nil, presenceCfg(`"presence":false`))
	b2.round()
	if r2.called("GetSpecificHostEntry")+r2.called("GetGenericHostEntry") != 0 || len(b2.out.deviceIDs()) != 1 {
		t.Errorf("presence off: %v %v", r2.callLog(), b2.out.deviceIDs())
	}
}

func TestPresenceDevicesFollowTheConfiguration(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, presenceCfg(""))
	b.round()
	if !slices.Contains(b.out.deviceIDs(), phoneID) {
		t.Fatal("phone missing")
	}
	if err := b.h.ConfigChanged(context.Background(), []byte(cfgWith(`"smarthome":false,"presence_devices":["AA:BB:CC:DD:EE:01"]`))); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(b.out.removed, phoneID) {
		t.Fatalf("the dropped entry must be removed: %v", b.out.removed)
	}
	b.round()
	if !slices.Equal(b.out.deviceIDs(), []string{"fritzbox", laptopID}) {
		t.Fatalf("devices %v", b.out.deviceIDs())
	}
	if err := b.h.ConfigChanged(context.Background(), []byte(cfgWith(`"smarthome":false,"presence":false`))); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(b.out.removed, laptopID) {
		t.Fatalf("presence off removes the devices: %v", b.out.removed)
	}
}

func TestPresenceBoxUnreachableIsNotAway(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, presenceCfg(""))
	b.round()
	r.setDown(true)
	for i := 0; i < 2; i++ {
		b.round()
	}
	if got := b.val(laptopID + "-presence"); got["on"] != true {
		t.Fatalf("a failed poll keeps the last value: %v", got)
	}
	b.round()
	st := b.out.state(laptopID + "-presence")
	if st.avail != pluginsdk.Unavailable || st.reason != pluginsdk.ReasonNoResponse {
		t.Fatalf("unreachable box: %+v (never 'away')", st)
	}
}
