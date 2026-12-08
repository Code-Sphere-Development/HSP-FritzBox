package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var allServices = []string{svcDeviceInfo, svcDeviceConfig, svcUserInterface, svcWANCommon, svcWANIP, svcHosts,
	svcWLANPrefix + "1", svcWLANPrefix + "2", svcWLANPrefix + "3"}

func newTR(t *testing.T, f *fakeTR, pass string) *tr64 {
	t.Helper()
	tr := newTR64(f.URL, newTestClient(), f.user, pass)
	if err := tr.discover(context.Background()); err != nil {
		t.Fatalf("discover: %v", err)
	}
	return tr
}

// RFC 2617, section 3.5.
func TestDigestResponseRFC2617Vector(t *testing.T) {
	got := digestResponse("Mufasa", "testrealm@host.com", "Circle Of Life", "GET", "/dir/index.html",
		"dcd98b7102dd2f0e8b11d0f600bfb0c093", "00000001", "0a4f113b", "auth", false)
	if got != "6629fae49393a05397450978507c4ef1" {
		t.Fatalf("response %s", got)
	}
}

func TestParseAuthParams(t *testing.T) {
	p := parseAuthParams(`realm="F!Box SOAP-Auth", nonce="abc\"d", algorithm=MD5, qop="auth,auth-int", opaque=xyz`)
	if p["realm"] != "F!Box SOAP-Auth" || p["nonce"] != `abc"d` || p["algorithm"] != "MD5" || p["qop"] != "auth,auth-int" || p["opaque"] != "xyz" {
		t.Fatalf("%v", p)
	}
}

func TestDigestHandshakeAndNonceReuse(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", allServices...)
	f.ok("DeviceInfo:1#GetInfo", "ModelName", "FRITZ!Box 7590", "SoftwareVersion", "7.57")
	tr := newTR(t, f, "pw")
	v, err := tr.call(context.Background(), svcDeviceInfo, "GetInfo")
	if err != nil || v["ModelName"] != "FRITZ!Box 7590" {
		t.Fatalf("%v %v", v, err)
	}
	if f.challenge != 1 {
		t.Fatalf("first call: %d challenges, want 1", f.challenge)
	}
	for i := 0; i < 3; i++ {
		if _, err := tr.call(context.Background(), svcDeviceInfo, "GetInfo"); err != nil {
			t.Fatal(err)
		}
	}
	if f.challenge != 1 || f.badAuth != 0 {
		t.Fatalf("the nonce was not reused: %d challenges, %d bad authorizations", f.challenge, f.badAuth)
	}
}

func TestDigestStaleNonceIsRenewed(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", allServices...)
	f.ok("DeviceInfo:1#GetInfo", "ModelName", "x")
	tr := newTR(t, f, "pw")
	if _, err := tr.call(context.Background(), svcDeviceInfo, "GetInfo"); err != nil {
		t.Fatal(err)
	}
	f.rotateNonce()
	if _, err := tr.call(context.Background(), svcDeviceInfo, "GetInfo"); err != nil {
		t.Fatalf("after a nonce change: %v", err)
	}
	if f.challenge != 2 {
		t.Fatalf("%d challenges, want 2", f.challenge)
	}
}

func TestWrongPasswordIsAuthError(t *testing.T) {
	f := newFakeTR(t, "smart", "right-pw", allServices...)
	f.ok("DeviceInfo:1#GetInfo", "ModelName", "x")
	tr := newTR(t, f, "wrong-pw-s3cret")
	_, err := tr.call(context.Background(), svcDeviceInfo, "GetInfo")
	if !errors.Is(err, errAuth) {
		t.Fatalf("want errAuth, got %v", err)
	}
	for _, secret := range []string{"wrong-pw-s3cret", "right-pw", "F758BE72", "smart"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaks %q: %v", secret, err)
		}
	}
	if f.challenge != 2 {
		t.Fatalf("%d challenges: the client must try once with the challenge and give up", f.challenge)
	}
}

