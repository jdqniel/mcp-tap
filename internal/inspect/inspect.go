// Package inspect turns raw JSON-RPC lines into trace events: it pairs requests
// with responses, times them, and extracts what is specific to MCP.
package inspect

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jdqniel/mcp-tap/internal/jsonrpc"
	"github.com/jdqniel/mcp-tap/internal/termtext"
	"github.com/jdqniel/mcp-tap/internal/tokens"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

const maxErrorRunes = 300

// Anomaly reasons.
const (
	ReasonNotJSON    = "not JSON-RPC"
	ReasonUnmatched  = "response without a matching request"
	ReasonOversized  = "message too large to inspect"
	ReasonReusedID   = "request id reused while still in flight"
	ReasonBadListing = "malformed tools/list result"
)

// Options configures an Inspector.
type Options struct {
	// Payloads copies params and results into events. Off by default because
	// they routinely contain secrets and user data.
	Payloads bool
}

// Inspector is a state machine over one session. It is not safe for concurrent
// use; internal/tap feeds it from a single goroutine.
type Inspector struct {
	opts    Options
	emit    func(trace.Event)
	pending map[callKey]*call
}

// Both peers number their requests independently, so the requester is part of
// the key.
type callKey struct {
	from trace.Direction
	id   string
}

type call struct {
	event     trace.Event
	start     time.Time
	cancelled bool
	nextPage  bool // tools/list with a cursor
}

// New returns an Inspector that reports to emit.
func New(opts Options, emit func(trace.Event)) *Inspector {
	return &Inspector{opts: opts, emit: emit, pending: make(map[callKey]*call)}
}

// Line inspects one line sent in direction from at time at.
func (in *Inspector) Line(from trace.Direction, line []byte, at time.Time) {
	msgs, err := jsonrpc.Parse(line)
	if errors.Is(err, jsonrpc.ErrEmpty) {
		return
	}
	if err != nil {
		in.anomaly(from, at, ReasonNotJSON, len(line))
		return
	}
	for i := range msgs {
		m := &msgs[i]
		switch m.Kind() {
		case jsonrpc.Request:
			in.request(from, m, at)
		case jsonrpc.Notification:
			in.notification(from, m, at)
		case jsonrpc.Response:
			in.response(from, m, at)
		default:
			in.anomaly(from, at, ReasonNotJSON, m.Size)
		}
	}
}

// Oversized records a message that was forwarded but too large to buffer.
func (in *Inspector) Oversized(from trace.Direction, size int, at time.Time) {
	in.anomaly(from, at, ReasonOversized, size)
}

// Close reports every request still waiting for a response, oldest first.
func (in *Inspector) Close(at time.Time) {
	left := make([]*call, 0, len(in.pending))
	for _, c := range in.pending {
		if !c.cancelled {
			left = append(left, c)
		}
	}
	sort.Slice(left, func(i, j int) bool { return left[i].start.Before(left[j].start) })
	for _, c := range left {
		in.finish(c, trace.StatusUnanswered, at)
	}
	clear(in.pending)
}

func (in *Inspector) request(from trace.Direction, m *jsonrpc.Message, at time.Time) {
	var params struct {
		Name   string `json:"name"`
		Cursor string `json:"cursor"`
	}
	_ = json.Unmarshal(m.Params, &params) // absent or odd params leave zero values

	key := callKey{from, jsonrpc.IDKey(m.ID)}
	if old, ok := in.pending[key]; ok && !old.cancelled {
		in.anomaly(from, at, ReasonReusedID, m.Size)
		in.finish(old, trace.StatusUnanswered, at)
	}
	c := &call{start: at, event: trace.Event{
		Type:         trace.TypeRequest,
		Time:         at,
		Direction:    from,
		ID:           key.id,
		Method:       m.Method,
		RequestBytes: m.Size,
	}}
	switch m.Method {
	case "tools/call":
		c.event.Tool = params.Name
	case "tools/list":
		c.nextPage = params.Cursor != ""
	}
	if in.opts.Payloads {
		c.event.Params = m.Params
	}
	in.pending[key] = c
	in.emit(c.event)
}

