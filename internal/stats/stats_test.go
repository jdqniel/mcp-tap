package stats

import (
	"fmt"
	"testing"

	"github.com/jdqniel/mcp-tap/internal/tokens"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

func toolCall(tool string, status trace.Status, ms float64) trace.Event {
	return trace.Event{Type: trace.TypeCall, Direction: trace.ClientToServer, Method: "tools/call", Tool: tool, Status: status, LatencyMS: ms}
}

func TestLatencyAndErrorRate(t *testing.T) {
	a := New()
	for i := 1; i <= 20; i++ {
		a.Add(toolCall("a", trace.StatusOK, float64(i)))
	}
	a.Add(toolCall("b", trace.StatusToolError, 500))
	// Neither of these was answered, so neither may affect latency or rate.
	a.Add(toolCall("a", trace.StatusCancelled, 9999))
	a.Add(toolCall("a", trace.StatusUnanswered, 9999))

	s := a.Summary()
	if s.Calls != 23 || s.Errors != 1 || s.Cancelled != 1 || s.Unanswered != 1 {
		t.Errorf("counts: %+v", s)
	}
	if want := 1.0 / 21; s.ErrorRate != want {
		t.Errorf("error rate %v, want %v", s.ErrorRate, want)
	}
	if s.Groups[0].Tool != "b" {
		t.Errorf("slowest group is %q, want b", s.Groups[0].Tool)
	}
	if want := (Latency{P50: 10, P95: 19, Max: 20}); s.Groups[1].Latency != want {
		t.Errorf("latency %+v, want %+v", s.Groups[1].Latency, want)
	}
}

func TestToolCatalogue(t *testing.T) {
	page := func(cont bool, names ...string) trace.Event {
		e := trace.Event{Type: trace.TypeTools, Continue: cont}
		for _, n := range names {
			e.Tools = append(e.Tools, tokens.ToolCost{Name: n, Total: len(n)})
		}
		return e
	}
	a := New()
	a.Add(page(false, "stale"))
	a.Add(page(false, "a", "ccc"))
	a.Add(page(true, "bb"))
	a.Add(toolCall("bb", trace.StatusOK, 1))

	s := a.Summary()
	var names []string
	for _, tool := range s.Tools {
		names = append(names, tool.Name)
	}
	if fmt.Sprint(names) != "[ccc bb a]" || s.ToolTokens != 6 {
		t.Errorf("tools %v (%d tokens)", names, s.ToolTokens)
	}
	if n, tok := s.UnusedTools(); n != 2 || tok != 4 {
		t.Errorf("unused = %d tools, %d tokens; want 2 and 4", n, tok)
	}
}

func TestInFlightIsScopedToSession(t *testing.T) {
	a := New()
	req := trace.Event{Type: trace.TypeRequest, Session: "one", Direction: trace.ClientToServer, ID: "1"}
	a.Add(req)
	req.Session = "two"
	a.Add(req)
	req.Type, req.Status = trace.TypeCall, trace.StatusOK
	a.Add(req)
	s := a.Summary()
	if len(s.InFlight) != 1 || s.InFlight[0].Session != "one" {
		t.Errorf("in flight: %+v", s.InFlight)
	}
}

func TestFailuresAreBounded(t *testing.T) {
	a := New()
	for i := range maxFailures + 5 {
		a.Add(toolCall(fmt.Sprint(i), trace.StatusRPCError, 1))
	}
	s := a.Summary()
	if s.Errors != maxFailures+5 || len(s.Failures) != maxFailures || s.Failures[0].Tool != "5" {
		t.Errorf("errors=%d kept=%d first=%q", s.Errors, len(s.Failures), s.Failures[0].Tool)
	}
}