func TestSOAPEnvelopeAndHeaders(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", allServices...)
	f.ok("Hosts:1#GetSpecificHostEntry", "Active", "1")
	tr := newTR(t, f, "pw")
	if _, err := tr.call(context.Background(), svcHosts, "GetSpecificHostEntry", "NewMACAddress", `AA:BB<&>"`); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	h := f.lastHdr
	f.mu.Unlock()
	if h.Get("SOAPAction") != `"urn:dslforum-org:service:Hosts:1#GetSpecificHostEntry"` || !strings.HasPrefix(h.Get("Content-Type"), "text/xml") {
		t.Fatalf("headers %v", h)
	}
	if got := f.callLog()[0]; got != `GetSpecificHostEntry(MACAddress=AA:BB<&>")` {
		t.Fatalf("argument not escaped and read back: %q", got)
	}
	body := string(envelope(svcHosts, "GetSpecificHostEntry", []string{"NewMACAddress", "a&b"}))
	if !strings.Contains(body, `<u:GetSpecificHostEntry xmlns:u="urn:dslforum-org:service:Hosts:1"><NewMACAddress>a&amp;b</NewMACAddress></u:GetSpecificHostEntry>`) {
		t.Fatalf("envelope %s", body)
	}
}

func TestParseSOAPFixtures(t *testing.T) {
	// From "TR-064 First Steps", examples 10.6 and 10.7.4.
	v, fl, err := parseSOAP([]byte(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>
<u:GetSecurityPortResponse xmlns:u="urn:dslforum-org:service:DeviceInfo:1">
<NewSecurityPort>49443</NewSecurityPort>
</u:GetSecurityPortResponse>
</s:Body> </s:Envelope>`))
	if err != nil || fl != nil || v["SecurityPort"] != "49443" {
		t.Fatalf("%v %v %v", v, fl, err)
	}
	v, _, err = parseSOAP([]byte(`<?xml version="1.0" encoding="utf-8"?>
<s:Envelope s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/" xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" >
<s:Header><h:NextChallenge xmlns:h="http://soap-authentication.org/digest/2001/10/" s:mustUnderstand="1"><Status>Authenticated</Status><Nonce>0B9813494DD27C93</Nonce><Realm>F!Box SOAP-Auth</Realm></h:NextChallenge></s:Header>
<s:Body><u:GetHostNumberOfEntriesResponse xmlns:u="urn:dslforum-org:service:Hosts:1"><HostNumberOfEntries>42</HostNumberOfEntries></u:GetHostNumberOfEntriesResponse></s:Body></s:Envelope>`))
	if err != nil || v["HostNumberOfEntries"] != "42" || len(v) != 1 {
		t.Fatalf("header must not leak into the values: %v %v", v, err)
	}
	_, fl, err = parseSOAP([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail><UPnPError xmlns="urn:dslforum-org:control-1-0"><errorCode>714</errorCode><errorDescription>NoSuchEntryInArray</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`))
	if err != nil || fl == nil || fl.code != 714 || fl.desc != "NoSuchEntryInArray" {
		t.Fatalf("fault: %+v %v", fl, err)
	}
	for _, bad := range []string{"", "not xml", "<a><b>", `<s:Envelope xmlns:s="x"><s:Body></s:Body></s:Envelope>`} {
		if _, _, err := parseSOAP([]byte(bad)); !errors.Is(err, errInvalidReply) {
			t.Errorf("%q: want errInvalidReply, got %v", bad, err)
		}
	}
	// An empty out argument is kept as an empty text.
	v, _, err = parseSOAP([]byte(`<s:Envelope xmlns:s="x"><s:Body><u:AResponse xmlns:u="y"><NewEmpty/><NewX>1</NewX></u:AResponse></s:Body></s:Envelope>`))
	if err != nil || v["Empty"] != "" || v["X"] != "1" {
		t.Fatalf("%v %v", v, err)
	}
	if _, ok := v["Empty"]; !ok {
		t.Fatal("empty argument dropped")
	}
}

