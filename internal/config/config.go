// Package config loads the server configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds the complete runtime configuration.
type Config struct {
	// PatchMon upstream
	URL                string
	TokenKey           string
	TokenSecret        string
	Timeout            time.Duration
	CAFile             string
	InsecureSkipVerify bool

	// Behaviour
	ReadOnly    bool
	AllowDelete bool
	DryRun      bool

	// MCP transport
	Transport          string // "stdio" or "http"
	HTTPAddr           string
	HTTPPath           string
	HTTPStateless      bool
	HTTPJSONResponse   bool
	HTTPEnableSSE      bool
	HTTPSessionTimeout time.Duration
	AuthTokens         []string
	AllowNoAuth        bool
	AllowedHosts       []string

	LogLevel  string
	LogFormat string
}

// env collects errors so that one start reports every broken setting.
type env struct{ errs []error }

func (e *env) fail(format string, a ...any) { e.errs = append(e.errs, fmt.Errorf(format, a...)) }

func (e *env) str(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// boolean fails closed: anything but true/false (1/0) is an error.
func (e *env) boolean(key string, def bool) bool {
	v := e.str(key, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		e.fail("%s must be true or false", key)
	}
	return b
}

func (e *env) duration(key string, def time.Duration) time.Duration {
	v := e.str(key, "")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		e.fail("%s must be a duration such as 30s", key)
	}
	return d
}

// secret reads KEY, or the file named by KEY_FILE. An empty file is an error,
// never "not configured".
func (e *env) secret(key string) string {
	v := strings.TrimSpace(os.Getenv(key))
	file := e.str(key+"_FILE", "")
	if file == "" {
		return v
	}
	if v != "" {
		e.fail("set either %s or %s_FILE, not both", key, key)
		return ""
	}
	b, err := os.ReadFile(file) // #nosec G304 G703 -- operator-supplied secret file
	if err != nil {
		e.fail("reading %s_FILE: %w", key, err)
		return ""
	}
	if v = strings.TrimSpace(string(b)); v == "" {
		e.fail("%s_FILE points to an empty file", key)
	}
	return v
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' })
}

// Load reads and validates the configuration. The server takes no arguments.
func Load(args []string) (*Config, error) {
	if len(args) > 0 {
		return nil, errors.New("unexpected arguments: patchmon-mcp is configured with environment variables (commands: version, healthcheck)")
	}
	e := &env{}
	c := &Config{
		URL:                strings.TrimRight(e.str("PATCHMON_URL", ""), "/"),
		TokenKey:           e.secret("PATCHMON_TOKEN_KEY"),
		TokenSecret:        e.secret("PATCHMON_TOKEN_SECRET"),
		Timeout:            e.duration("PATCHMON_TIMEOUT", 30*time.Second),
		CAFile:             e.str("PATCHMON_CA_FILE", ""),
		InsecureSkipVerify: e.boolean("PATCHMON_INSECURE_SKIP_VERIFY", false),

		ReadOnly:    e.boolean("PATCHMON_READ_ONLY", true),
		AllowDelete: e.boolean("PATCHMON_ALLOW_DELETE", false),
		DryRun:      e.boolean("PATCHMON_DRY_RUN", false),

		Transport:          strings.ToLower(e.str("MCP_TRANSPORT", "stdio")),
		HTTPAddr:           e.str("MCP_HTTP_ADDR", ":8080"),
		HTTPPath:           e.str("MCP_HTTP_PATH", "/mcp"),
		HTTPStateless:      e.boolean("MCP_HTTP_STATELESS", false),
		HTTPJSONResponse:   e.boolean("MCP_HTTP_JSON_RESPONSE", false),
		HTTPEnableSSE:      e.boolean("MCP_HTTP_ENABLE_SSE", true),
		HTTPSessionTimeout: e.duration("MCP_HTTP_SESSION_TIMEOUT", 30*time.Minute),
		AuthTokens:         splitList(e.secret("MCP_AUTH_TOKEN")),
		AllowNoAuth:        e.boolean("MCP_ALLOW_NO_AUTH", false),

		LogLevel:  e.str("LOG_LEVEL", "info"),
		LogFormat: e.str("LOG_FORMAT", "text"),
	}
	for _, h := range splitList(e.str("MCP_ALLOWED_HOSTS", "")) {
		c.AllowedHosts = append(c.AllowedHosts, strings.ToLower(strings.Trim(h, "[]")))
	}
	c.validate(e)
	if err := errors.Join(e.errs...); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) validate(e *env) {
	// The URL is never echoed: it could contain credentials.
	u, err := url.Parse(c.URL)
	switch {
	case c.URL == "":
		e.fail("PATCHMON_URL is required, e.g. https://patchmon.example.com")
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "":
		e.fail("PATCHMON_URL must be an absolute http(s) URL")
	case u.User != nil:
		e.fail("PATCHMON_URL must not contain credentials; use PATCHMON_TOKEN_KEY and PATCHMON_TOKEN_SECRET")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		e.fail("PATCHMON_URL must not contain a query or fragment")
	}
	c.URL = strings.TrimSuffix(strings.TrimSuffix(c.URL, "/api"), "/api/v1")
	if c.TokenKey == "" || strings.Contains(c.TokenKey, ":") {
		e.fail("PATCHMON_TOKEN_KEY is required and must not contain a colon")
	}
	if c.TokenSecret == "" {
		e.fail("PATCHMON_TOKEN_SECRET is required")
	}
	if c.Timeout <= 0 {
		e.fail("PATCHMON_TIMEOUT must be greater than zero")
	}
	if c.AllowDelete && c.ReadOnly {
		e.fail("PATCHMON_ALLOW_DELETE=true contradicts PATCHMON_READ_ONLY=true (the default); set PATCHMON_READ_ONLY=false to enable deletion")
	}
	switch c.Transport {
	case "stdio":
	case "http":
		c.validateHTTP(e)
	default:
		e.fail("unknown transport in MCP_TRANSPORT (use stdio or http)")
	}
}

func (c *Config) validateHTTP(e *env) {
	p := c.HTTPPath
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.ContainsAny(p, "{}?# ") || strings.Contains(p, "//") ||
		p == "/healthz" || p == "/readyz" || p == "/sse" {
		e.fail("MCP_HTTP_PATH must be a plain path such as /mcp and not /healthz, /readyz or /sse")
	}
	for _, t := range c.AuthTokens {
		if len(t) < 16 {
			e.fail("every MCP_AUTH_TOKEN must have at least 16 characters")
			break
		}
	}
	if len(c.AuthTokens) > 0 {
		return
	}
	switch {
	case !c.AllowNoAuth:
		e.fail("the http transport requires MCP_AUTH_TOKEN (MCP_ALLOW_NO_AUTH=true disables authentication, loopback only)")
	case c.AllowDelete:
		e.fail("PATCHMON_ALLOW_DELETE=true over http requires MCP_AUTH_TOKEN")
	case !loopbackAddr(c.HTTPAddr):
		e.fail("MCP_ALLOW_NO_AUTH=true requires a loopback MCP_HTTP_ADDR such as 127.0.0.1:8080")
	}
}

func loopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// PlaintextUpstream reports whether the API token travels unencrypted to another machine.
func (c *Config) PlaintextUpstream() bool {
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "http" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback())
}
