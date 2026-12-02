package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// ---------------------------------------------------------------- sink

type recState struct {
	avail  pluginsdk.Availability
	reason string
	value  map[string]any
}

// recSink records what the plugin reports.
type recSink struct {
	mu      sync.Mutex
	devices map[string]pluginsdk.Device
	removed []string
	states  map[string]recState
	sent    []string // ids in the order of the state reports
	logs    []string
}

func newRecSink() *recSink {
	return &recSink{devices: map[string]pluginsdk.Device{}, states: map[string]recState{}}
}

func (r *recSink) UpsertDevice(d pluginsdk.Device) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.devices[d.ExternalID] = d
	return nil
}

func (r *recSink) RemoveDevice(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.devices, id)
	r.removed = append(r.removed, id)
	return nil
}

func (r *recSink) StateWithReason(id string, avail pluginsdk.Availability, reason string, reported any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := recState{avail: avail, reason: reason}
	if reported != nil {
		b, _ := json.Marshal(reported)
		_ = json.Unmarshal(b, &st.value)
	} else if old, ok := r.states[id]; ok {
		st.value = old.value // nil keeps the last value
	}
	r.states[id] = st
	r.sent = append(r.sent, id)
	return nil
}

func (r *recSink) Logf(level, format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, level+": "+fmt.Sprintf(format, args...))
}

func (r *recSink) state(id string) recState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.states[id]
}

func (r *recSink) device(id string) (pluginsdk.Device, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.devices[id]
	return d, ok
}

func (r *recSink) logText() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.logs, "\n")
}

func (r *recSink) sentCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sent)
}

func (r *recSink) deviceIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id := range r.devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// dump is everything the plugin published as one text: devices (names,
// attributes) and states. Tests look for secrets in it.
func (r *recSink) dump() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, _ := json.Marshal(r.devices)
	s, _ := json.Marshal(r.states)
	return string(b) + string(s) + strings.Join(r.logs, "\n")
}

