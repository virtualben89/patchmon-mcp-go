package patchmon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newClient(t *testing.T, h http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	c, err := New(Options{BaseURL: ts.URL, TokenKey: "key", TokenSecret: "s3cr3t-value", Timeout: 5 * time.Second, Backoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c, ts
}

func TestGetSendsBasicAuthToTheScopedAPIPath(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		if u != "key" || p != "s3cr3t-value" || r.URL.Path != "/api/v1/api/hosts" || r.URL.Query().Get("include") != "stats" {
			t.Errorf("bad request %s %s", r.URL, u)
		}
		_, _ = io.WriteString(w, `{"n":9007199254740993}`)
	})
	var out map[string]any
	if err := c.Get(context.Background(), "/hosts", url.Values{"include": {"stats"}}, &out); err != nil {
		t.Fatal(err)
	}
	if got := out["n"]; got == nil || got.(interface{ String() string }).String() != "9007199254740993" {
		t.Errorf("number not kept exact: %v", got)
	}
}

func TestErrorHints(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
		want string
	}{
		{401, `{"error":"API key has expired"}`, "PATCHMON_TOKEN_KEY"},
		{403, `{"error":"IP address not allowed"}`, "allowlist"},
		{403, `{"error":"Access denied","message":"This API key does not have permission to get host"}`, "host:get"},
		{404, `{"error":"Host not found"}`, "Host not found"},
		{302, ``, "redirect"},
		{500, `<html>s3cr3t</html>`, "HTTP 500"},
	} {
		c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.code)
			_, _ = io.WriteString(w, tc.body)
		})
		err := c.Get(context.Background(), "/hosts", nil, &map[string]any{})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%d: %v, want %q", tc.code, err, tc.want)
		} else if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "<html>") {
			t.Errorf("%d leaks body or secret: %v", tc.code, err)
		}
	}
}

func TestRedirectNeverCarriesCredentials(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer other.Close()
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	if err := c.Get(context.Background(), "/hosts", nil, &map[string]any{}); err == nil {
		t.Fatal("redirect must be an error")
	}
	if hits.Load() != 0 {
		t.Fatal("redirect was followed")
	}
}

func TestResponseSizeCap(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"x":"`+strings.Repeat("a", 2000)+`"}`)
	})
	c.maxBytes = 1000
	err := c.Get(context.Background(), "/hosts", nil, &map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("want size error, got %v", err)
	}
}

func TestGetRetriesGatewayErrorsButDeleteNever(t *testing.T) {
	var n atomic.Int32
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 3 {
			w.WriteHeader(502)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	})
	if err := c.Get(context.Background(), "/hosts", nil, &map[string]any{}); err != nil || n.Load() != 3 {
		t.Fatalf("GET: %v after %d", err, n.Load())
	}
	for _, code := range []int{429, 502} {
		var calls atomic.Int32
		c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(code) })
		err := c.Delete(context.Background(), "/hosts/x", &map[string]any{})
		if err == nil || calls.Load() != 1 {
			t.Fatalf("DELETE %d: %v after %d calls", code, err, calls.Load())
		}
		if got := IsAmbiguous(err); got != (code >= 500) {
			t.Errorf("DELETE %d ambiguous=%v", code, got)
		}
	}
}

func TestTransportErrorIsAmbiguousAndHasNoURL(t *testing.T) {
	c, ts := newClient(t, func(http.ResponseWriter, *http.Request) {})
	ts.Close()
	err := c.Delete(context.Background(), "/hosts/x", &map[string]any{})
	if err == nil || !IsAmbiguous(err) || strings.Contains(err.Error(), "http://") {
		t.Fatalf("got %v", err)
	}
}

func TestUnreadableSuccessAnswerToDeleteIsAmbiguous(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") })
	if err := c.Delete(context.Background(), "/hosts/x", &map[string]any{}); !IsAmbiguous(err) {
		t.Fatalf("got %v", err)
	}
}