func (in *Inspector) notification(from trace.Direction, m *jsonrpc.Message, at time.Time) {
	e := trace.Event{Type: trace.TypeNotification, Time: at, Direction: from, Method: m.Method, RequestBytes: m.Size}
	if in.opts.Payloads {
		e.Params = m.Params
	}
	in.emit(e)

	if m.Method != "notifications/cancelled" {
		return
	}
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(m.Params, &params) != nil {
		return
	}
	// The entry stays in the map: a response may already be on its way and
	// must not be reported as unmatched.
	if c, ok := in.pending[callKey{from, jsonrpc.IDKey(params.RequestID)}]; ok && !c.cancelled {
		c.cancelled = true
		in.finish(c, trace.StatusCancelled, at)
	}
}

func (in *Inspector) response(from trace.Direction, m *jsonrpc.Message, at time.Time) {
	key := callKey{from.Reverse(), jsonrpc.IDKey(m.ID)}
	c, ok := in.pending[key]
	if !ok {
		in.anomaly(from, at, ReasonUnmatched, m.Size)
		return
	}
	delete(in.pending, key)
	if c.cancelled {
		return
	}

	c.event.ResponseBytes = m.Size
	if in.opts.Payloads {
		c.event.Result = m.Result
	}
	status := trace.StatusOK
	if m.Error != nil {
		status = trace.StatusRPCError
		c.event.ErrorCode = m.Error.Code
		c.event.ErrorMessage = termtext.Clean(m.Error.Message, maxErrorRunes)
	} else if c.event.Method == "tools/call" {
		if text, failed := toolError(m.Result); failed {
			status = trace.StatusToolError
			c.event.ErrorMessage = termtext.Clean(text, maxErrorRunes)
		}
	}
	in.finish(c, status, at)

	// Only what a server says about itself is interesting; a client answering
	// the same method would be out of protocol.
	if status != trace.StatusOK || from != trace.ServerToClient {
		return
	}
	switch c.event.Method {
	case "initialize":
		in.initialized(m.Result, at)
	case "tools/list":
		in.toolsListed(m.Result, c.nextPage, at)
	}
}

func (in *Inspector) finish(c *call, status trace.Status, at time.Time) {
	e := c.event
	e.Type = trace.TypeCall
	e.Time = at
	e.Status = status
	e.LatencyMS = float64(at.Sub(c.start).Microseconds()) / 1000
	in.emit(e)
}

func (in *Inspector) initialized(result json.RawMessage, at time.Time) {
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if json.Unmarshal(result, &r) != nil {
		return
	}
	in.emit(trace.Event{
		Type:          trace.TypeServer,
		Time:          at,
		ServerName:    r.ServerInfo.Name,
		ServerVersion: r.ServerInfo.Version,
		Protocol:      r.ProtocolVersion,
	})
}

func (in *Inspector) toolsListed(result json.RawMessage, nextPage bool, at time.Time) {
	var r struct {
		Tools []tokens.Tool `json:"tools"`
	}
	if json.Unmarshal(result, &r) != nil {
		in.anomaly(trace.ServerToClient, at, ReasonBadListing, len(result))
		return
	}
	costs := make([]tokens.ToolCost, len(r.Tools))
	for i, t := range r.Tools {
		costs[i] = t.Cost()
	}
	in.emit(trace.Event{Type: trace.TypeTools, Time: at, Tools: costs, Continue: nextPage})
}

func (in *Inspector) anomaly(from trace.Direction, at time.Time, reason string, size int) {
	in.emit(trace.Event{Type: trace.TypeAnomaly, Time: at, Direction: from, Reason: reason, RequestBytes: size})
}

// toolError reports whether a tools/call result is a tool-level failure, and
// its first text block.
func toolError(result json.RawMessage) (text string, failed bool) {
	var r struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(result, &r) != nil || !r.IsError {
		return "", false
	}
	for _, c := range r.Content {
		if c.Text != "" {
			return c.Text, true
		}
	}
	return "", true
}
