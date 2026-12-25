package ui

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdqniel/mcp-tap/internal/trace"
)

func get(t *testing.T, h http.Handler, host, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = host
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestServesEmbeddedPage(t *testing.T) {
	h := New().Handler()
	for path, want := range map[string]string{"/": "<title>mcp-tap", "/app.js": "EventSource", "/style.css": "--"} {
		w := get(t, h, "localhost", path)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: status %d", path, w.Code)
		}
	}
}

func TestStateOmitsPayloads(t *testing.T) {
	s := New()
	s.Event(trace.Event{Type: trace.TypeCall, Method: "tools/call", Tool: "first", Status: trace.StatusOK})
	s.Event(trace.Event{Type: trace.TypeCall, Method: "tools/call", Tool: "second", Status: trace.StatusOK, Params: json.RawMessage(`"s3cret"`)})
	body := get(t, s.Handler(), "localhost", "/api/state").Body.String()
	if strings.Contains(body, "s3cret") {
		t.Error("payload exposed over HTTP")
	}
	var st State
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatal(err)
	}
	if st.Summary.Calls != 2 || st.Recent[0].Tool != "second" {
		t.Errorf("got %+v", st)
	}
}

func TestListenBindsLoopbackAndRejectsForeignHosts(t *testing.T) {
	s := New()
	url, err := s.Listen(":0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("listening on %s", url)
	}
	h := loopbackOnly(s.Handler())
	for host, want := range map[string]int{"localhost:1": 200, "127.0.0.1:1": 200, "[::1]:1": 200, "evil.example": 403} {
		if w := get(t, h, host, "/api/state"); w.Code != want {
			t.Errorf("Host %s: status %d, want %d", host, w.Code, want)
		}
	}
}

func TestStreamPushesChangesAndFinalState(t *testing.T) {
	s := New()
	url, err := s.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<20)
	next := func() (st State) {
		t.Helper()
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				if err := json.Unmarshal([]byte(data), &st); err != nil {
					t.Fatal(err)
				}
				return st
			}
		}
		t.Fatalf("stream ended early: %v", lines.Err())
		return st
	}
	if st := next(); st.Summary.Calls != 0 {
		t.Errorf("initial state: %+v", st.Summary)
	}
	s.Event(trace.Event{Type: trace.TypeCall, Status: trace.StatusOK})
	if st := next(); st.Summary.Calls != 1 {
		t.Errorf("after one call: %+v", st.Summary)
	}
	code := 0
	s.Event(trace.Event{Type: trace.TypeEnd, ExitCode: &code})
	s.Close()
	if st := next(); st.Summary.ExitCode == nil {
		t.Error("final state does not say the server exited")
	}
}
