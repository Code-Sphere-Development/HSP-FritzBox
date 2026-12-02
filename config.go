package main

import (
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"regexp"
	"strings"
	"time"
)

// config is the plugin configuration (plugin/schema.json), with defaults
// applied.
type config struct {
	Host      string // host name or IP, without scheme, port or path
	Username  string // empty: the box is protected by a password only
	Password  string
	UseTLS    bool
	VerifyTLS bool
	Poll      int // seconds
	Presence  bool
	// Tracked are the presence entries, normalized and without duplicates.
	Tracked      []trackEntry
	ConsiderHome int // seconds
	Smarthome    bool
}

const (
	defaultHost         = "fritz.box"
	defaultPollSeconds  = 30
	minPollSeconds      = 10
	maxPollSeconds      = 3600
	defaultConsiderHome = 180
	maxConsiderHome     = 3600
	maxTracked          = 50
	maxEntryLength      = 63
)

var hostNameRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// trackEntry is one presence entry: a MAC address (upper case, colons) or a
// host name as the box knows it.
type trackEntry struct {
	MAC  string // set for a MAC address entry
	Name string // set for a host name entry
}

// key is the stable key of an entry (device ID part and duplicate check).
func (e trackEntry) key() string {
	if e.MAC != "" {
		return strings.ToLower(strings.ReplaceAll(e.MAC, ":", ""))
	}
	return "name-" + strings.ToLower(e.Name)
}

// parseConfig validates the configuration. The errors never contain the
// password.
func parseConfig(raw json.RawMessage) (config, error) {
	var in struct {
		Host      string          `json:"host"`
		Username  string          `json:"username"`
		Password  string          `json:"password"`
		UseTLS    bool            `json:"use_tls"`
		VerifyTLS bool            `json:"verify_tls"`
		Poll      *int            `json:"poll_seconds"`
		Presence  *bool           `json:"presence"`
		Devices   json.RawMessage `json:"presence_devices"`
		Consider  *int            `json:"consider_home_seconds"`
		Smarthome *bool           `json:"smarthome"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return config{}, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	c := config{
		Host: strings.TrimSpace(in.Host), Username: strings.TrimSpace(in.Username), Password: in.Password,
		UseTLS: in.UseTLS, VerifyTLS: in.VerifyTLS,
		Poll: defaultPollSeconds, Presence: true, ConsiderHome: defaultConsiderHome, Smarthome: true,
	}
	if c.Host == "" {
		c.Host = defaultHost
	}
	host, err := normalizeHost(c.Host)
	if err != nil {
		return config{}, err
	}
	c.Host = host
	if c.Password == "" {
		return config{}, errors.New("configuration: password is required")
	}
	if strings.ContainsAny(c.Username, "\r\n\x00") {
		return config{}, errors.New("configuration: username contains invalid characters")
	}
	if p := in.Poll; p != nil {
		if *p < minPollSeconds || *p > maxPollSeconds {
			return config{}, errors.New("configuration: poll_seconds must be between 10 and 3600")
		}
		c.Poll = *p
	}
	if in.Presence != nil {
		c.Presence = *in.Presence
	}
	if in.Smarthome != nil {
		c.Smarthome = *in.Smarthome
	}
	if v := in.Consider; v != nil {
		if *v < 0 || *v > maxConsiderHome {
			return config{}, errors.New("configuration: consider_home_seconds must be between 0 and 3600")
		}
		c.ConsiderHome = *v
	}
	if c.Tracked, err = parseTracked(in.Devices); err != nil {
		return config{}, err
	}
	return c, nil
}

// normalizeHost accepts a host name or an IP address and nothing else: no
// scheme, port, path, query or credentials (they would end up in the URLs the
// plugin builds, and a redirect-free client must never be pointed elsewhere
// by accident).
func normalizeHost(h string) (string, error) {
	if ip := net.ParseIP(h); ip != nil && !strings.Contains(h, "%") {
		return ip.String(), nil
	}
	if len(h) > 253 || !hostNameRE.MatchString(h) {
		return "", errors.New("configuration: host must be a host name or IP address (no scheme, port or path)")
	}
	return h, nil
}

// parseTracked reads presence_devices: a list of strings or one text with
// entries separated by commas, semicolons or line breaks.
func parseTracked(raw json.RawMessage) ([]trackEntry, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var items []string
	var list []string
	var text string
	switch {
	case json.Unmarshal(raw, &list) == nil:
		items = list
	case json.Unmarshal(raw, &text) == nil:
		items = []string{text}
	default:
		return nil, errors.New("configuration: presence_devices must be a list of texts")
	}
	var out []trackEntry
	seen := map[string]bool{}
	for _, item := range items {
		for _, part := range strings.FieldsFunc(item, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			e, err := parseTrackEntry(part)
			if err != nil {
				return nil, err
			}
			if seen[e.key()] {
				continue
			}
			seen[e.key()] = true
			out = append(out, e)
		}
	}
	if len(out) > maxTracked {
		return nil, errors.New("configuration: presence_devices takes at most 50 entries")
	}
	return out, nil
}

func parseTrackEntry(s string) (trackEntry, error) {
	if mac, ok := normalizeMAC(s); ok {
		return trackEntry{MAC: mac}, nil
	}
	if len(s) > maxEntryLength || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return trackEntry{}, errors.New("configuration: presence_devices holds an entry that is neither a MAC address nor a usable host name")
	}
	return trackEntry{Name: s}, nil
}

// normalizeMAC returns the MAC address in upper case with colons if s is one
// ("aa:bb:cc:dd:ee:ff", "AA-BB-CC-DD-EE-FF" or "aabbccddeeff").
func normalizeMAC(s string) (string, bool) {
	compact := s
	if strings.ContainsAny(s, ":-") {
		sep := ":"
		if strings.Contains(s, "-") {
			sep = "-"
		}
		parts := strings.Split(s, sep)
		if len(parts) != 6 {
			return "", false
		}
		for _, p := range parts {
			if len(p) != 2 {
				return "", false
			}
		}
		compact = strings.Join(parts, "")
	}
	if len(compact) != 12 {
		return "", false
	}
	for _, r := range compact {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return "", false
		}
	}
	compact = strings.ToUpper(compact)
	var b strings.Builder
	for i := 0; i < 12; i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(compact[i : i+2])
	}
	return b.String(), true
}

func (c config) pollEvery() time.Duration { return time.Duration(c.Poll) * time.Second }

func (c config) considerHome() time.Duration { return time.Duration(c.ConsiderHome) * time.Second }

func (c config) equal(o config) bool { return reflect.DeepEqual(c, o) }
