// Package stats folds trace events into the numbers shown by the live UI, the
// exit summary and the report, so all three always agree.
package stats

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/jdqniel/mcp-tap/internal/tokens"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

// maxFailures bounds how many individual errors are kept; the counts are exact.
const maxFailures = 100

// Summary is a point-in-time view of the aggregated events.
type Summary struct {
	Command       string    `json:"command"`
	ServerName    string    `json:"server_name"`
	ServerVersion string    `json:"server_version"`
	Protocol      string    `json:"protocol_version"`
	Sessions      int       `json:"sessions"`
	Started       time.Time `json:"started"`
	Last          time.Time `json:"last"`
	ExitCode      *int      `json:"exit_code"` // nil while the server is running

	Calls         int            `json:"calls"`
	Errors        int            `json:"errors"`
	ErrorRate     float64        `json:"error_rate"` // errors / answered calls
	Cancelled     int            `json:"cancelled"`
	Unanswered    int            `json:"unanswered"`
	Notifications int            `json:"notifications"`
	Dropped       int            `json:"dropped"`
	Anomalies     map[string]int `json:"anomalies"`
	Latency       Latency        `json:"latency"`

	Groups      []Group       `json:"groups"` // slowest p95 first
	Tools       []ToolCost    `json:"tools"`  // heaviest first
	ToolTokens  int           `json:"tool_tokens"`
	ToolsListed bool          `json:"tools_listed"`
	Failures    []trace.Event `json:"failures"`  // most recent maxFailures, oldest first
	InFlight    []trace.Event `json:"in_flight"` // oldest first
}

// UnusedTools returns how many listed tools were never called and their cost.
func (s *Summary) UnusedTools() (count, tokenCount int) {
	for _, t := range s.Tools {
		if t.Calls == 0 {
			count++
			tokenCount += t.Total
		}
	}
	return count, tokenCount
}

// Latency summarizes answered calls, in milliseconds.
type Latency struct {
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	Max float64 `json:"max_ms"`
}

// Group aggregates calls to one tool, or to one method other than tools/call.
type Group struct {
	Method        string          `json:"method"`
	Tool          string          `json:"tool,omitempty"`
	Direction     trace.Direction `json:"direction"`
	Calls         int             `json:"calls"`
	Errors        int             `json:"errors"`
	ResponseBytes int             `json:"response_bytes"`
	Latency       Latency         `json:"latency"`
}

// ToolCost is a listed tool's context cost next to how often it was used.
type ToolCost struct {
	tokens.ToolCost
	Calls int `json:"calls"`
}

type groupKey struct {
	direction    trace.Direction
	method, tool string
}

type group struct {
	Group
	samples []float64
}

type requestKey struct {
	session   string
	direction trace.Direction
	id        string
}

// Aggregator accumulates events. It is not safe for concurrent use.
type Aggregator struct {
	sum      Summary
	answered int
	groups   map[groupKey]*group
	tools    []tokens.ToolCost
	inFlight map[requestKey]trace.Event
}

// New returns an empty Aggregator.
func New() *Aggregator {
	return &Aggregator{
		sum:      Summary{Anomalies: make(map[string]int)},
		groups:   make(map[groupKey]*group),
		inFlight: make(map[requestKey]trace.Event),
	}
}

// Add folds in one event.
func (a *Aggregator) Add(e trace.Event) {
	s := &a.sum
	if s.Started.IsZero() {
		s.Started = e.Time
	}
	if e.Time.After(s.Last) {
		s.Last = e.Time
	}
	switch e.Type {
	case trace.TypeSession:
		s.Sessions++
		s.Command, s.ExitCode = e.Command, nil
	case trace.TypeServer:
		s.ServerName, s.ServerVersion, s.Protocol = e.ServerName, e.ServerVersion, e.Protocol
	case trace.TypeRequest:
		a.inFlight[requestKey{e.Session, e.Direction, e.ID}] = e
	case trace.TypeCall:
		a.call(e)
	case trace.TypeNotification:
		s.Notifications++
	case trace.TypeTools:
		s.ToolsListed = true
		if !e.Continue {
			a.tools = nil
		}
		a.tools = append(a.tools, e.Tools...)
	case trace.TypeAnomaly:
		s.Anomalies[e.Reason]++
	case trace.TypeEnd:
		s.ExitCode = e.ExitCode
		s.Dropped += e.Dropped
	}
}

