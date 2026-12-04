package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func TestNotConfiguredDoesNothing(t *testing.T) {
	out := newRecSink()
	h := &handler{manual: true}
	if err := h.start(context.Background(), out, json.RawMessage(`{"host":"fritz.box"}`)); err != nil {
		t.Fatal(err)
	}
	if h.sess != nil || !strings.Contains(out.logText(), "not configured") {
		t.Fatalf("session %v, log %q", h.sess, out.logText())
	}
	if strings.Contains(out.logText(), "password") && strings.Contains(out.logText(), "=") {
		t.Errorf("log %q", out.logText())
	}
	if len(out.deviceIDs()) != 0 {
		t.Error("no device without a configuration")
	}
	var st map[string]any
	raw, err := h.Action(context.Background(), "status", nil)
	if err != nil || json.Unmarshal(raw, &st) != nil || st["configured"] != false || st["connected"] != false {
		t.Fatalf("status %s %v", raw, err)
	}
	if err := h.Command(context.Background(), "x", "turn_on", nil); err == nil {
		t.Error("command without a session")
	}
}

func TestStatusAndRefreshActions(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	var st map[string]any
	raw, _ := b.h.Action(context.Background(), "status", nil)
	_ = json.Unmarshal(raw, &st)
	if st["configured"] != true || st["connected"] != false || st["last_success"] != "" {
		t.Fatalf("before the first poll: %v", st)
	}
	b.round()
	raw, _ = b.h.Action(context.Background(), "status", nil)
	_ = json.Unmarshal(raw, &st)
	if st["connected"] != true || st["last_error"] != "" || st["last_success"] != "2026-12-02T12:00:00Z" {
		t.Fatalf("after a poll: %v", st)
	}
	raw, err := b.h.Action(context.Background(), "refresh", nil)
	if err != nil || string(raw) != `{"requested":true}` || len(b.h.refresh) != 1 {
		t.Fatalf("refresh %s %v", raw, err)
	}
	if _, err := b.h.Action(context.Background(), "format", nil); err == nil {
		t.Error("unknown action")
	}
	if _, _, err := b.h.Snapshot(context.Background(), "x"); err == nil {
		t.Error("snapshot")
	}
}

func TestConfigChange(t *testing.T) {
	r := newRouterFake(t)
	b := newTestBox(t, r.fakeTR, nil, cfgWith(`"smarthome":false,"presence":false`))
	b.round()
	first := b.h.sess
	ctx := context.Background()
	if err := b.h.ConfigChanged(ctx, []byte(cfgWith(`"smarthome":false,"presence":false`))); err != nil || b.h.sess != first {
		t.Fatal("the same configuration must not restart anything")
	}
	if err := b.h.ConfigChanged(ctx, []byte(cfgWith(`"smarthome":false,"presence":false,"poll_seconds":60`))); err != nil || b.h.sess == first {
		t.Fatalf("a changed configuration restarts: %v", err)
	}
	// An invalid configuration: error, everything unavailable, not configured.
	if err := b.h.ConfigChanged(ctx, []byte(`{"host":"fritz.box","password":"1example!","poll_seconds":1}`)); err == nil {
		t.Fatal("want an error")
	} else if strings.Contains(err.Error(), "1example!") {
		t.Fatalf("error leaks the password: %v", err)
	}
	if st := b.out.state(rid + "connected"); st.avail != pluginsdk.Unavailable || st.reason != "not_configured" {
		t.Errorf("after an invalid configuration: %+v", st)
	}
	var st map[string]any
	raw, _ := b.h.Action(ctx, "status", nil)
	_ = json.Unmarshal(raw, &st)
	if st["configured"] != false {
		t.Errorf("status %v", st)
	}
}

func TestLoopPollsRefreshesAndLogsOutOnShutdown(t *testing.T) {
	r := newRouterFake(t)
	a := newTestAHA(t)
	out := newRecSink()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &handler{urlTR: r.URL, urlAHA: a.URL, pollEvery: 20 * time.Millisecond, locale: "de"}
	if err := h.start(ctx, out, json.RawMessage(cfgWith(`"presence":false`))); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return out.state("aha-08761_0000434-switch").value["on"] == true })
	waitFor(t, func() bool { _, _, ok := h.health.get(); return ok })
	// A refresh request polls at once.
	n := r.called("GetStatusInfo")
	h.requestRefresh()
	waitFor(t, func() bool { return r.called("GetStatusInfo") > n })
	if logins, logouts := a.counts(); logins != 1 || logouts != 0 {
		t.Fatalf("logins %d logouts %d: one session for all polls", logins, logouts)
	}
	cancel()
	h.waitStopped(5 * time.Second)
	if _, logouts := a.counts(); logouts != 1 {
		t.Fatalf("the Smart Home session must be ended at shutdown, logouts %d", logouts)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached in time")
}

func TestBaseURLs(t *testing.T) {
	h := &handler{}
	for _, tc := range []struct {
		cfg    string
		tr, ah string
	}{
		{`"host":"fritz.box"`, "http://fritz.box:49000", "http://fritz.box"},
		{`"host":"192.168.178.1","use_tls":true`, "https://192.168.178.1:49443", "https://192.168.178.1"},
		{`"host":"fd00::1"`, "http://[fd00::1]:49000", "http://[fd00::1]"},
	} {
		c, err := parseConfig(json.RawMessage(`{"password":"p",` + tc.cfg + `}`))
		if err != nil {
			t.Fatal(err)
		}
		tr, ah := h.bases(c)
		if tr != tc.tr || ah != tc.ah {
			t.Errorf("%s: %s %s", tc.cfg, tr, ah)
		}
	}
}

