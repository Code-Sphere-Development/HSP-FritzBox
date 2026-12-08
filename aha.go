package main

import (
	"context"
	"crypto/md5" //nolint:gosec // the legacy login of the FRITZ!Box is defined with MD5
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
)

const (
	loginPath  = "/login_sid.lua"
	switchPath = "/webservices/homeautoswitch.lua"
	zeroSID    = "0000000000000000"
	// maxPBKDF2Iterations bounds the work a challenge may demand (the boxes
	// use 10000 and 2000).
	maxPBKDF2Iterations = 1_000_000
)

// aha is the client of the AHA-HTTP interface (FRITZ!Smart Home). It logs in
// through login_sid.lua (PBKDF2 challenge-response, MD5 for old firmware) and
// reuses the session ID until the box rejects it. The session ID, like the
// password, never appears in a log line, an error or a published value.
type aha struct {
	base       string // http(s)://host, without trailing slash
	hc         *httpClient
	user, pass string

	mu  sync.Mutex // serializes login and guards sid
	sid string
}

func newAHA(base string, hc *httpClient, user, pass string) *aha {
	return &aha{base: base, hc: hc, user: user, pass: pass}
}

// sessionInfo is the XML answer of login_sid.lua.
type sessionInfo struct {
	SID       string `xml:"SID"`
	Challenge string `xml:"Challenge"`
	BlockTime int    `xml:"BlockTime"`
	Rights    struct {
		Names  []string `xml:"Name"`
		Access []string `xml:"Access"`
	} `xml:"Rights"`
}

// homeAuto reports whether the session may use Smart Home. A box that lists
// no rights at all (very old firmware) is given the benefit of the doubt.
func (s sessionInfo) homeAuto() bool {
	if len(s.Rights.Names) == 0 {
		return true
	}
	for i, n := range s.Rights.Names {
		if n == "HomeAuto" && i < len(s.Rights.Access) {
			a, _ := strconv.Atoi(strings.TrimSpace(s.Rights.Access[i]))
			return a >= 1
		}
	}
	return false
}

func parseSessionInfo(data []byte) (sessionInfo, error) {
	var s sessionInfo
	if err := xml.Unmarshal(data, &s); err != nil {
		return sessionInfo{}, errInvalidReply
	}
	s.SID, s.Challenge = strings.TrimSpace(s.SID), strings.TrimSpace(s.Challenge)
	return s, nil
}

// loginResponse answers a challenge: PBKDF2 for "2$..." challenges, the
// legacy MD5 form otherwise.
func loginResponse(challenge, password string) (string, error) {
	if strings.HasPrefix(challenge, "2$") {
		return pbkdf2Response(challenge, password)
	}
	return md5Response(challenge, password), nil
}

// pbkdf2Response solves "2$<iter1>$<salt1>$<iter2>$<salt2>":
// hash1 = PBKDF2-HMAC-SHA256(password, salt1, iter1);
// response = salt2 + "$" + hex(PBKDF2-HMAC-SHA256(hash1, salt2, iter2)).
func pbkdf2Response(challenge, password string) (string, error) {
	parts := strings.Split(challenge, "$")
	if len(parts) != 5 {
		return "", errInvalidReply
	}
	iter1, err1 := strconv.Atoi(parts[1])
	iter2, err2 := strconv.Atoi(parts[3])
	salt1, err3 := hex.DecodeString(parts[2])
	salt2, err4 := hex.DecodeString(parts[4])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil ||
		iter1 < 1 || iter2 < 1 || iter1 > maxPBKDF2Iterations || iter2 > maxPBKDF2Iterations {
		return "", errInvalidReply
	}
	hash1, err := pbkdf2.Key(sha256.New, password, salt1, iter1, sha256.Size)
	if err != nil {
		return "", errInvalidReply
	}
	hash2, err := pbkdf2.Key(sha256.New, string(hash1), salt2, iter2, sha256.Size)
	if err != nil {
		return "", errInvalidReply
	}
	return parts[4] + "$" + hex.EncodeToString(hash2), nil
}

// md5Response is the legacy response challenge + "-" + MD5 of the UTF-16LE
// encoding of challenge + "-" + password, where every character above U+00FF
// is replaced by ".".
func md5Response(challenge, password string) string {
	var units []uint16
	for _, r := range challenge + "-" + password {
		if r > 255 {
			r = '.'
		}
		units = append(units, utf16.Encode([]rune{r})...)
	}
	buf := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[2*i:], u)
	}
	sum := md5.Sum(buf) //nolint:gosec
	return challenge + "-" + hex.EncodeToString(sum[:])
}