func TestDiscoveryParsesServices(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", svcWLANPrefix+"3", svcDeviceInfo, svcWLANPrefix+"1", svcWANPPP, svcWLANPrefix+"10")
	tr := newTR(t, f, "pw")
	if !tr.has(svcDeviceInfo) || !tr.has(svcWANPPP) || tr.has(svcWANIP) {
		t.Fatal("has")
	}
	if got := tr.wlanIndexes(); len(got) != 3 || got[0] != 1 || got[1] != 3 || got[2] != 10 {
		t.Fatalf("wlan indexes %v", got)
	}
	// An action of a service the box does not list is "not supported", not a request.
	if _, err := tr.call(context.Background(), svcWANIP, "GetStatusInfo"); !errors.Is(err, errUnsupported) {
		t.Fatal(err)
	}
	if f.called("GetStatusInfo") != 0 {
		t.Fatal("must not call a service that is not listed")
	}
	// A description without services is rejected.
	f2 := newFakeTR(t, "u", "p")
	if err := newTR64(f2.URL, newTestClient(), "u", "p").discover(context.Background()); !errors.Is(err, errInvalidReply) {
		t.Fatalf("empty description: %v", err)
	}
}

func TestErrorMapping(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", allServices...)
	f.fail("DeviceInfo:1#GetInfo", 606, "Action not authorized")
	f.fail("DeviceConfig:1#Reboot", 820, "Internal Error")
	tr := newTR(t, f, "pw")
	ctx := context.Background()
	// "Unknown action" counts only after the box accepted the login once.
	f.ok("UserInterface:1#GetInfo", "UpgradeAvailable", "0")
	if _, err := tr.call(ctx, svcUserInterface, "GetInfo"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.call(ctx, svcDeviceInfo, "GetInfo"); !errors.Is(err, errNoPermission) {
		t.Errorf("606: %v", err)
	}
	if _, err := tr.call(ctx, svcDeviceInfo, "Nope"); !errors.Is(err, errUnsupported) {
		t.Errorf("401: %v", err)
	}
	_, err := tr.call(ctx, svcDeviceConfig, "Reboot")
	var se *soapError
	if !errors.As(err, &se) || se.code != 820 || !strings.Contains(err.Error(), "Reboot") {
		t.Errorf("fault: %v", err)
	}
	// HTTP 503 (the box throttles unauthenticated clients) and a plain 500.
	for _, code := range []int{503, 500} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/tr64desc.xml" {
				_, _ = w.Write([]byte(newFakeTR(t, "u", "p", svcDeviceInfo).descXML()))
				return
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte("<html>secret internals</html>"))
		}))
		c := newTR64(srv.URL, newTestClient(), "u", "p")
		if err := c.discover(ctx); err != nil {
			t.Fatal(err)
		}
		_, err := c.call(ctx, svcDeviceInfo, "GetInfo")
		var st *statusError
		if !errors.As(err, &st) || st.code != code || strings.Contains(err.Error(), "secret internals") {
			t.Errorf("HTTP %d: %v", code, err)
		}
		srv.Close()
	}
}

func TestRedirectIsNotFollowedAndCarriesNothing(t *testing.T) {
	var leaked int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked++ }))
	defer other.Close()
	f := newFakeTR(t, "smart", "pw", allServices...)
	tr := newTR(t, f, "pw")
	f.setRedirect(other.URL)
	_, err := tr.call(context.Background(), svcDeviceInfo, "GetInfo")
	if !errors.Is(err, errRedirect) || leaked != 0 {
		t.Fatalf("err %v, requests to the redirect target %d", err, leaked)
	}
	if err := tr.discover(context.Background()); !errors.Is(err, errRedirect) {
		t.Fatalf("discover: %v", err)
	}
}

func TestOversizedAndSlowAnswers(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", allServices...)
	tr := newTR(t, f, "pw")
	f.setHuge(true)
	if _, err := tr.call(context.Background(), svcDeviceInfo, "GetInfo"); !errors.Is(err, errTooLarge) {
		t.Fatalf("huge: %v", err)
	}
	f.setHuge(false)
	f.setHang(true)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := tr.call(ctx, svcDeviceInfo, "GetInfo")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("deadline: %v after %v", err, time.Since(start))
	}
}

