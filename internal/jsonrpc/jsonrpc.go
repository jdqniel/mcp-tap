// Package jsonrpc decodes just enough of a JSON-RPC 2.0 message to classify and
// correlate it. It never re-encodes: the proxy forwards the original bytes.
package jsonrpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
)

// Kind is the role a message plays in the protocol.
type Kind int

// Message kinds.
const (
	Invalid Kind = iota
	Request
	Notification
	Response
)

// Error is a JSON-RPC error object.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Message is the union of all JSON-RPC message shapes.
type Message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`

	// Size is the encoded length of this message in bytes.
	Size int `json:"-"`
}

// Kind classifies the message by which members are present.
func (m *Message) Kind() Kind {
	hasID := len(m.ID) > 0
	switch {
	case m.Method != "" && hasID:
		return Request
	case m.Method != "":
		return Notification
	case hasID && (m.Error != nil || len(m.Result) > 0):
		return Response
	default:
		return Invalid
	}
}

// ErrEmpty is returned for blank lines and empty batches.
var ErrEmpty = errors.New("empty message")

// Parse decodes one line of the stdio transport: a single message or a batch.
func Parse(line []byte) ([]Message, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil, ErrEmpty
	}
	if line[0] != '[' {
		m, err := parseOne(line)
		if err != nil {
			return nil, err
		}
		return []Message{m}, nil
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, ErrEmpty
	}
	msgs := make([]Message, 0, len(raw))
	for _, r := range raw {
		m, err := parseOne(r)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, nil
}

func parseOne(b []byte) (Message, error) {
	var m Message
	if err := json.Unmarshal(b, &m); err != nil {
		return Message{}, err
	}
	m.Size = len(b)
	return m, nil
}

// IDKey returns a canonical form of a request id for use as a map key. The
// string "1" and the number 1 are different ids, so strings stay quoted;
// spelling differences such as "\u0061" and "a" are not significant.
func IDKey(id json.RawMessage) string {
	var s string
	if len(id) > 0 && id[0] == '"' && json.Unmarshal(id, &s) == nil {
		return strconv.Quote(s)
	}
	return string(bytes.TrimSpace(id))
}
