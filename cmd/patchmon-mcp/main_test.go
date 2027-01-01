package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/virtualben89/patchmon-mcp-go/internal/config"
	"github.com/virtualben89/patchmon-mcp-go/internal/fakepatchmon"
)

const (
	tokA = "mcp-bearer-token-aaaaaaaaaa"
	tokB = "mcp-bearer-token-bbbbbbbbbb"
)

func start(t *testing.T, mod func(*config.Config)) (*httptest.Server, *fakepatchmon.Server) {
	t.Helper()
	fake := fakepatchmon.New()
	up := httptest.NewServer(fake)
	t.Cleanup(up.Close)
	cfg := &config.Config{Transport: "http", HTTPPath: "/mcp", HTTPEnableSSE: true, HTTPSessionTimeout: time.Minute,
		AuthTokens: []string{tokA, tokB}, URL: up.URL, TokenKey: "ro", TokenSecret: "ro-secret", Timeout: 5 * time.Second, ReadOnly: true}
	if mod != nil {
		mod(cfg)
	}
	client, err := newClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	server, _ := NewServer(client, cfg, log)
	ts := httptest.NewServer(buildHandler(cfg, server, client, log))
	t.Cleanup(ts.Close)
	return ts, fake
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func raw(t *testing.T, method, url string, hdr map[string]string, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") == "text/event-stream" {
		return resp.StatusCode, ""
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func connect(t *testing.T, tr mcp.Transport) {
	t.Helper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(context.Background(), tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_hosts"})
	if err != nil || res.IsError {
		t.Fatal(err, res)
	}
}

func TestBearerOnBothTransports(t *testing.T) {
	ts, _ := start(t, nil)
	for _, p := range []string{"/mcp", "/sse"} {
		for _, hdr := range []map[string]string{nil, {"Authorization": "Bearer wrong-token-0123456789"}} {
			if code, _ := raw(t, "POST", ts.URL+p, hdr, "{}"); code != 401 {
				t.Errorf("%s %v: %d", p, hdr, code)
			}
		}
	}
	hc := &http.Client{Transport: bearer(tokA)}
	connect(t, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc})
	connect(t, &mcp.SSEClientTransport{Endpoint: ts.URL + "/sse", HTTPClient: hc})
}

func TestSessionIsBoundToItsToken(t *testing.T) {
	ts, _ := start(t, nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(tokA)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	code, body := raw(t, "POST", ts.URL+"/mcp", map[string]string{"Authorization": "Bearer " + tokB, "Mcp-Session-Id": cs.ID(),
		"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}, `{"jsonrpc":"2.0","id":9,"method":"tools/list"}`)
	if code != 403 {
		t.Errorf("foreign token on session: %d %s", code, body)
	}
}

func TestNoAuthModeChecksHostHeader(t *testing.T) {
	ts, _ := start(t, func(c *config.Config) { c.AuthTokens = nil })
	if code, _ := raw(t, "POST", ts.URL+"/mcp", map[string]string{"Host": "evil.example.com"}, "{}"); code != 403 {
		t.Errorf("foreign Host: %d", code)
	}
}

func TestHealthAndReady(t *testing.T) {
	ts, fake := start(t, nil)
	if code, body := raw(t, "GET", ts.URL+"/healthz", nil, ""); code != 200 || body != "ok\n" {
		t.Errorf("healthz %d %q", code, body)
	}
	if code, body := raw(t, "GET", ts.URL+"/readyz", nil, ""); code != 200 {
		t.Errorf("readyz %d %s", code, body)
	}
	// The probe must stay cheap: it asks for a group that does not exist.
	if r := fake.Requests(); len(r) != 1 || !strings.Contains(r[0], "hostgroup=00000000") {
		t.Errorf("probe %v", r)
	}
	ts, _ = start(t, func(c *config.Config) { c.TokenSecret = "wrong" })
	code, body := raw(t, "GET", ts.URL+"/readyz", nil, "")
	if code != 503 || strings.Contains(body, "API") {
		t.Errorf("readyz with bad secret: %d %s", code, body)
	}
}

func TestHealthcheckSubcommand(t *testing.T) {
	ts, _ := start(t, nil)
	t.Setenv("MCP_TRANSPORT", "http")
	t.Setenv("MCP_HTTP_ADDR", strings.TrimPrefix(ts.URL, "http://"))
	if got := healthcheck(); got != 0 {
		t.Errorf("healthy: %d", got)
	}
	t.Setenv("MCP_HTTP_ADDR", "127.0.0.1:1")
	if got := healthcheck(); got != 1 {
		t.Errorf("down: %d", got)
	}
	t.Setenv("MCP_TRANSPORT", "stdio")
	if got := healthcheck(); got != 0 {
		t.Errorf("stdio: %d", got)
	}
}

func TestSSESessionIsBoundToItsToken(t *testing.T) {
	ts, _ := start(t, nil)
	req, _ := http.NewRequest("GET", ts.URL+"/sse", nil)
	resp, err := (&http.Client{Transport: bearer(tokA)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	endpoint := ""
	for sc := bufio.NewScanner(resp.Body); endpoint == "" && sc.Scan(); {
		endpoint, _ = strings.CutPrefix(sc.Text(), "data: ")
		if !strings.HasPrefix(endpoint, "/sse?") {
			endpoint = ""
		}
	}
	if endpoint == "" {
		t.Fatal("no endpoint event")
	}
	post := func(tok string) int {
		code, _ := raw(t, "POST", ts.URL+endpoint, map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json"},
			`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		return code
	}
	// The foreign token comes first: the owner is whoever opened the stream.
	if code := post(tokB); code != 404 {
		t.Errorf("foreign token: %d", code)
	}
	if code := post(tokA); code != 202 {
		t.Errorf("own token: %d", code)
	}
}

func TestReadyLogsOncePerCheck(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	ts, _ := start(t, func(c *config.Config) { c.TokenSecret = "wrong" })
	for range 5 {
		if code, _ := raw(t, "GET", ts.URL+"/readyz", nil, ""); code != 503 {
			t.Fatal(code)
		}
	}
	if n := strings.Count(buf.String(), "readiness check failed"); n != 1 {
		t.Errorf("%d log lines for one upstream check", n)
	}
}
