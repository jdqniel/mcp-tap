// Package ui serves the live view of a tapped session.
package ui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/jdqniel/mcp-tap/internal/stats"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

//go:embed static
var static embed.FS

const (
	maxRecent = 200
	// minInterval caps how often a busy session repaints the browser.
	minInterval = 200 * time.Millisecond
)

// State is what the page renders. The browser holds no logic of its own beyond
// drawing it.
type State struct {
	Summary stats.Summary `json:"summary"`
	Recent  []trace.Event `json:"recent"` // finished calls, newest first
	Now     time.Time     `json:"now"`
}

// Server aggregates events and streams the resulting state to browsers.
type Server struct {
	mu      sync.Mutex
	agg     *stats.Aggregator
	recent  []trace.Event // oldest first
	changed chan struct{} // closed and replaced on every event

	http    *http.Server
	closing chan struct{}
}

// New returns a Server that is not listening yet.
func New() *Server {
	return &Server{agg: stats.New(), changed: make(chan struct{}), closing: make(chan struct{})}
}

// Event records e. It is a tap.Sink.
func (s *Server) Event(e trace.Event) {
	e.Params, e.Result = nil, nil // payloads belong in the trace file only
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agg.Add(e)
	if e.Type == trace.TypeCall {
		if len(s.recent) == maxRecent {
			s.recent = append(s.recent[:0], s.recent[1:]...)
		}
		s.recent = append(s.recent, e)
	}
	close(s.changed)
	s.changed = make(chan struct{})
}

// Listen starts serving on addr and returns the page's URL. An address without
// a host binds to loopback only: a trace describes private activity, so
// exposing it to the network has to be spelled out.
func (s *Server) Listen(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid address %q, want host:port or :port", addr)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return "", err
	}
	handler := s.Handler()
	if ln.Addr().(*net.TCPAddr).IP.IsLoopback() {
		handler = loopbackOnly(handler)
	}
	s.http = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.http.Serve(ln) }()
	return "http://" + ln.Addr().String(), nil
}

// Close sends the final state to connected browsers and stops the server.
func (s *Server) Close() {
	close(s.closing)
	if s.http == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if s.http.Shutdown(ctx) != nil {
		_ = s.http.Close()
	}
}

// Handler returns the UI's routes.
func (s *Server) Handler() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // the directory is embedded at build time
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		state, _ := s.state()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(state)
	})
	mux.HandleFunc("GET /api/events", s.stream)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src data:; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) state() ([]byte, <-chan struct{}) {
	s.mu.Lock()
	st := State{Summary: s.agg.Summary(), Recent: make([]trace.Event, 0, len(s.recent)), Now: time.Now()}
	for i := len(s.recent) - 1; i >= 0; i-- {
		st.Recent = append(st.Recent, s.recent[i])
	}
	changed := s.changed
	s.mu.Unlock()

	b, err := json.Marshal(st)
	if err != nil {
		panic(err) // State contains only marshalable types
	}
	return b, changed
}

// stream sends the full state as a server-sent event whenever it changes.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	for final := false; ; {
		b, changed := s.state()
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return
		}
		if rc.Flush() != nil || final {
			return
		}
		select {
		case <-changed:
			select {
			case <-time.After(minInterval):
			case <-s.closing:
				final = true
			}
		case <-s.closing:
			final = true
		case <-r.Context().Done():
			return
		}
	}
}

// loopbackOnly rejects requests whose Host is not a loopback name, which stops
// a web page from reading the UI through DNS rebinding.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "mcp-tap: this address is only served to localhost", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