func (a *Aggregator) call(e trace.Event) {
	delete(a.inFlight, requestKey{e.Session, e.Direction, e.ID})
	s := &a.sum
	s.Calls++

	key := groupKey{e.Direction, e.Method, e.Tool}
	g, ok := a.groups[key]
	if !ok {
		g = &group{Group: Group{Direction: e.Direction, Method: e.Method, Tool: e.Tool}}
		a.groups[key] = g
	}
	g.Calls++
	g.ResponseBytes += e.ResponseBytes

	if e.Status.Answered() {
		a.answered++
		g.samples = append(g.samples, e.LatencyMS)
	}
	switch {
	case e.Status == trace.StatusCancelled:
		s.Cancelled++
	case e.Status == trace.StatusUnanswered:
		s.Unanswered++
	case e.Status.IsError():
		s.Errors++
		g.Errors++
		if len(s.Failures) == maxFailures {
			s.Failures = slices.Delete(s.Failures, 0, 1)
		}
		s.Failures = append(s.Failures, e)
	}
}

// Summary returns the current totals. The result shares nothing with a.
func (a *Aggregator) Summary() Summary {
	s := a.sum
	s.Failures = append([]trace.Event{}, s.Failures...)
	s.Anomalies = maps.Clone(s.Anomalies)
	if a.answered > 0 {
		s.ErrorRate = float64(s.Errors) / float64(a.answered)
	}

	all := make([]float64, 0, a.answered)
	calls := make(map[string]int)
	s.Groups = make([]Group, 0, len(a.groups))
	for _, g := range a.groups {
		all = append(all, g.samples...)
		row := g.Group
		row.Latency = summarize(slices.Clone(g.samples))
		s.Groups = append(s.Groups, row)
		if g.Method == "tools/call" && g.Direction == trace.ClientToServer {
			calls[g.Tool] += g.Calls
		}
	}
	s.Latency = summarize(all)
	slices.SortFunc(s.Groups, func(x, y Group) int {
		return cmp.Or(
			cmp.Compare(y.Latency.P95, x.Latency.P95),
			cmp.Compare(x.Method, y.Method),
			cmp.Compare(x.Tool, y.Tool),
			cmp.Compare(x.Direction, y.Direction),
		)
	})

	s.Tools = make([]ToolCost, 0, len(a.tools))
	for _, t := range a.tools {
		s.Tools = append(s.Tools, ToolCost{ToolCost: t, Calls: calls[t.Name]})
		s.ToolTokens += t.Total
	}
	slices.SortStableFunc(s.Tools, func(x, y ToolCost) int { return cmp.Compare(y.Total, x.Total) })

	s.InFlight = make([]trace.Event, 0, len(a.inFlight))
	for _, e := range a.inFlight {
		s.InFlight = append(s.InFlight, e)
	}
	slices.SortFunc(s.InFlight, func(x, y trace.Event) int {
		return cmp.Or(x.Time.Compare(y.Time), cmp.Compare(x.ID, y.ID))
	})
	return s
}

// summarize sorts samples in place.
func summarize(samples []float64) Latency {
	if len(samples) == 0 {
		return Latency{}
	}
	slices.Sort(samples)
	return Latency{
		P50: percentile(samples, 0.50),
		P95: percentile(samples, 0.95),
		Max: samples[len(samples)-1],
	}
}

// percentile uses the nearest-rank method, so it always returns a latency that
// was actually observed.
func percentile(sorted []float64, p float64) float64 {
	return sorted[max(int(math.Ceil(p*float64(len(sorted))))-1, 0)]
}
