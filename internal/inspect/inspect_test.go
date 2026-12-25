package inspect

import (
	"testing"
	"time"

	"github.com/jdqniel/mcp-tap/internal/trace"
)

const (
	c2s = trace.ClientToServer
	s2c = trace.ServerToClient
)

type step struct {
	from trace.Direction
	line string
}

// play feeds steps 10ms apart, closes the session, and returns the events.
func play(opts Options, steps ...step) []trace.Event {
	var events []trace.Event
	in := New(opts, func(e trace.Event) { events = append(events, e) })
	now := time.Unix(0, 0)
	for _, s := range steps {
		in.Line(s.from, []byte(s.line+"\n"), now)
		now = now.Add(10 * time.Millisecond)
	}
	in.Close(now)
	return events
}

func only(events []trace.Event, typ trace.Type) []trace.Event {
	var out []trace.Event
	for _, e := range events {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func TestCorrelatesOutOfOrderResponses(t *testing.T) {
	calls := only(play(Options{},
		step{c2s, `{"id":1,"method":"tools/call","params":{"name":"slow"}}`},
		step{c2s, `{"id":2,"method":"tools/call","params":{"name":"fast"}}`},
		step{s2c, `{"id":2,"result":{}}`},
		step{s2c, `{"id":1,"result":{}}`},
	), trace.TypeCall)
	if len(calls) != 2 {
		t.Fatalf("got %d calls, want 2", len(calls))
	}
	if calls[0].Tool != "fast" || calls[0].LatencyMS != 10 {
		t.Errorf("first: %+v", calls[0])
	}
	if calls[1].Tool != "slow" || calls[1].LatencyMS != 30 {
		t.Errorf("second: %+v", calls[1])
	}
}

func TestSameIDInBothDirections(t *testing.T) {
	events := play(Options{},
		step{c2s, `{"id":1,"method":"tools/call","params":{"name":"ask"}}`},
		step{s2c, `{"id":1,"method":"sampling/createMessage"}`},
		step{c2s, `{"id":1,"result":{}}`},
		step{s2c, `{"id":1,"result":{}}`},
	)
	calls := only(events, trace.TypeCall)
	if len(calls) != 2 || calls[0].Method != "sampling/createMessage" || calls[1].Method != "tools/call" {
		t.Fatalf("calls mixed up: %+v", calls)
	}
	if a := only(events, trace.TypeAnomaly); len(a) != 0 {
		t.Errorf("unexpected anomalies: %+v", a)
	}
}

func TestStatuses(t *testing.T) {
	req := step{c2s, `{"id":1,"method":"tools/call","params":{"name":"x"}}`}
	tests := []struct {
		name    string
		reply   []step
		status  trace.Status
		message string
	}{
		{"ok", []step{{s2c, `{"id":1,"result":{"content":[]}}`}}, trace.StatusOK, ""},
		{"rpc error", []step{{s2c, `{"id":1,"error":{"code":-32602,"message":"bad"}}`}}, trace.StatusRPCError, "bad"},
		{"tool error", []step{{s2c, `{"id":1,"result":{"isError":true,"content":[{"type":"text","text":"boom\nstack"}]}}`}}, trace.StatusToolError, "boom stack"},
		{"unanswered", nil, trace.StatusUnanswered, ""},
		{"cancelled with late response", []step{
			{c2s, `{"method":"notifications/cancelled","params":{"requestId":1}}`},
			{s2c, `{"id":1,"result":{}}`},
		}, trace.StatusCancelled, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := play(Options{}, append([]step{req}, tt.reply...)...)
			calls := only(events, trace.TypeCall)
			if len(calls) != 1 {
				t.Fatalf("got %d calls, want exactly 1: %+v", len(calls), calls)
			}
			if calls[0].Status != tt.status || calls[0].ErrorMessage != tt.message {
				t.Errorf("got %q %q, want %q %q", calls[0].Status, calls[0].ErrorMessage, tt.status, tt.message)
			}
			if a := only(events, trace.TypeAnomaly); len(a) != 0 {
				t.Errorf("unexpected anomalies: %+v", a)
			}
		})
	}
}

func TestToolsPagination(t *testing.T) {
	pages := only(play(Options{},
		step{c2s, `{"id":1,"method":"tools/list"}`},
		step{s2c, `{"id":1,"result":{"tools":[{"name":"a","description":"d","inputSchema":{}}],"nextCursor":"p2"}}`},
		step{c2s, `{"id":2,"method":"tools/list","params":{"cursor":"p2"}}`},
		step{s2c, `{"id":2,"result":{"tools":[{"name":"b"}]}}`},
	), trace.TypeTools)
	if len(pages) != 2 || pages[0].Continue || !pages[1].Continue {
		t.Fatalf("pages: %+v", pages)
	}
	if got := pages[0].Tools[0]; got.Name != "a" || got.Total != 3 {
		t.Errorf("cost: %+v", got)
	}
}

func TestAnomalies(t *testing.T) {
	tests := map[string][]step{
		ReasonNotJSON:   {{s2c, "Listening on stdio..."}},
		ReasonUnmatched: {{s2c, `{"id":9,"result":{}}`}},
		ReasonReusedID:  {{c2s, `{"id":1,"method":"ping"}`}, {c2s, `{"id":1,"method":"ping"}`}},
	}
	for reason, steps := range tests {
		a := only(play(Options{}, steps...), trace.TypeAnomaly)
		if len(a) != 1 || a[0].Reason != reason {
			t.Errorf("want one %q, got %+v", reason, a)
		}
	}
}

func TestPayloadsAreOptIn(t *testing.T) {
	steps := []step{
		{c2s, `{"id":1,"method":"tools/call","params":{"name":"x","arguments":{"token":"s3cret"}}}`},
		{s2c, `{"id":1,"result":{"content":[]}}`},
	}
	for _, e := range play(Options{}, steps...) {
		if e.Params != nil || e.Result != nil {
			t.Errorf("payload leaked by default: %+v", e)
		}
	}
	call := only(play(Options{Payloads: true}, steps...), trace.TypeCall)[0]
	if call.Params == nil || call.Result == nil {
		t.Errorf("payloads missing after opt-in: %+v", call)
	}
}