func capByKey(t *testing.T, d pluginsdk.Device, key string) pluginsdk.Capability {
	t.Helper()
	for _, c := range d.Capabilities {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("device %s has no capability %q (has %v)", d.ExternalID, key, capKeys(d))
	return pluginsdk.Capability{}
}

func capKeys(d pluginsdk.Device) []string {
	var keys []string
	for _, c := range d.Capabilities {
		keys = append(keys, c.Key)
	}
	return keys
}

func hasCap(d pluginsdk.Device, key string) bool {
	for _, c := range d.Capabilities {
		if c.Key == key {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- TR-064 fake

type fault struct {
	code int
	desc string
}

type trAction func(args map[string]string) (map[string]string, *fault)

// fakeTR is a TR-064 service with HTTP digest authentication.
type fakeTR struct {
	*httptest.Server
	t          *testing.T
	user, pass string
	realm      string
	services   []string // service types listed in tr64desc.xml

	mu        sync.Mutex
	nonce     string
	nonceSeq  int
	actions   map[string]trAction // "<service>#<action>"
	calls     []string
	challenge int            // 401 answers sent
	badAuth   int            // authorizations that did not verify
	nc        map[string]int // last nc per nonce
	noAuth    bool           // box without password: no authentication
	redirect  string         // answer every request with a redirect to this URL
	huge      bool           // answer with more than the size limit
	hang      bool           // never answer
	down      bool           // close every connection without an answer
	lastHdr   http.Header    // headers of the last SOAP request
}

func newFakeTR(t *testing.T, user, pass string, services ...string) *fakeTR {
	f := &fakeTR{t: t, user: user, pass: pass, realm: "F!Box SOAP-Auth", services: services,
		actions: map[string]trAction{}, nc: map[string]int{}}
	f.rotateNonce()
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

// flags are read under the mutex: tests change them while the server runs.
type trFlags struct {
	noAuth, huge, hang, down bool
	redirect                 string
}

func (f *fakeTR) flagsNow() trFlags {
	f.mu.Lock()
	defer f.mu.Unlock()
	return trFlags{f.noAuth, f.huge, f.hang, f.down, f.redirect}
}

func (f *fakeTR) setDown(v bool)       { f.mu.Lock(); f.down = v; f.mu.Unlock() }
func (f *fakeTR) setHuge(v bool)       { f.mu.Lock(); f.huge = v; f.mu.Unlock() }
func (f *fakeTR) setHang(v bool)       { f.mu.Lock(); f.hang = v; f.mu.Unlock() }
func (f *fakeTR) setRedirect(v string) { f.mu.Lock(); f.redirect = v; f.mu.Unlock() }

func (f *fakeTR) rotateNonce() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nonceSeq++
	f.nonce = fmt.Sprintf("F758BE72FB999C%02X", f.nonceSeq)
}

func (f *fakeTR) on(svcAction string, fn trAction) {
	f.mu.Lock()
	f.actions[svcAction] = fn
	f.mu.Unlock()
}

// ok registers an action answering with fixed values.
func (f *fakeTR) ok(svcAction string, kv ...string) {
	vals := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		vals[kv[i]] = kv[i+1]
	}
	f.on(svcAction, func(map[string]string) (map[string]string, *fault) { return vals, nil })
}

func (f *fakeTR) fail(svcAction string, code int, desc string) {
	f.on(svcAction, func(map[string]string) (map[string]string, *fault) { return nil, &fault{code, desc} })
}

func (f *fakeTR) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeTR) called(prefix string) int {
	n := 0
	for _, c := range f.callLog() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func ctrlPath(svc string) string {
	name := strings.TrimPrefix(svc, svcPrefix)
	return "/upnp/control/" + strings.NewReplacer(":", "_").Replace(strings.ToLower(name))
}

func (f *fakeTR) setServices(s ...string) { f.mu.Lock(); f.services = s; f.mu.Unlock() }

func (f *fakeTR) descXML() string {
	f.mu.Lock()
	services := append([]string(nil), f.services...)
	f.mu.Unlock()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><root xmlns="urn:dslforum-org:device-1-0"><device><deviceType>urn:dslforum-org:device:InternetGatewayDevice:1</deviceType><serviceList>`)
	for _, s := range services {
		fmt.Fprintf(&b, `<service><serviceType>%s</serviceType><serviceId>x</serviceId><controlURL>%s</controlURL><eventSubURL>%s</eventSubURL><SCPDURL>/x.xml</SCPDURL></service>`, s, ctrlPath(s), ctrlPath(s))
	}
	b.WriteString(`</serviceList></device></root>`)
	return b.String()
}

func (f *fakeTR) serve(w http.ResponseWriter, r *http.Request) {
	fl := f.flagsNow()
	if fl.redirect != "" {
		http.Redirect(w, r, fl.redirect, http.StatusFound)
		return
	}
	if fl.down {
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				_ = c.Close()
			}
		}
		return
	}
	if fl.hang {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
		return
	}
	if fl.huge {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(strings.Repeat("a", maxResponse+10)))
		return
	}
	if r.URL.Path == "/tr64desc.xml" {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, f.descXML())
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	f.mu.Lock()
	f.lastHdr = r.Header.Clone()
	f.mu.Unlock()
	svcAction := strings.Trim(r.Header.Get("SOAPAction"), `"`)
	svc, action, _ := strings.Cut(svcAction, "#")
	if !fl.noAuth && !f.authorized(r) {
		f.mu.Lock()
		f.challenge++
		nonce := f.nonce
		f.mu.Unlock()
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"`, f.realm, nonce))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	args, _, _ := parseSOAP(body)
	var keys []string
	for k, v := range args {
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	f.mu.Lock()
	f.calls = append(f.calls, action+"("+strings.Join(keys, ",")+")")
	var fn trAction
	if strings.HasPrefix(svc, svcPrefix) {
		fn = f.actions[svc[len(svcPrefix):]+"#"+action]
	}
	f.mu.Unlock()
	if fn == nil {
		f.writeFault(w, 401, "Invalid Action")
		return
	}
	vals, flt := fn(args)
	if flt != nil {
		f.writeFault(w, flt.code, flt.desc)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%sResponse xmlns:u="%s">`, action, svc)
	for k, v := range vals {
		fmt.Fprintf(&b, "<New%s>%s</New%s>", k, v, k)
	}
	fmt.Fprintf(&b, `</u:%sResponse></s:Body></s:Envelope>`, action)
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	_, _ = io.WriteString(w, b.String())
}

func (f *fakeTR) writeFault(w http.ResponseWriter, code int, desc string) {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusInternalServerError)
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail><UPnPError xmlns="urn:dslforum-org:control-1-0"><errorCode>%d</errorCode><errorDescription>%s</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`, code, desc)
}

// authorized verifies the digest Authorization header of a request.
func (f *fakeTR) authorized(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "Digest ") {
		return false
	}
	p := parseAuthParams(h[7:])
	f.mu.Lock()
	defer f.mu.Unlock()
	if p["username"] != f.user || p["realm"] != f.realm || p["nonce"] != f.nonce || p["uri"] != r.URL.RequestURI() || p["qop"] != "auth" {
		f.badAuth++
		return false
	}
	n, err := strconv.ParseInt(p["nc"], 16, 32)
	if err != nil || int(n) <= f.nc[f.nonce] {
		f.badAuth++
		return false
	}
	want := digestResponse(f.user, f.realm, f.pass, r.Method, r.URL.RequestURI(), f.nonce, p["nc"], p["cnonce"], "auth", false)
	if p["response"] != want {
		f.badAuth++
		return false
	}
	f.nc[f.nonce] = int(n)
	return true
}

// newTestClient returns an httpClient on the default transport settings.
func newTestClient() *httpClient { return &httpClient{c: newHTTPClient(false)} }
