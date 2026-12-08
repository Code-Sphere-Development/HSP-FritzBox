package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Service types of TR-064 (urn:dslforum-org:service:<name>:<version>).
const (
	svcPrefix        = "urn:dslforum-org:service:"
	svcDeviceInfo    = svcPrefix + "DeviceInfo:1"
	svcDeviceConfig  = svcPrefix + "DeviceConfig:1"
	svcUserInterface = svcPrefix + "UserInterface:1"
	svcWANCommon     = svcPrefix + "WANCommonInterfaceConfig:1"
	svcWANIP         = svcPrefix + "WANIPConnection:1"
	svcWANPPP        = svcPrefix + "WANPPPConnection:1"
	svcWANDSL        = svcPrefix + "WANDSLInterfaceConfig:1"
	svcHosts         = svcPrefix + "Hosts:1"
	svcWLANPrefix    = svcPrefix + "WLANConfiguration:"
)

// tr64 is a TR-064 client for one box: service discovery through
// /tr64desc.xml, SOAP calls with HTTP digest authentication. It is safe for
// concurrent use.
type tr64 struct {
	base string // http(s)://host:port, without trailing slash
	hc   *httpClient
	auth *digestAuth

	// sem lets one request at a time through: the digest nonce count must
	// reach the box in order, which concurrent requests (a command during a
	// poll) would not guarantee.
	sem chan struct{}

	mu       sync.Mutex
	services map[string]string // service type -> control URL path
	// authed: an authenticated call has been answered successfully. Until
	// then a SOAP fault 401 ("unknown action") cannot be told from a box that
	// refuses an unauthenticated caller, so it counts as an authentication
	// problem and not as "not supported".
	authed bool
}

func (t *tr64) setAuthed(v bool) {
	t.mu.Lock()
	t.authed = v
	t.mu.Unlock()
}

func (t *tr64) isAuthed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.authed
}

func newTR64(base string, hc *httpClient, user, pass string) *tr64 {
	return &tr64{base: base, hc: hc, auth: newDigestAuth(user, pass), sem: make(chan struct{}, 1)}
}

// discover reads the service description of the box (no authentication
// needed) and remembers the control URL of every service.
func (t *tr64) discover(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.base+"/tr64desc.xml", nil)
	if err != nil {
		return errors.New("invalid request URL")
	}
	r, err := t.hc.do(req)
	if err != nil {
		return err
	}
	if r.status != http.StatusOK {
		return &statusError{r.status}
	}
	services, err := parseServices(r.body)
	if err != nil {
		return err
	}
	if len(services) == 0 {
		return fmt.Errorf("%w: no TR-064 services listed (is TR-064 enabled on the box?)", errInvalidReply)
	}
	t.mu.Lock()
	t.services = services
	t.mu.Unlock()
	return nil
}

// parseServices collects serviceType -> controlURL of every <service>.
func parseServices(data []byte) (map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	out := map[string]string{}
	var inService bool
	var field, stype, ctrl string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, errInvalidReply
		}
		switch e := tok.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "service":
				inService, stype, ctrl = true, "", ""
			case "serviceType", "controlURL":
				if inService {
					field = e.Name.Local
				}
			}
		case xml.CharData:
			switch field {
			case "serviceType":
				stype += string(e)
			case "controlURL":
				ctrl += string(e)
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "serviceType", "controlURL":
				field = ""
			case "service":
				stype, ctrl = strings.TrimSpace(stype), strings.TrimSpace(ctrl)
				if inService && stype != "" && strings.HasPrefix(ctrl, "/") {
					if _, dup := out[stype]; !dup {
						out[stype] = ctrl
					}
				}
				inService = false
			}
		}
	}
}

// has reports whether the box listed the service.
func (t *tr64) has(svc string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.services[svc]
	return ok
}

// wlanIndexes returns the numbers n of the WLANConfiguration:n services in
// ascending order.
func (t *tr64) wlanIndexes() []int {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []int
	for s := range t.services {
		if rest, ok := strings.CutPrefix(s, svcWLANPrefix); ok {
			if n, err := strconv.Atoi(rest); err == nil && n > 0 && n < 100 {
				out = append(out, n)
			}
		}
	}
	sort.Ints(out)
	return out
}

// values is the answer of an action: the out arguments by name, without the
// leading "New".
type values map[string]string

// flag reads a boolean ("1", "true").
func (v values) flag(name string) bool {
	s := strings.TrimSpace(v[name])
	return s == "1" || strings.EqualFold(s, "true")
}