// login gets a session ID. The caller holds a.mu.
func (a *aha) login(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+loginPath+"?version=2", nil)
	if err != nil {
		return "", errors.New("invalid request URL")
	}
	r, err := a.hc.do(req)
	if err != nil {
		return "", err
	}
	if r.status != http.StatusOK {
		return "", &statusError{r.status}
	}
	info, err := parseSessionInfo(r.body)
	if err != nil {
		return "", err
	}
	if info.SID != "" && info.SID != zeroSID {
		return a.checkRights(info) // the box needs no login (no password configured)
	}
	if info.BlockTime > 0 {
		return "", newBlockedError(info.BlockTime)
	}
	resp, err := loginResponse(info.Challenge, a.pass)
	if err != nil {
		return "", err
	}
	form := url.Values{"username": {a.user}, "response": {resp}}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, a.base+loginPath+"?version=2", strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("invalid request URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r, err = a.hc.do(req); err != nil {
		return "", err
	}
	if r.status != http.StatusOK {
		return "", &statusError{r.status}
	}
	if info, err = parseSessionInfo(r.body); err != nil {
		return "", err
	}
	if info.SID == "" || info.SID == zeroSID {
		if info.BlockTime > 0 {
			return "", newBlockedError(info.BlockTime)
		}
		return "", errAuth
	}
	return a.checkRights(info)
}

func (a *aha) checkRights(info sessionInfo) (string, error) {
	if !info.homeAuto() {
		return "", errNoPermission
	}
	return info.SID, nil
}

// session returns the session ID in use, logging in first if there is none.
func (a *aha) session(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sid != "" {
		return a.sid, nil
	}
	sid, err := a.login(ctx)
	if err != nil {
		return "", err
	}
	a.sid = sid
	return sid, nil
}

// forget drops the session ID if it is still the given one.
func (a *aha) forget(sid string) {
	a.mu.Lock()
	if a.sid == sid {
		a.sid = ""
	}
	a.mu.Unlock()
}

// command runs a switchcmd and returns the (trimmed) text of the answer. The
// box answers 403 for an invalid session ID and for a missing right: the
// first 403 is answered with a new login, a second one is a missing right.
func (a *aha) command(ctx context.Context, cmd, ain string, params url.Values) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		sid, err := a.session(ctx)
		if err != nil {
			return nil, err
		}
		q := url.Values{}
		for k, v := range params {
			q[k] = v
		}
		q.Set("switchcmd", cmd)
		if ain != "" {
			q.Set("ain", ain)
		}
		q.Set("sid", sid)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+switchPath+"?"+q.Encode(), nil)
		if err != nil {
			return nil, errors.New("invalid request URL")
		}
		r, err := a.hc.do(req)
		if err != nil {
			return nil, err
		}
		switch {
		case r.status == http.StatusOK:
			return r.body, nil
		case r.status == http.StatusForbidden || r.status == http.StatusUnauthorized:
			a.forget(sid)
			if attempt > 0 {
				return nil, errNoPermission
			}
		default:
			return nil, &statusError{r.status}
		}
	}
}

