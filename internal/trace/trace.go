// Package trace defines the event model shared by every consumer of a tapped
// session, and its on-disk form: one JSON object per line.
package trace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jdqniel/mcp-tap/internal/tokens"
)

// Version is the trace format version, written on every session event. Bump it
// when a change would make an older reader misinterpret a file.
const Version = 1

// Type discriminates events.
type Type string

// Event types.
const (
	TypeSession      Type = "session"      // tap started
	TypeServer       Type = "server"       // server identified itself in initialize
	TypeRequest      Type = "request"      // request seen, response pending
	TypeCall         Type = "call"         // request reached a final status
	TypeNotification Type = "notification" // one-way message
	TypeTools        Type = "tools"        // a page of tools/list
	TypeAnomaly      Type = "anomaly"      // traffic that breaks the protocol
	TypeEnd          Type = "end"          // server exited
)

// Direction says who sent a message. For calls, it is who made the request.
type Direction string

// Directions.
const (
	ClientToServer Direction = "client_to_server"
	ServerToClient Direction = "server_to_client"
)

// Reverse returns the opposite direction.
func (d Direction) Reverse() Direction {
	if d == ClientToServer {
		return ServerToClient
	}
	return ClientToServer
}

// Status is the outcome of a call.
type Status string

// Call outcomes.
const (
	StatusOK         Status = "ok"
	StatusRPCError   Status = "rpc_error"  // JSON-RPC error response
	StatusToolError  Status = "tool_error" // result with isError: true
	StatusCancelled  Status = "cancelled"  // requester gave up
	StatusUnanswered Status = "unanswered" // session ended first
)

// IsError reports whether the status counts toward the error rate.
func (s Status) IsError() bool { return s == StatusRPCError || s == StatusToolError }

// Answered reports whether a response arrived, making the latency meaningful.
func (s Status) Answered() bool { return s == StatusOK || s.IsError() }

// Event is one line of a trace. Which fields are set depends on Type.
type Event struct {
	Type    Type      `json:"type"`
	Time    time.Time `json:"time"`
	Session string    `json:"session"`

	// session
	Version int    `json:"v,omitempty"`
	Command string `json:"command,omitempty"`

	// server
	ServerName    string `json:"server_name,omitempty"`
	ServerVersion string `json:"server_version,omitempty"`
	Protocol      string `json:"protocol_version,omitempty"`

	// request, call, notification, anomaly
	Direction     Direction `json:"direction,omitempty"`
	ID            string    `json:"id,omitempty"`
	Method        string    `json:"method,omitempty"`
	Tool          string    `json:"tool,omitempty"`
	RequestBytes  int       `json:"request_bytes,omitempty"`
	ResponseBytes int       `json:"response_bytes,omitempty"`

	// call
	Status       Status  `json:"status,omitempty"`
	LatencyMS    float64 `json:"latency_ms,omitempty"`
	ErrorCode    int     `json:"error_code,omitempty"`
	ErrorMessage string  `json:"error_message,omitempty"`

	// payloads, only when the user opts in
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`

	// tools
	Tools    []tokens.ToolCost `json:"tools,omitempty"`
	Continue bool              `json:"continue,omitempty"` // adds to the previous page

	// anomaly
	Reason string `json:"reason,omitempty"`

	// end
	ExitCode *int `json:"exit_code,omitempty"`
	Dropped  int  `json:"dropped,omitempty"`
}

// Writer appends events to a stream. Each event is a single unbuffered write,
// so a killed process leaves at most one partial line.
type Writer struct {
	w io.Writer
}

// NewWriter returns a Writer on w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Write appends one event.
func (w *Writer) Write(e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = w.w.Write(append(b, '\n'))
	return err
}

// Read calls fn for every event in r. Lines that are not events, such as one
// cut short by a crash, are counted in skipped rather than failing the read.
func Read(r io.Reader, fn func(Event)) (skipped int, err error) {
	br := bufio.NewReader(r)
	for {
		line, readErr := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var e Event
			switch err := json.Unmarshal(line, &e); {
			case err != nil || e.Type == "":
				skipped++
			case e.Version > Version:
				return skipped, fmt.Errorf("trace format v%d is newer than this mcp-tap supports (v%d)", e.Version, Version)
			default:
				fn(e)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return skipped, nil
		}
		if readErr != nil {
			return skipped, readErr
		}
	}
}