// int reads an integer; ok is false if the value is missing or not a number.
func (v values) int(name string) (int64, bool) {
	s, present := v[name]
	if !present {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n, err == nil
}

// call runs an action. args are name/value pairs ("NewEnable", "1"). The
// errors map the TR-064 codes the plugin cares about: 401 (unknown action)
// is errUnsupported, 606 (no right) is errNoPermission, a rejected login is
// errAuth.
func (t *tr64) call(ctx context.Context, svc, action string, args ...string) (values, error) {
	t.mu.Lock()
	ctrl, ok := t.services[svc]
	t.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%s: %w", strings.TrimPrefix(svc, svcPrefix), errUnsupported)
	}
	select {
	case t.sem <- struct{}{}:
		defer func() { <-t.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	body := envelope(svc, action, args)
	var r reply
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+ctrl, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("invalid request URL")
		}
		req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
		req.Header.Set("SOAPAction", `"`+svc+"#"+action+`"`)
		req.Header.Set("Accept", "text/xml")
		auth, err := t.auth.authorize(req.Method, req.URL.RequestURI())
		if err != nil {
			return nil, errors.New("digest authentication failed locally")
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if r, err = t.hc.do(req); err != nil {
			return nil, err
		}
		if r.status != http.StatusUnauthorized {
			break
		}
		learned, err := t.auth.learn(r.header.Values("Www-Authenticate"))
		if err != nil {
			return nil, err
		}
		if !learned || attempt > 0 {
			t.setAuthed(false)
			return nil, errAuth
		}
	}
	switch r.status {
	case http.StatusOK:
		vals, fault, err := parseSOAP(r.body)
		if err != nil {
			return nil, err
		}
		if fault != nil {
			return nil, t.wrapFault(action, fault)
		}
		t.setAuthed(true)
		return vals, nil
	case http.StatusInternalServerError:
		_, fault, err := parseSOAP(r.body)
		if err == nil && fault != nil {
			return nil, t.wrapFault(action, fault)
		}
	}
	return nil, &statusError{r.status}
}

// wrapFault maps a SOAP fault. 401 means "unknown action" only if the box has
// accepted the login before; otherwise the cause is most likely the missing
// authentication, and marking the action unsupported would hide it for good.
func (t *tr64) wrapFault(action string, f *soapError) error {
	switch f.code {
	case 401:
		if !t.isAuthed() {
			return fmt.Errorf("%s: %w", action, errAuth)
		}
		return fmt.Errorf("%s: %w", action, errUnsupported)
	case 606:
		return fmt.Errorf("%s: %w", action, errNoPermission)
	}
	return fmt.Errorf("%s: %w", action, f)
}

// envelope builds the SOAP request of an action.
func envelope(svc, action string, args []string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` +
		`<s:Envelope s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/" xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">` +
		`<s:Body><u:` + action + ` xmlns:u="` + svc + `">`)
	for i := 0; i+1 < len(args); i += 2 {
		b.WriteString("<" + args[i] + ">")
		_ = xml.EscapeText(&b, []byte(args[i+1]))
		b.WriteString("</" + args[i] + ">")
	}
	b.WriteString(`</u:` + action + `></s:Body></s:Envelope>`)
	return b.Bytes()
}

// parseSOAP reads a SOAP answer: the out arguments, or the fault.
func parseSOAP(data []byte) (values, *soapError, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var inBody bool
	depth := 0 // depth below the Body element
	var respName string
	vals := values{}
	var fault *soapError
	var cur string // current out argument or fault field
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, errInvalidReply
		}
		switch e := tok.(type) {
		case xml.StartElement:
			if !inBody {
				if e.Name.Local == "Body" {
					inBody = true
				}
				continue
			}
			depth++
			switch {
			case depth == 1:
				respName = e.Name.Local
				if respName == "Fault" {
					fault = &soapError{}
				}
			case fault != nil:
				if e.Name.Local == "errorCode" || e.Name.Local == "errorDescription" {
					cur = e.Name.Local
					text.Reset()
				}
			case depth == 2:
				cur = strings.TrimPrefix(e.Name.Local, "New")
				text.Reset()
			}
		case xml.CharData:
			if cur != "" {
				text.Write(e)
			}
		case xml.EndElement:
			if !inBody {
				continue
			}
			if depth == 0 {
				inBody = false
				continue
			}
			if cur != "" {
				s := strings.TrimSpace(text.String())
				switch {
				case fault != nil && cur == "errorCode":
					n, _ := strconv.Atoi(s)
					fault.code = n
				case fault != nil && cur == "errorDescription":
					fault.desc = cleanText(s, 80)
				case fault == nil:
					vals[cur] = s
				}
				cur = ""
			}
			depth--
		}
	}
	if respName == "" {
		return nil, nil, errInvalidReply
	}
	if fault != nil {
		return nil, fault, nil
	}
	return vals, nil, nil
}