// logout ends the session (best effort).
func (a *aha) logout(ctx context.Context) {
	a.mu.Lock()
	sid := a.sid
	a.sid = ""
	a.mu.Unlock()
	if sid == "" {
		return
	}
	form := url.Values{"logout": {"1"}, "sid": {sid}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+loginPath+"?version=2", strings.NewReader(form.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, _ = a.hc.do(req)
}

func (a *aha) setSwitch(ctx context.Context, ain string, on bool) error {
	cmd := "setswitchoff"
	if on {
		cmd = "setswitchon"
	}
	_, err := a.command(ctx, cmd, ain, nil)
	return err
}

func (a *aha) setSimpleOnOff(ctx context.Context, ain string, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	_, err := a.command(ctx, "setsimpleonoff", ain, url.Values{"onoff": {v}})
	return err
}

// setHKRTarget sets the target temperature of a thermostat in the unit of
// the interface: half degrees, 16 (8 °C) to 56 (28 °C), 253 off, 254 on.
func (a *aha) setHKRTarget(ctx context.Context, ain string, param int) error {
	_, err := a.command(ctx, "sethkrtsoll", ain, url.Values{"param": {strconv.Itoa(param)}})
	return err
}

func (a *aha) setLevelPercentage(ctx context.Context, ain string, pct int) error {
	_, err := a.command(ctx, "setlevelpercentage", ain, url.Values{"level": {strconv.Itoa(pct)}})
	return err
}

// ahaDevice is a <device> of getdevicelistinfos. All values stay text: the
// box leaves them empty when unknown, and "inval" or "-9999" mean unknown too.
type ahaDevice struct {
	Identifier string `xml:"identifier,attr"`
	Mask       string `xml:"functionbitmask,attr"`
	Firmware   string `xml:"fwversion,attr"`
	Product    string `xml:"productname,attr"`
	Manuf      string `xml:"manufacturer,attr"`
	Present    string `xml:"present"`
	Name       string `xml:"name"`
	Battery    string `xml:"battery"`
	Switch     *struct {
		State string `xml:"state"`
	} `xml:"switch"`
	Power *struct {
		Power   string `xml:"power"`
		Energy  string `xml:"energy"`
		Voltage string `xml:"voltage"`
	} `xml:"powermeter"`
	Temp *struct {
		Celsius string `xml:"celsius"`
	} `xml:"temperature"`
	Alert *struct {
		State string `xml:"state"`
	} `xml:"alert"`
	Buttons []struct {
		Identifier string `xml:"identifier,attr"`
		Name       string `xml:"name"`
		LastPress  string `xml:"lastpressedtimestamp"`
	} `xml:"button"`
	Humidity *struct {
		Rel string `xml:"rel_humidity"`
	} `xml:"humidity"`
	AVMButton *struct {
		Humidity *struct {
			Rel string `xml:"rel_humidity"`
		} `xml:"humidity"`
	} `xml:"avmbutton"`
	HKR         *ahaHKR `xml:"hkr"`
	SimpleOnOff *struct {
		State string `xml:"state"`
	} `xml:"simpleonoff"`
	Level *struct {
		Percent string `xml:"levelpercentage"`
		Level   string `xml:"level"`
	} `xml:"levelcontrol"`
}

// ahaHKR is the <hkr> node of a thermostat.
type ahaHKR struct {
	Tist       string `xml:"tist"`
	Tsoll      string `xml:"tsoll"`
	Komfort    string `xml:"komfort"`
	Absenk     string `xml:"absenk"`
	Battery    string `xml:"battery"`
	WindowOpen string `xml:"windowopenactiv"`
	WindowAlt  string `xml:"windowopenactive"`
	Boost      string `xml:"boostactive"`
	ErrorCode  string `xml:"errorcode"`
}

// Function bits of functionbitmask.
const (
	fnHANFUN     = 1 << 0
	fnLight      = 1 << 2
	fnAlarm      = 1 << 4
	fnButton     = 1 << 5
	fnHKR        = 1 << 6
	fnEnergy     = 1 << 7
	fnTemp       = 1 << 8
	fnOutlet     = 1 << 9
	fnOnOff      = 1 << 15
	fnLevel      = 1 << 16
	fnHumidity   = 1 << 20
	maxAHADevice = 500 // devices taken from one list
)

func (d ahaDevice) mask() int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(d.Mask), 10, 64)
	return n
}

func (d ahaDevice) has(bit int64) bool { return d.mask()&bit != 0 }

// deviceList reads getdevicelistinfos. Groups are not devices and are left
// out; at most maxAHADevice devices are taken.
func (a *aha) deviceList(ctx context.Context) ([]ahaDevice, error) {
	data, err := a.command(ctx, "getdevicelistinfos", "", nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Devices []ahaDevice `xml:"device"`
	}
	if err := xml.Unmarshal(data, &list); err != nil {
		return nil, errInvalidReply
	}
	devs := list.Devices
	if len(devs) > maxAHADevice {
		devs = devs[:maxAHADevice]
	}
	out := devs[:0]
	for _, d := range devs {
		d.Identifier = strings.TrimSpace(d.Identifier)
		if d.Identifier != "" {
			out = append(out, d)
		}
	}
	return out, nil
}

// ahaNumber reads a number of the interface; ok is false for the empty
// string, "inval" and anything that is not a number.
func ahaNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "inval") {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f != f {
		return 0, false
	}
	return f, true
}

// ahaFlag reads "0"/"1"; ok is false if unknown.
func ahaFlag(s string) (value, ok bool) {
	switch strings.TrimSpace(s) {
	case "1":
		return true, true
	case "0":
		return false, true
	}
	return false, false
}
