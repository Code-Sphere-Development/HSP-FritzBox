// Command plugin-fritzbox brings an AVM FRITZ!Box into HomeSphere: router
// status and traffic, presence of chosen LAN/WLAN devices, the WLAN switches
// and the FRITZ!Smart Home (DECT) devices connected to the box (see
// plugin/plugin.yaml).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	tr064PortHTTP  = "49000"
	tr064PortHTTPS = "49443"
	// stopWait bounds how long a restart or the shutdown waits for the old
	// polling loop (which ends its Smart Home session).
	stopWait = 4 * time.Second
	// settleDelay: a second refresh after a command, for changes the box
	// applies with a delay (WLAN).
	settleDelay = 3 * time.Second
)

type handler struct {
	mu         sync.Mutex
	out        sink
	ctx        context.Context
	cfg        config
	configured bool
	sess       *session
	stop       context.CancelFunc // of the polling loop
	done       chan struct{}      // closed when the polling loop has ended
	refresh    chan struct{}      // asks the loop to poll now
	locale     string             // system language from Welcome ("" means German)
	health     health

	// Seams (zero values select the real ones).
	urlTR, urlAHA string // base URLs instead of the ones built from the host
	pollEvery     time.Duration
	manual        bool // no polling loop: tests call round themselves
	settle        *time.Duration
	now           func() time.Time
	client        func(verify bool) *httpClient
}

func main() {
	h := &handler{}
	pluginsdk.Run("fritzbox", h)
	h.waitStopped(stopWait)
}

func (h *handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once: the first poll happens in the background, so the
// plugin is Ready even while the box is unreachable. Without a valid
// configuration nothing is called.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	h.mu.Unlock()
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "FRITZ!Box plugin not configured: %v", err)
		return nil
	}
	h.begin(cfg)
	return nil
}

// bases returns the base URLs of TR-064 and the AHA interface.
func (h *handler) bases(cfg config) (tr, aha string) {
	host := cfg.Host
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		host = "[" + host + "]"
	}
	scheme, port := "http", tr064PortHTTP
	if cfg.UseTLS {
		scheme, port = "https", tr064PortHTTPS
	}
	tr = (&url.URL{Scheme: scheme, Host: host + ":" + port}).String()
	aha = (&url.URL{Scheme: scheme, Host: host}).String()
	if h.urlTR != "" {
		tr = h.urlTR
	}
	if h.urlAHA != "" {
		aha = h.urlAHA
	}
	return tr, aha
}

func (h *handler) httpFor(cfg config) *httpClient {
	if h.client != nil {
		return h.client(cfg.VerifyTLS)
	}
	return &httpClient{c: newHTTPClient(cfg.VerifyTLS)}
}

// begin (re)starts polling with new clients.
func (h *handler) begin(cfg config) {
	h.stopLoop()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg, h.configured = cfg, true
	h.health.reset()
	trBase, ahaBase := h.bases(cfg)
	hc := h.httpFor(cfg)
	user := cfg.Username
	trUser := user
	if trUser == "" {
		trUser = "admin" // fallback for a box with password-only login; with a user-based login this is rejected, which the config hint and the status tell
	}
	var ahaClient *aha
	if cfg.Smarthome {
		ahaClient = newAHA(ahaBase, hc, user, cfg.Password)
	}
	s := newSession(cfg, h.out, newTR64(trBase, hc, trUser, cfg.Password), ahaClient, h.locale, h.clock)
	// Devices of the previous configuration: the new session removes what
	// the new configuration no longer has.
	if old := h.sess; old != nil {
		old.mu.Lock()
		for id := range old.devices {
			s.devices[id] = &devRec{}
		}
		old.mu.Unlock()
	}
	h.sess = s
	s.publishRouter()
	s.publishPresence()
	s.retireSmartHome()
	h.refresh = make(chan struct{}, 1)
	if h.manual {
		return
	}
	rctx, cancel := context.WithCancel(h.ctx)
	h.stop = cancel
	h.done = make(chan struct{})
	every := h.pollEvery
	if every == 0 {
		every = cfg.pollEvery()
	}
	go h.run(rctx, s, h.refresh, every, h.done)
}

// stopLoop ends the polling loop and waits briefly for it to finish.
func (h *handler) stopLoop() {
	h.mu.Lock()
	stop, done := h.stop, h.done
	h.stop, h.done = nil, nil
	h.mu.Unlock()
	if stop != nil {
		stop()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(stopWait):
		}
	}
}

// waitStopped waits for the polling loop to end (at shutdown), at most d.
func (h *handler) waitStopped(d time.Duration) {
	h.mu.Lock()
	done := h.done
	h.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(d):
	}
}

// unconfigure stops polling; everything becomes unavailable.
func (h *handler) unconfigure() {
	h.stopLoop()
	h.mu.Lock()
	s := h.sess
	h.configured = false
	h.health.reset()
	h.mu.Unlock()
	if s != nil {
		s.markAllUnavailable("not_configured")
		s.close()
	}
}

// ConfigChanged applies a new configuration: polling restarts with new
// clients (and so new credentials).
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		h.unconfigure()
		return err
	}
	h.mu.Lock()
	same := h.configured && h.cfg.equal(cfg)
	h.mu.Unlock()
	if !same {
		h.begin(cfg)
	}
	return nil
}

// commandError gives the core a code for a failed command. The texts hold no
// credentials and no response body.
func commandError(err error) error {
	var pe *pluginsdk.Error
	var se *statusError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &pe):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return pluginsdk.Errorf("timeout", "the FRITZ!Box did not answer in time")
	case errors.Is(err, context.Canceled):
		return pluginsdk.Errorf("canceled", "request canceled")
	case errors.Is(err, errAuth):
		return pluginsdk.Errorf("auth_failed", "%v", err)
	case errors.Is(err, errNoPermission):
		return pluginsdk.Errorf("no_permission", "%v", err)
	case errors.Is(err, errUnsupported):
		return pluginsdk.Errorf("unsupported", "%v", err)
	case errors.As(err, &se) && se.code >= 400 && se.code < 500:
		return pluginsdk.Errorf("rejected", "%v", err)
	}
	return pluginsdk.Errorf("unavailable", "%v", err)
}

// Command runs a command of a capability and asks for a refresh right after.
func (h *handler) Command(ctx context.Context, extCapID, name string, args map[string]any) error {
	h.mu.Lock()
	s, configured := h.sess, h.configured
	h.mu.Unlock()
	if s == nil || !configured {
		return pluginsdk.ErrUnavailable
	}
	fn := s.route(extCapID)
	if fn == nil {
		return pluginsdk.Errorf("invalid_args", "capability %q takes no commands", extCapID)
	}
	err := fn(ctx, name, args)
	if err == nil {
		h.requestRefresh()
		h.settleRefresh()
	}
	return commandError(err)
}

// settleRefresh asks for one more refresh a moment later: some changes (WLAN)
// show up in the box's answer with a delay.
func (h *handler) settleRefresh() {
	d := settleDelay
	if h.settle != nil {
		d = *h.settle
	}
	if d <= 0 {
		return
	}
	time.AfterFunc(d, func() { h.requestRefresh() })
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the FRITZ!Box plugin has no snapshots")
}
