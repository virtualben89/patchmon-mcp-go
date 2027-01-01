// Package patchmon is a small client for PatchMon's scoped Integration API
// (/api/v1/api, HTTP Basic auth with an API token key and secret).
package patchmon

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
)

const (
	apiPrefix       = "/api/v1/api"
	defaultMaxBytes = 32 << 20
	getAttempts     = 3
)

// Options configures a Client.
type Options struct {
	BaseURL            string
	TokenKey           string
	TokenSecret        string
	Timeout            time.Duration
	Backoff            time.Duration // first retry delay, doubled per retry
	CAFile             string
	InsecureSkipVerify bool
	UserAgent          string
}

// Client talks to one PatchMon instance.
type Client struct {
	base      string
	key       string
	secret    string
	userAgent string
	backoff   time.Duration
	maxBytes  int64
	http      *http.Client
}

// New builds a client. It does not contact PatchMon.
func New(o Options) (*Client, error) {
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	if o.Backoff <= 0 {
		o.Backoff = 300 * time.Millisecond
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: o.InsecureSkipVerify, // #nosec G402 -- explicit operator opt-in
	}
	if o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile) // #nosec G304 -- operator-supplied path
		if err != nil {
			return nil, fmt.Errorf("reading PATCHMON_CA_FILE: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("PATCHMON_CA_FILE contains no PEM certificate")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	return &Client{
		base: strings.TrimRight(o.BaseURL, "/") + apiPrefix, key: o.TokenKey, secret: o.TokenSecret,
		userAgent: o.UserAgent, backoff: o.Backoff, maxBytes: defaultMaxBytes,
		http: &http.Client{
			Transport: tr,
			Timeout:   o.Timeout,
			// Redirects are never followed, so credentials cannot leave the configured origin.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// APIError is an error answer of PatchMon.
type APIError struct {
	Status  int
	Message string
	Hint    string
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("PatchMon answered HTTP %d", e.Status)
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.Hint != "" {
		s += ". " + e.Hint
	}
	return s
}

// ambiguousError marks a write whose outcome is unknown.
type ambiguousError struct{ err error }

func (e *ambiguousError) Error() string { return e.err.Error() }
func (e *ambiguousError) Unwrap() error { return e.err }

// IsAmbiguous reports whether a failed write may have been applied.
func IsAmbiguous(err error) bool {
	var a *ambiguousError
	return errors.As(err, &a)
}

// Get fetches path (relative to the API prefix) and decodes the JSON answer.
// Rate limits, gateway errors and transport errors are retried.
func (c *Client) Get(ctx context.Context, path string, q url.Values, out any) error {
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	delay := c.backoff
	for attempt := 1; ; attempt++ {
		retry, err := c.do(ctx, http.MethodGet, path, out)
		if err == nil || !retry || attempt == getAttempts || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay *= 2
	}
}

// Delete sends one DELETE and never retries it. Errors after which the object
// may be gone satisfy IsAmbiguous.
func (c *Client) Delete(ctx context.Context, path string, out any) error {
	_, err := c.do(ctx, http.MethodDelete, path, out)
	if err == nil {
		return nil
	}
	var api *APIError
	if errors.As(err, &api) && api.Status < 500 {
		return err
	}
	return &ambiguousError{err}
}

// Ready checks URL, credentials and the host:get scope with a query that
// matches no host, so it stays cheap on large instances.
func (c *Client) Ready(ctx context.Context) error {
	var out struct {
		Hosts []json.RawMessage `json:"hosts"`
	}
	return c.Get(ctx, "/hosts", url.Values{"hostgroup": {"00000000-0000-4000-8000-000000000000"}}, &out)
}

func (c *Client) do(ctx context.Context, method, path string, out any) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	if err != nil {
		return false, errors.New("building the PatchMon request failed")
	}
	req.SetBasicAuth(c.key, c.secret)
	req.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return true, transportError(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		switch resp.StatusCode {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			retry = true
		}
		return retry, newAPIError(method, resp.StatusCode, body)
	}
	if err != nil {
		return true, transportError(err)
	}
	if int64(len(body)) > c.maxBytes {
		return false, fmt.Errorf("PatchMon's answer is larger than %d bytes", c.maxBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return false, errors.New("PatchMon's answer is not the expected JSON (does PATCHMON_URL point to the PatchMon server?)")
	}
	return false, nil
}

// transportError drops the URL that net/http puts into its errors.
func transportError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return errors.New("PatchMon did not answer in time (PATCHMON_TIMEOUT)")
		}
		err = ue.Err
	}
	return fmt.Errorf("PatchMon is not reachable: %w", err)
}

func newAPIError(method string, status int, body []byte) *APIError {
	var b struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &b) // non-JSON bodies (proxy pages) are never shown
	e := &APIError{Status: status, Message: clean(b.Error)}
	if m := clean(b.Message); m != "" {
		if e.Message != "" {
			e.Message += ": "
		}
		e.Message += m
	}
	switch {
	case status >= 300 && status < 400:
		e.Hint = "The redirect was not followed; set PATCHMON_URL to the final address (usually https)"
	case status == http.StatusUnauthorized:
		e.Hint = "Check PATCHMON_TOKEN_KEY and PATCHMON_TOKEN_SECRET: the token must be of type API, active and not expired"
	case status == http.StatusForbidden && strings.Contains(b.Error, "IP address"):
		e.Hint = "Add the address of this MCP server to the IP allowlist of the API token in PatchMon"
	case status == http.StatusForbidden:
		scope := "host:get"
		if method == http.MethodDelete {
			scope = "host:delete"
		}
		e.Hint = "The API token needs the scope " + scope
	}
	return e
}

// clean makes an upstream message safe to embed in one line.
func clean(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}
