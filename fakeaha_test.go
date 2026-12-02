package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
)

// ---------------------------------------------------------------- AHA fake

// fakeAHA is the login and the AHA interface of a box.
type fakeAHA struct {
	*httptest.Server
	t *testing.T

	// Login: the challenge and the one response that is accepted.
	challenge    string
	wantResponse string
	user         string
	noHomeAuto   bool

	mu         sync.Mutex
	sids       []string // session IDs handed out, in order
	validSID   string
	logins     int
	logouts    int
	blocked    int // BlockTime to answer
	listXML    string
	cmds       []string // "<cmd> ain=<ain> <params>"
	expireNext bool     // the next command with the valid sid gets a 403 and the sid dies
	forbidAll  bool     // every command gets a 403 (no right), also after a login
	redirect   string
	requestLog []string // request URIs (sid redacted), to check the sid is only a parameter
}

// AVM's documented vectors (HTTP_Session-ID_DE.pdf).
const (
	ahaPBKDF2Challenge = "2$10000$5A1711$2000$5A1722"
	ahaPBKDF2Password  = "1example!"
	ahaPBKDF2Response  = "5A1722$1798a1672bca7c6463d6b245f82b53703b0f50813401b03e4045a5861e689adb"
	ahaMD5Challenge    = "1234567z"
	ahaMD5Password     = "äbc"
	ahaMD5Response     = "1234567z-9e224a41eeefa284df7bb0f26c2913e2"
)

func newFakeAHA(t *testing.T, challenge, wantResponse string) *fakeAHA {
	f := &fakeAHA{t: t, challenge: challenge, wantResponse: wantResponse, user: "smart",
		sids: []string{"0123456789abcdef", "fedcba9876543210", "aaaabbbbccccdddd", "1111222233334444"}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAHA) sessionXML(sid string, block int, rights bool) string {
	r := ""
	if rights {
		r = `<Rights><Name>BoxAdmin</Name><Access>2</Access><Name>App</Name><Access>2</Access>`
		if !f.noHomeAuto {
			r += `<Name>HomeAuto</Name><Access>2</Access>`
		}
		r += `</Rights>`
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><SessionInfo><SID>%s</SID><Challenge>%s</Challenge><BlockTime>%d</BlockTime><Users><User last="1">%s</User></Users>%s</SessionInfo>`,
		sid, f.challenge, block, f.user, r)
}

func (f *fakeAHA) serve(w http.ResponseWriter, r *http.Request) {
	if f.redirect != "" {
		http.Redirect(w, r, f.redirect, http.StatusFound)
		return
	}
	q := r.URL.Query()
	redacted := r.URL.Path + "?" + strings.ReplaceAll(r.URL.RawQuery, q.Get("sid"), "SID")
	f.mu.Lock()
	f.requestLog = append(f.requestLog, redacted)
	f.mu.Unlock()
	switch r.URL.Path {
	case "/login_sid.lua":
		f.login(w, r)
	case "/webservices/homeautoswitch.lua":
		f.command(w, r, q)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeAHA) login(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "text/xml")
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, f.sessionXML(zeroSID, f.blocked, false))
		return
	}
	_ = r.ParseForm()
	if r.PostForm.Get("logout") == "1" {
		if r.PostForm.Get("sid") == f.validSID {
			f.validSID = ""
			f.logouts++
		}
		_, _ = io.WriteString(w, f.sessionXML(zeroSID, 0, false))
		return
	}
	if r.PostForm.Get("response") != f.wantResponse || r.PostForm.Get("username") != f.user {
		_, _ = io.WriteString(w, f.sessionXML(zeroSID, 0, false))
		return
	}
	sid := f.sids[f.logins%len(f.sids)]
	f.logins++
	f.validSID = sid
	_, _ = io.WriteString(w, f.sessionXML(sid, 0, true))
}

func (f *fakeAHA) command(w http.ResponseWriter, r *http.Request, q url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forbidAll || q.Get("sid") == "" || q.Get("sid") != f.validSID {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "Forbidden")
		return
	}
	if f.expireNext {
		f.expireNext = false
		f.validSID = ""
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "Forbidden")
		return
	}
	cmd, ain := q.Get("switchcmd"), q.Get("ain")
	var params []string
	for k, v := range q {
		if k != "switchcmd" && k != "ain" && k != "sid" {
			params = append(params, k+"="+strings.Join(v, ","))
		}
	}
	sort.Strings(params)
	f.cmds = append(f.cmds, strings.TrimSpace(cmd+" ain="+ain+" "+strings.Join(params, " ")))
	if cmd == "getdevicelistinfos" {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, f.listXML)
		return
	}
	_, _ = io.WriteString(w, "1")
}

func (f *fakeAHA) cmdLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmds...)
}

func (f *fakeAHA) setList(xml string) { f.mu.Lock(); f.listXML = xml; f.mu.Unlock() }

func (f *fakeAHA) counts() (logins, logouts int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logins, f.logouts
}
