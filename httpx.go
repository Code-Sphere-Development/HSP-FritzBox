package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// requestTimeout bounds every call, on top of the deadline of its context.
	requestTimeout = 15 * time.Second
	// maxResponse caps what is read of an answer.
	maxResponse = 4 << 20
)

var (
	// errAuth: the credentials were rejected.
	errAuth = errors.New("authentication failed: wrong user name or password")
	// errNoPermission: the user is known but lacks a right.
	errNoPermission = errors.New("the FRITZ!Box user lacks a required right (needs \"FRITZ!Box Einstellungen\" and \"Smart Home\")")
	// errInvalidReply: the answer is not what the interface promises.
	errInvalidReply = errors.New("invalid reply from the FRITZ!Box")
	errTooLarge     = errors.New("reply from the FRITZ!Box is larger than 4 MiB")
	// errRedirect: a redirect would carry the credentials on to wherever it points.
	errRedirect = errors.New("the FRITZ!Box answered with a redirect, which is not followed (check the host and the TLS setting)")
	// errUnsupported: the box does not offer the action or service.
	errUnsupported = errors.New("not supported by this FRITZ!Box")
)

// statusError is an unexpected HTTP status. It carries the number only: a
// response body can hold anything and is never kept.
type statusError struct{ code int }

func (e *statusError) Error() string {
	return "the FRITZ!Box answered with HTTP " + strconv.Itoa(e.code)
}

// blockedError: the box blocks further logins for a while.
type blockedError struct{ seconds int }

// newBlockedError clamps the block time the box reports (untrusted input) to
// 0..authBackoffMax, so a reply can never suspend polling for longer.
func newBlockedError(seconds int) *blockedError {
	return &blockedError{min(max(seconds, 0), int(authBackoffMax/time.Second))}
}

// Is makes a blocked login count as an authentication failure everywhere
// (availability reason auth_failed, immediate unavailability).
func (e *blockedError) Is(target error) bool { return target == errAuth }

func (e *blockedError) Error() string {
	return "login blocked by the FRITZ!Box for " + strconv.Itoa(e.seconds) + " s after failed attempts"
}

// soapError is a SOAP fault (UPnPError) of TR-064.
type soapError struct {
	code int
	desc string
}

func (e *soapError) Error() string {
	if e.desc == "" {
		return "TR-064 error " + strconv.Itoa(e.code)
	}
	return "TR-064 error " + strconv.Itoa(e.code) + " (" + e.desc + ")"
}

// cleanText shortens text from the box for an error message and drops
// control characters.
func cleanText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > limit {
		s = s[:limit]
	}
	return s
}

// newHTTPClient builds the client for one box. It never follows a redirect
// and ignores proxy settings of the environment: the box is on the local
// network and credentials must not take a detour. verify only matters with
// TLS; a FRITZ!Box answers with its own certificate by default.
func newHTTPClient(verify bool) *http.Client {
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: requestTimeout,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       60 * time.Second,
		// The box's own certificate is self-signed unless the user installed
		// one; verification is an opt-in (verify_tls).
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: !verify}, //nolint:gosec
	}
	return &http.Client{
		Timeout:   requestTimeout,
		Transport: tr,
		// A redirect would send the credentials on to wherever it points.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// httpClient wraps the transport with the size limit and error hygiene.
type httpClient struct {
	c   *http.Client
	max int64 // 0 selects maxResponse
}

// reply is a received answer.
type reply struct {
	status int
	header http.Header
	body   []byte
}

// do sends the request and reads at most the limit of the answer. The error
// of the transport is reduced to its cause (the *url.Error repeats the URL).
func (h *httpClient) do(req *http.Request) (reply, error) {
	resp, err := h.c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return reply{}, err
		}
		return reply{}, fmt.Errorf("request to the FRITZ!Box failed: %w", err)
	}
	defer resp.Body.Close()
	limit := h.max
	if limit == 0 {
		limit = maxResponse
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return reply{}, err
		}
		return reply{}, fmt.Errorf("reading the reply from the FRITZ!Box failed: %w", err)
	}
	if int64(len(data)) > limit {
		return reply{}, errTooLarge
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return reply{}, errRedirect
	}
	return reply{status: resp.StatusCode, header: resp.Header, body: data}, nil
}
