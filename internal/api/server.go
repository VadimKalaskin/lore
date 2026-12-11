// Package api is the daemon's HTTP surface: the MCP endpoint, the REST API
// for the UI and hooks, and (from P5) the embedded web UI. It listens on
// loopback only and rejects foreign Host/Origin headers (DNS rebinding).
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/VadimKalaskin/lore/internal/mcpserver"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/web"
)

// Server bundles the HTTP handlers of the daemon.
type Server struct {
	svc     *service.Service
	log     *slog.Logger
	version string
	started time.Time
}

// New creates the HTTP server.
func New(svc *service.Service, log *slog.Logger, version string) *Server {
	return &Server{svc: svc, log: log, version: version, started: time.Now()}
}

// Handler returns the root handler with all routes and the loopback guard.
func (s *Server) Handler() http.Handler {
	mcpSrv := mcpserver.New(s.svc, s.version)
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv },
		&mcp.StreamableHTTPOptions{Logger: s.log})

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpHandler)
	mux.Handle("/api/", s.apiHandler(s.apiRoutes()))
	mux.Handle("/", uiHandler(web.Dist))
	return s.logRequests(loopbackOnly(mux))
}

// services is the liveness payload shared by /health and the Health report.
func (s *Server) services(r *http.Request) map[string]any {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	db := "ok"
	if err := s.svc.Store().Pool().Ping(ctx); err != nil {
		db = err.Error()
	}
	out := map[string]any{
		"status": map[bool]string{true: "ok", false: "degraded"}[db == "ok"],
		"db":     db, "version": s.version, "uptime_s": int(time.Since(s.started).Seconds()),
		"ollama": s.svc.OllamaState(), "extractor": s.svc.ExtractorState(), "reviewer": s.svc.ReviewerState(),
	}
	// Probe details explain a "down" state and when it was last checked.
	for _, name := range []string{service.ComponentOllama, service.ComponentExtractor, service.ComponentReviewer} {
		if st, ok := s.svc.Component(name); ok {
			out[name+"_detail"] = st.Detail
			out[name+"_checked_at"] = st.CheckedAt.UTC().Truncate(time.Second)
		}
	}
	return out
}

// health is the cheap liveness check (docs/api.md). It keeps its own
// shape (no error envelope) because `lore doctor` reads it.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	out := s.services(r)
	status := http.StatusOK
	if out["db"] != "ok" {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, out)
}

// sessionContext serves the SessionStart hook: GET ?cwd=<abs path>.
func (s *Server) sessionContext(w http.ResponseWriter, r *http.Request) {
	cwd := r.URL.Query().Get("cwd")
	if cwd == "" {
		s.fail(w, r, badInput("cwd", "cwd is required"))
		return
	}
	res, err := s.svc.SessionContext(r.Context(), cwd)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		status, buf = http.StatusInternalServerError, *bytes.NewBufferString(`{"error":{"code":"internal","message":"cannot encode response"}}` + "\n")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(utcSeconds(buf.Bytes()))
}

// timeRe matches a JSON string value that is exactly an RFC 3339 time.
var timeRe = regexp.MustCompile(`"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})"`)

// utcSeconds rewrites every time value to UTC with second precision, the
// REST time format (docs/api.md); the database returns local times
// with microseconds. Opaque cursors are base64 and keep full precision.
func utcSeconds(raw []byte) []byte {
	return timeRe.ReplaceAllFunc(raw, func(m []byte) []byte {
		t, err := time.Parse(time.RFC3339Nano, string(m[1:len(m)-1]))
		if err != nil {
			return m
		}
		return []byte(`"` + t.UTC().Format(time.RFC3339) + `"`)
	})
}

// loopbackOnly rejects requests whose Host or Origin is not a loopback
// address, which defeats DNS-rebinding attacks from web pages.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			writeError(w, http.StatusForbidden, apiError{Code: "forbidden_host", Message: "host " + r.Host + " is not a loopback address"})
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			u, err := url.Parse(o)
			if err != nil || !isLoopbackHost(u.Host) {
				writeError(w, http.StatusForbidden, apiError{Code: "forbidden_origin", Message: "origin " + o + " is not a loopback address"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Flush keeps SSE streaming working through the recorder.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	})
}

// Serve listens on addr until ctx is cancelled, then shuts down gracefully.
func (s *Server) Serve(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.log.Info("listening", "addr", ln.Addr().String(), "version", s.version)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