func TestTypedActions(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", append(allServices, svcWANDSL, svcWANPPP)...)
	f.ok("WANCommonInterfaceConfig:1#GetCommonLinkProperties", "WANAccessType", "DSL", "Layer1UpstreamMaxBitRate", "46999000",
		"Layer1DownstreamMaxBitRate", "109999000", "PhysicalLinkStatus", "Up")
	f.ok("WANCommonInterfaceConfig:1#GetAddonInfos", "ByteSendRate", "1250", "ByteReceiveRate", "125000",
		"TotalBytesSent", "123", "TotalBytesReceived", "456", "X_AVM_DE_TotalBytesSent64", "5000000000", "X_AVM_DE_TotalBytesReceived64", "90000000000")
	f.ok("WANCommonInterfaceConfig:1#GetTotalBytesSent", "TotalBytesSent", "11")
	f.ok("WANCommonInterfaceConfig:1#GetTotalBytesReceived", "TotalBytesReceived", "22")
	f.ok("WANIPConnection:1#GetStatusInfo", "ConnectionStatus", "Connected", "LastConnectionError", "ERROR_NONE", "Uptime", "86400")
	f.ok("WANIPConnection:1#GetExternalIPAddress", "ExternalIPAddress", " 84.150.1.2 ")
	f.ok("WANIPConnection:1#X_AVM-DE_GetExternalIPv6Address", "ExternalIPv6Address", "2003:de:1::1", "PrefixLength", "64")
	f.ok("WANIPConnection:1#ForceTermination")
	f.ok("DeviceInfo:1#GetInfo", "ModelName", "FRITZ!Box 7590", "SoftwareVersion", "154.07.57", "SerialNumber", "3CA62F000001", "UpTime", "7200")
	f.ok("UserInterface:1#GetInfo", "UpgradeAvailable", "1", "PasswordRequired", "1")
	f.ok("DeviceConfig:1#Reboot")
	f.ok("WANDSLInterfaceConfig:1#GetInfo", "Status", "Up", "DownstreamCurrRate", "108000", "UpstreamCurrRate", "46000",
		"DownstreamNoiseMargin", "95", "UpstreamNoiseMargin", "60", "DownstreamAttenuation", "120", "UpstreamAttenuation", "80")
	f.ok("WLANConfiguration:1#GetInfo", "Enable", "1", "Status", "Up", "X_AVM-DE_FrequencyBand", "2400")
	f.ok("WLANConfiguration:3#X_AVM-DE_GetWLANExtInfo", "X_AVM-DE_APEnabled", "1", "X_AVM-DE_APType", "guest", "X_AVM-DE_FrequencyBand", "5000")
	f.ok("WLANConfiguration:2#SetEnable")
	f.on("Hosts:1#GetSpecificHostEntry", func(a map[string]string) (map[string]string, *fault) {
		if a["MACAddress"] != "AA:BB:CC:DD:EE:FF" {
			return nil, &fault{714, "NoSuchEntryInArray"}
		}
		return map[string]string{"IPAddress": "192.168.178.24", "InterfaceType": "802.11", "Active": "1", "HostName": "phone-anna", "MACAddress": a["MACAddress"]}, nil
	})
	f.ok("Hosts:1#GetHostNumberOfEntries", "HostNumberOfEntries", "3")
	f.on("Hosts:1#GetGenericHostEntry", func(a map[string]string) (map[string]string, *fault) {
		if a["Index"] == "7" {
			return nil, &fault{713, "SpecifiedArrayIndexInvalid"}
		}
		return map[string]string{"HostName": "host" + a["Index"], "MACAddress": "AA:BB:CC:00:00:0" + a["Index"], "Active": "0"}, nil
	})
	tr := newTR(t, f, "pw")
	ctx := context.Background()

	if p, err := tr.linkProperties(ctx); err != nil || !p.hasMax || p.maxDown != 109999000 || p.maxUp != 46999000 || p.physicalStatus != "Up" {
		t.Errorf("link %+v %v", p, err)
	}
	if a, err := tr.addonInfos(ctx); err != nil || !a.hasRates || a.sendRate != 1250 || a.recvRate != 125000 || !a.hasTotals || a.totalSent != 5000000000 || a.totalRecv != 90000000000 {
		t.Errorf("addon %+v %v", a, err)
	}
	if s, r, err := tr.totalBytes(ctx); err != nil || s != 11 || r != 22 {
		t.Errorf("totals %d %d %v", s, r, err)
	}
	if w, err := tr.wanStatus(ctx, svcWANIP); err != nil || w.status != "Connected" || !w.hasUptime || w.uptime != 86400 {
		t.Errorf("wan %+v %v", w, err)
	}
	if ip, err := tr.externalIP(ctx, svcWANIP); err != nil || ip != "84.150.1.2" {
		t.Errorf("ip %q %v", ip, err)
	}
	if ip, err := tr.externalIPv6(ctx, svcWANIP); err != nil || ip != "2003:de:1::1" {
		t.Errorf("ipv6 %q %v", ip, err)
	}
	if err := tr.forceTermination(ctx, svcWANIP); err != nil {
		t.Errorf("reconnect: %v", err)
	}
	if d, err := tr.deviceInfo(ctx); err != nil || d.model != "FRITZ!Box 7590" || d.firmware != "154.07.57" || d.serial != "3CA62F000001" || !d.hasUptime || d.uptime != 7200 {
		t.Errorf("info %+v %v", d, err)
	}
	if up, err := tr.upgradeAvailable(ctx); err != nil || !up {
		t.Errorf("upgrade %v %v", up, err)
	}
	if err := tr.reboot(ctx); err != nil {
		t.Errorf("reboot: %v", err)
	}
	if d, err := tr.dsl(ctx); err != nil || d.status != "Up" || d.downRate != 108000 || d.upRate != 46000 || d.downMargin != 95 || d.upMargin != 60 {
		t.Errorf("dsl %+v %v", d, err)
	}
	if w, err := tr.wlan(ctx, 1); err != nil || !w.enabled || w.band != "2400" {
		t.Errorf("wlan %+v %v", w, err)
	}
	if g, band, err := tr.wlanKind(ctx, 3); err != nil || !g || band != "5000" {
		t.Errorf("wlan kind %v %q %v", g, band, err)
	}
	if err := tr.setWLAN(ctx, 2, false); err != nil {
		t.Errorf("setWLAN: %v", err)
	}
	if got := f.callLog(); !contains(got, "SetEnable(Enable=0)") {
		t.Errorf("SetEnable not sent with Enable=0: %v", got)
	}
	if err := tr.setWLAN(ctx, 2, true); err != nil || !contains(f.callLog(), "SetEnable(Enable=1)") {
		t.Errorf("SetEnable on: %v", err)
	}
	if h, err := tr.hostByMAC(ctx, "AA:BB:CC:DD:EE:FF"); err != nil || !h.active || h.ip != "192.168.178.24" || h.iface != "802.11" || h.name != "phone-anna" {
		t.Errorf("host %+v %v", h, err)
	}
	if _, err := tr.hostByMAC(ctx, "00:00:00:00:00:01"); !errors.Is(err, errNoSuchHost) {
		t.Errorf("unknown host: %v", err)
	}
	if n, err := tr.hostCount(ctx); err != nil || n != 3 {
		t.Errorf("count %d %v", n, err)
	}
	if h, err := tr.hostByIndex(ctx, 2); err != nil || h.name != "host2" {
		t.Errorf("index %+v %v", h, err)
	}
	if _, err := tr.hostByIndex(ctx, 7); !errors.Is(err, errNoSuchHost) {
		t.Errorf("index out of range: %v", err)
	}
}

func TestInvalidValuesAreReported(t *testing.T) {
	f := newFakeTR(t, "smart", "pw", allServices...)
	f.ok("UserInterface:1#GetInfo", "PasswordRequired", "1")
	f.ok("WLANConfiguration:1#GetInfo", "Status", "Up")
	f.ok("WANCommonInterfaceConfig:1#GetCommonLinkProperties", "Layer1UpstreamMaxBitRate", "x")
	f.ok("Hosts:1#GetHostNumberOfEntries", "HostNumberOfEntries", "many")
	tr := newTR(t, f, "pw")
	ctx := context.Background()
	if _, err := tr.upgradeAvailable(ctx); !errors.Is(err, errInvalidReply) {
		t.Errorf("upgrade: %v", err)
	}
	if _, err := tr.wlan(ctx, 1); !errors.Is(err, errInvalidReply) {
		t.Errorf("wlan: %v", err)
	}
	if p, err := tr.linkProperties(ctx); err != nil || p.hasMax {
		t.Errorf("link: %+v %v", p, err)
	}
	if _, err := tr.hostCount(ctx); !errors.Is(err, errInvalidReply) {
		t.Errorf("count: %v", err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
