package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func cfgJSON(t *testing.T, s string) (config, error) {
	t.Helper()
	return parseConfig(json.RawMessage(s))
}

func TestParseConfigDefaults(t *testing.T) {
	c, err := cfgJSON(t, `{"password":"pw"}`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "fritz.box" || c.Poll != 30 || !c.Presence || !c.Smarthome || c.ConsiderHome != 180 ||
		c.UseTLS || c.VerifyTLS || c.Username != "" || len(c.Tracked) != 0 {
		t.Fatalf("defaults wrong: %+v", c)
	}
}

func TestParseConfigRequiresPassword(t *testing.T) {
	for _, in := range []string{``, `{}`, `{"host":"fritz.box"}`, `{"password":""}`} {
		if _, err := cfgJSON(t, in); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
}

func TestParseConfigHost(t *testing.T) {
	good := map[string]string{"fritz.box": "fritz.box", " 192.168.178.1 ": "192.168.178.1", "FritzBox-7590": "FritzBox-7590",
		"fd00::1": "fd00::1", "myfritz.example.net": "myfritz.example.net"}
	for in, want := range good {
		c, err := cfgJSON(t, `{"password":"pw","host":"`+in+`"}`)
		if err != nil || c.Host != want {
			t.Errorf("host %q: got %q, %v", in, c.Host, err)
		}
	}
	for _, in := range []string{"http://fritz.box", "fritz.box:49000", "fritz.box/x", "user@fritz.box", "fritz box", "fritz.box?x=1",
		"fe80::1%en0", "-bad.example", strings.Repeat("a", 300)} {
		if _, err := cfgJSON(t, `{"password":"pw","host":"`+in+`"}`); err == nil {
			t.Errorf("host %q: want an error", in)
		}
	}
}

func TestParseConfigRanges(t *testing.T) {
	for _, in := range []string{`{"password":"pw","poll_seconds":9}`, `{"password":"pw","poll_seconds":3601}`,
		`{"password":"pw","consider_home_seconds":-1}`, `{"password":"pw","consider_home_seconds":3601}`, `[1]`, `{"password":5}`} {
		if _, err := cfgJSON(t, in); err == nil {
			t.Errorf("%s: want an error", in)
		}
	}
	c, err := cfgJSON(t, `{"password":"pw","poll_seconds":10,"consider_home_seconds":0,"presence":false,"smarthome":false,"use_tls":true,"verify_tls":true,"username":" me "}`)
	if err != nil || c.Poll != 10 || c.ConsiderHome != 0 || c.Presence || c.Smarthome || !c.UseTLS || !c.VerifyTLS || c.Username != "me" {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestParseConfigErrorsNeverHoldThePassword(t *testing.T) {
	for _, in := range []string{`{"password":"s3cret-pw","host":"bad host"}`, `{"password":"s3cret-pw","poll_seconds":1}`,
		`{"password":"s3cret-pw","presence_devices":5}`, `{"password":"s3cret-pw","consider_home_seconds":99999}`} {
		_, err := cfgJSON(t, in)
		if err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestParseTracked(t *testing.T) {
	c, err := cfgJSON(t, `{"password":"pw","presence_devices":["aa:bb:cc:dd:ee:ff"," Laptop-Anna ","AA-BB-CC-DD-EE-FF","112233445566","laptop-anna"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tracked) != 3 || c.Tracked[0].MAC != "AA:BB:CC:DD:EE:FF" || c.Tracked[1].Name != "Laptop-Anna" || c.Tracked[2].MAC != "11:22:33:44:55:66" {
		t.Fatalf("tracked %+v", c.Tracked)
	}
	// One text with several separators works as well.
	c, err = cfgJSON(t, "{\"password\":\"pw\",\"presence_devices\":\"aa:bb:cc:dd:ee:ff, phone;tv\\ntablet\"}")
	if err != nil || len(c.Tracked) != 4 {
		t.Fatalf("text form: %+v, %v", c.Tracked, err)
	}
	c, err = cfgJSON(t, `{"password":"pw","presence_devices":null}`)
	if err != nil || len(c.Tracked) != 0 {
		t.Fatalf("null: %+v, %v", c.Tracked, err)
	}
	var many []string
	for i := 0; i < 51; i++ {
		many = append(many, "host"+strings.Repeat("x", i%5)+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	b, _ := json.Marshal(map[string]any{"password": "pw", "presence_devices": many})
	if _, err := parseConfig(b); err == nil {
		t.Error("51 entries must be rejected")
	}
	if _, err := cfgJSON(t, `{"password":"pw","presence_devices":["`+strings.Repeat("a", 64)+`"]}`); err == nil {
		t.Error("a 64 character name must be rejected")
	}
}

func TestNormalizeMAC(t *testing.T) {
	for in, want := range map[string]string{"aa:bb:cc:dd:ee:ff": "AA:BB:CC:DD:EE:FF", "aa-bb-cc-dd-ee-ff": "AA:BB:CC:DD:EE:FF", "aabbccddeeff": "AA:BB:CC:DD:EE:FF"} {
		if got, ok := normalizeMAC(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "aa:bb:cc:dd:ee", "aa:bb:cc:dd:ee:fg", "aa:bb-cc:dd:ee:ff", "a:b:c:d:e:f", "aabbccddeef", "my-laptop"} {
		if _, ok := normalizeMAC(in); ok {
			t.Errorf("%q must not be a MAC", in)
		}
	}
}

func TestConfigEqual(t *testing.T) {
	a, _ := cfgJSON(t, `{"password":"pw","presence_devices":["aa:bb:cc:dd:ee:ff"]}`)
	b, _ := cfgJSON(t, `{"password":"pw","presence_devices":["AA-BB-CC-DD-EE-FF"]}`)
	c, _ := cfgJSON(t, `{"password":"pw2","presence_devices":["aa:bb:cc:dd:ee:ff"]}`)
	if !a.equal(b) || a.equal(c) {
		t.Error("equal")
	}
}