func TestTLSVerificationIsOptIn(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<root><service><serviceType>` + svcDeviceInfo + `</serviceType><controlURL>/c</controlURL></service></root>`))
	}))
	defer srv.Close()
	lax := newTR64(srv.URL, &httpClient{c: newHTTPClient(false)}, "u", "p")
	if err := lax.discover(context.Background()); err != nil {
		t.Fatalf("self-signed certificate without verification: %v", err)
	}
	strict := newTR64(srv.URL, &httpClient{c: newHTTPClient(true)}, "u", "p")
	err := strict.discover(context.Background())
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("self-signed certificate with verification: %v", err)
	}
}

func TestClientIgnoresProxyEnvironment(t *testing.T) {
	var hits int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	f := newFakeTR(t, "u", "p", svcDeviceInfo)
	if err := newTR64(f.URL, newTestClient(), "u", "p").discover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hits != 0 {
		t.Fatal("credentials must not detour through a proxy from the environment")
	}
}

// ---- manifest, schema and translations belong together

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestManifest(t *testing.T) {
	m := readFile(t, "plugin/plugin.yaml")
	for _, want := range []string{"id: fritzbox\n", "name: {de: FRITZ!Box, en: FRITZ!Box}", "version: 0.1.1\n", "protocol: 1\n",
		"executable: plugin-fritzbox", "config_schema: schema.json", "translations: i18n", "{id: status, min: admin}", "{id: refresh, min: admin}"} {
		if !strings.Contains(m, want) {
			t.Errorf("plugin.yaml lacks %q", want)
		}
	}
}

func TestSchemaMatchesConfigAndTranslations(t *testing.T) {
	var schema struct {
		Required   []string                  `json:"required"`
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal([]byte(readFile(t, "plugin/schema.json")), &schema); err != nil {
		t.Fatal(err)
	}
	var de, en map[string]string
	if err := json.Unmarshal([]byte(readFile(t, "plugin/i18n/de.json")), &de); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(readFile(t, "plugin/i18n/en.json")), &en); err != nil {
		t.Fatal(err)
	}
	if len(de) != len(en) {
		t.Errorf("de has %d keys, en %d", len(de), len(en))
	}
	for name, p := range schema.Properties {
		key, _ := p["title"].(string)
		if key != "fritzbox.config."+name || de[key] == "" || en[key] == "" {
			t.Errorf("property %s: title %q not translated in both languages", name, key)
		}
	}
	if len(schema.Required) != 2 || !(schema.Required[0] == "host" && schema.Required[1] == "password") {
		t.Errorf("required %v", schema.Required)
	}
	if schema.Properties["password"]["format"] != "password" {
		t.Error("the password needs format password (the core seals it)")
	}
	// Defaults and bounds of the schema are the ones parseConfig applies.
	c, err := parseConfig(json.RawMessage(`{"password":"p"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"host": c.Host, "use_tls": c.UseTLS, "verify_tls": c.VerifyTLS, "poll_seconds": float64(c.Poll),
		"presence": c.Presence, "consider_home_seconds": float64(c.ConsiderHome), "smarthome": c.Smarthome}
	for k, v := range want {
		if schema.Properties[k]["default"] != v {
			t.Errorf("default of %s: schema %v, code %v", k, schema.Properties[k]["default"], v)
		}
	}
	if schema.Properties["poll_seconds"]["minimum"] != float64(minPollSeconds) || schema.Properties["poll_seconds"]["maximum"] != float64(maxPollSeconds) ||
		schema.Properties["consider_home_seconds"]["maximum"] != float64(maxConsiderHome) || schema.Properties["presence_devices"]["maxItems"] != float64(maxTracked) {
		t.Error("bounds differ from the code")
	}
	if schema.Properties["presence_devices"]["type"] != "array" {
		t.Error("presence_devices is a list")
	}
}

func TestEveryCapabilityKeyHasNoSecretLookingName(t *testing.T) {
	// The mapping only produces fixed keys: nothing is derived from field
	// names of the box, so nothing like "token" or "sid" can become a capability.
	r := newRouterFake(t)
	a := newTestAHA(t)
	b := newTestBox(t, r.fakeTR, a, cfgWith(`"presence_devices":["AA:BB:CC:DD:EE:01"]`))
	b.round()
	re := regexp.MustCompile(`(?i)token|secret|password|sid$|nonce|response`)
	for _, id := range b.out.deviceIDs() {
		d, _ := b.out.device(id)
		for _, c := range d.Capabilities {
			if re.MatchString(c.Key) || re.MatchString(c.Name) {
				t.Errorf("capability %s/%s looks like a credential", id, c.Key)
			}
		}
	}
}

func TestCommandsWhilePollingRaceFree(t *testing.T) {
	r := newRouterFake(t)
	a := newTestAHA(t)
	out := newRecSink()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	zero := time.Duration(0)
	h := &handler{urlTR: r.URL, urlAHA: a.URL, pollEvery: 5 * time.Millisecond, locale: "de", settle: &zero}
	if err := h.start(ctx, out, json.RawMessage(cfgWith(`"presence_devices":["AA:BB:CC:DD:EE:01"]`))); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return out.state("aha-08761_0000434-switch").value["on"] == true && out.state(rid + "wlan_1").value["on"] != nil
	})
	done := make(chan error, 3)
	for _, c := range []struct{ id, name string }{{"aha-08761_0000434-switch", "toggle"}, {rid + "wlan_3", "toggle"}, {rid + "reconnect", "press"}} {
		c := c
		go func() {
			for i := 0; i < 15; i++ {
				if err := h.Command(ctx, c.id, c.name, nil); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}
	for i := 0; i < 3; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	h.waitStopped(5 * time.Second)
}
