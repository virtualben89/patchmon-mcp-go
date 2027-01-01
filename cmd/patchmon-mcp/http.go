package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/virtualben89/patchmon-mcp-go/internal/config"
	"github.com/virtualben89/patchmon-mcp-go/internal/patchmon"
)

const readyCacheTTL = 15 * time.Second

func serveHTTP(ctx context.Context, cfg *config.Config, server *mcp.Server, client *patchmon.Client, log *slog.Logger) error {
	if len(cfg.AuthTokens) == 0 {
		log.Warn("http transport without authentication (MCP_ALLOW_NO_AUTH=true)")
	}
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           buildHandler(cfg, server, client, log),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		// No read or write timeout: MCP responses are long-lived streams.
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr, "path", cfg.HTTPPath, "sse", cfg.HTTPEnableSSE, "auth", len(cfg.AuthTokens) > 0)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); errors.Is(err, context.DeadlineExceeded) {
		return srv.Close() // open event streams never become idle
	} else if err != nil {
		return err
	}
	return nil
}

// userID names a bearer token without revealing it.
func userID(token string) string {
	h := sha256.Sum256([]byte(token))
	return "token-" + hex.EncodeToString(h[:8])
}

// bearerVerifier accepts the configured static tokens. The UserID binds a
// Streamable HTTP session to the token that opened it.
func bearerVerifier(tokens []string) auth.TokenVerifier {
	hashes := make([][32]byte, len(tokens))
	for i, t := range tokens {
		hashes[i] = sha256.Sum256([]byte(t))
	}
	return func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		h := sha256.Sum256([]byte(token))
		match := 0
		for i := range hashes {
			match |= subtle.ConstantTimeCompare(h[:], hashes[i][:])
		}
		if match != 1 {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{Expiration: time.Now().Add(time.Hour), UserID: userID(token)}, nil
	}
}

// buildHandler assembles the MCP endpoints and the public health probes.
func buildHandler(cfg *config.Config, server *mcp.Server, client *patchmon.Client, log *slog.Logger) http.Handler {
	getServer := func(*http.Request) *mcp.Server { return server }

	// Without bearer auth the Host header is the only defence against DNS
	// rebinding, so it is always checked then; with auth only when configured.
	ownHostCheck := len(cfg.AuthTokens) == 0 || len(cfg.AllowedHosts) > 0
	crossOrigin := http.NewCrossOriginProtection()
	protect := func(h http.Handler) http.Handler {
		if len(cfg.AuthTokens) > 0 {
			h = auth.RequireBearerToken(bearerVerifier(cfg.AuthTokens), nil)(h)
		}
		h = crossOrigin.Handler(h)
		if ownHostCheck {
			h = requireHost(cfg.AllowedHosts, h)
		}
		return h
	}

	mux := http.NewServeMux()
	mux.Handle(cfg.HTTPPath, protect(mcp.NewStreamableHTTPHandler(getServer, &mcp.StreamableHTTPOptions{
		Stateless:                  cfg.HTTPStateless,
		JSONResponse:               cfg.HTTPJSONResponse,
		SessionTimeout:             cfg.HTTPSessionTimeout,
		Logger:                     log,
		DisableLocalhostProtection: ownHostCheck,
	})))
	if cfg.HTTPEnableSSE {
		mux.Handle("/sse", protect(sseHandler(cfg.AuthTokens, func() http.Handler {
			return mcp.NewSSEHandler(getServer, &mcp.SSEOptions{DisableLocalhostProtection: ownHostCheck})
		})))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.Handle("GET /readyz", readyHandler(client))
	return logRequests(log, mux)
}

// readyHandler reports whether PatchMon accepts the API token. It is public,
// so the answer is cached and carries no details.
func readyHandler(client *patchmon.Client) http.Handler {
	var (
		mu      sync.Mutex
		checked time.Time
		lastErr error
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if time.Since(checked) > readyCacheTTL {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			lastErr = client.Ready(ctx)
			cancel()
			checked = time.Now()
			if lastErr != nil { // once per check: the endpoint is public
				slog.Warn("readiness check failed", "err", lastErr)
			}
		}
		err := lastErr
		mu.Unlock()
		status, code := "ok", http.StatusOK
		if err != nil {
			status, code = "patchmon not usable, see server log", http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
	})
}

// sseHandler keeps the legacy SSE sessions of each bearer token apart, so a
// token cannot post into a foreign session; the SDK binds only Streamable HTTP
// sessions.
func sseHandler(tokens []string, newHandler func() http.Handler) http.Handler {
	if len(tokens) == 0 {
		return newHandler()
	}
	byUser := map[string]http.Handler{}
	for _, t := range tokens {
		byUser[userID(t)] = newHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ti := auth.TokenInfoFromContext(r.Context())
		if ti == nil || byUser[ti.UserID] == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		byUser[ti.UserID].ServeHTTP(w, r)
	})
}

// requireHost lets requests through whose Host header is loopback or allowed.
func requireHost(allowed []string, next http.Handler) http.Handler {
	ok := map[string]bool{"localhost": true}
	for _, h := range allowed {
		ok[h] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(r.Host)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if ip := net.ParseIP(host); !ok[host] && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "Host not allowed (MCP_ALLOWED_HOSTS)", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		lvl := slog.LevelDebug
		if sw.status == http.StatusUnauthorized || sw.status == http.StatusForbidden {
			lvl = slog.LevelWarn
		}
		// Never the query (SSE session ids) or headers (tokens).
		log.Log(r.Context(), lvl, "http", "method", r.Method, "path", r.URL.Path, "status", sw.status,
			"remote", r.RemoteAddr, "duration", time.Since(start).Round(time.Millisecond))
	})
}
