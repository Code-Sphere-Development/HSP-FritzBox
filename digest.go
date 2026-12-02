package main

import (
	"crypto/md5" //nolint:gosec // HTTP digest authentication of the FRITZ!Box is defined with MD5
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// digestAuth answers the HTTP digest challenge (RFC 2617, MD5) of the TR-064
// service. The nonce is kept between requests, so only the first request and
// one after a stale nonce see a 401. Nothing of it (nonce, response, user
// name, password) is ever logged or put into an error.
type digestAuth struct {
	user, pass string

	mu   sync.Mutex
	ch   *digestChallenge
	nc   uint32
	rand io.Reader // seam: crypto/rand
}

type digestChallenge struct {
	realm, nonce, opaque string
	qopAuth              bool
	sess                 bool // algorithm MD5-sess
}

var errDigestAlgorithm = errors.New("the FRITZ!Box asks for an unsupported digest algorithm")

func newDigestAuth(user, pass string) *digestAuth {
	return &digestAuth{user: user, pass: pass, rand: rand.Reader}
}

// learn takes the challenge from WWW-Authenticate headers. It reports whether
// there was a usable digest challenge.
func (d *digestAuth) learn(headers []string) (bool, error) {
	for _, h := range headers {
		if len(h) < 7 || !strings.EqualFold(h[:7], "digest ") {
			continue
		}
		p := parseAuthParams(h[7:])
		ch := &digestChallenge{realm: p["realm"], nonce: p["nonce"], opaque: p["opaque"]}
		if ch.nonce == "" {
			continue
		}
		switch strings.ToLower(p["algorithm"]) {
		case "", "md5":
		case "md5-sess":
			ch.sess = true
		default:
			return false, errDigestAlgorithm
		}
		for _, q := range strings.Split(p["qop"], ",") {
			if strings.EqualFold(strings.TrimSpace(q), "auth") {
				ch.qopAuth = true
			}
		}
		d.mu.Lock()
		d.ch, d.nc = ch, 0
		d.mu.Unlock()
		return true, nil
	}
	return false, nil
}

// authorize returns the Authorization header for a request, or "" while no
// challenge is known.
func (d *digestAuth) authorize(method, uri string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ch := d.ch
	if ch == nil {
		return "", nil
	}
	d.nc++
	nc := fmt.Sprintf("%08x", d.nc)
	cn := make([]byte, 8)
	if _, err := io.ReadFull(d.rand, cn); err != nil {
		return "", err
	}
	cnonce := hex.EncodeToString(cn)
	qop := ""
	if ch.qopAuth {
		qop = "auth"
	}
	resp := digestResponse(d.user, ch.realm, d.pass, method, uri, ch.nonce, nc, cnonce, qop, ch.sess)
	var b strings.Builder
	fmt.Fprintf(&b, `Digest username=%s, realm=%s, nonce=%s, uri=%s, response="%s"`,
		quote(d.user), quote(ch.realm), quote(ch.nonce), quote(uri), resp)
	if ch.sess {
		b.WriteString(", algorithm=MD5-sess")
	}
	if ch.qopAuth {
		fmt.Fprintf(&b, `, qop=auth, nc=%s, cnonce="%s"`, nc, cnonce)
	}
	if ch.opaque != "" {
		fmt.Fprintf(&b, ", opaque=%s", quote(ch.opaque))
	}
	return b.String(), nil
}

// digestResponse computes the response of RFC 2617 (algorithm MD5 or
// MD5-sess); qop is "auth" or "" (the old form without nc and cnonce).
func digestResponse(user, realm, pass, method, uri, nonce, nc, cnonce, qop string, sess bool) string {
	ha1 := md5hex(user + ":" + realm + ":" + pass)
	if sess {
		ha1 = md5hex(ha1 + ":" + nonce + ":" + cnonce)
	}
	ha2 := md5hex(method + ":" + uri)
	if qop == "auth" {
		return md5hex(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":auth:" + ha2)
	}
	return md5hex(ha1 + ":" + nonce + ":" + ha2)
}

func md5hex(s string) string {
	sum := md5.Sum([]byte(s)) //nolint:gosec
	return hex.EncodeToString(sum[:])
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "").Replace(s) + `"`
}

// parseAuthParams reads key=value pairs of an authentication header; values
// are tokens or quoted strings (with backslash escapes).
func parseAuthParams(s string) map[string]string {
	out := map[string]string{}
	for {
		s = strings.TrimLeft(s, " \t,")
		eq := strings.IndexByte(s, '=')
		if eq <= 0 {
			return out
		}
		key := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = strings.TrimLeft(s[eq+1:], " \t")
		var val string
		if strings.HasPrefix(s, `"`) {
			var b strings.Builder
			i := 1
			for ; i < len(s); i++ {
				if s[i] == '\\' && i+1 < len(s) {
					i++
					b.WriteByte(s[i])
					continue
				}
				if s[i] == '"' {
					break
				}
				b.WriteByte(s[i])
			}
			val = b.String()
			if i < len(s) {
				i++
			}
			s = s[i:]
		} else {
			end := strings.IndexAny(s, ", \t")
			if end < 0 {
				end = len(s)
			}
			val, s = s[:end], s[end:]
		}
		out[key] = val
	}
}
