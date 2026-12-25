package jsonrpc

import (
	"errors"
	"testing"
)

func TestParseClassifies(t *testing.T) {
	tests := []struct {
		name, in string
		want     []Kind
	}{
		{"request", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, []Kind{Request}},
		{"id zero is a request", `{"id":0,"method":"ping"}`, []Kind{Request}},
		{"notification", `{"method":"notifications/initialized"}`, []Kind{Notification}},
		{"result", `{"id":"a","result":{}}`, []Kind{Response}},
		{"null result", `{"id":1,"result":null}`, []Kind{Response}},
		{"error", `{"id":1,"error":{"code":-32601,"message":"no"}}`, []Kind{Response}},
		{"error with null id", `{"id":null,"error":{"code":-32700,"message":"parse"}}`, []Kind{Response}},
		{"batch", `[{"id":1,"method":"a"},{"method":"b"}]`, []Kind{Request, Notification}},
		{"not a message", `{"hello":"world"}`, []Kind{Invalid}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs, err := Parse([]byte(tt.in + "\r\n"))
			if err != nil {
				t.Fatal(err)
			}
			if len(msgs) != len(tt.want) {
				t.Fatalf("got %d messages, want %d", len(msgs), len(tt.want))
			}
			for i, m := range msgs {
				if m.Kind() != tt.want[i] {
					t.Errorf("message %d: kind %v, want %v", i, m.Kind(), tt.want[i])
				}
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	for _, in := range []string{"Server listening on stdio", `{"id":1`, `[1,2]`, `"text"`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", in)
		}
	}
	for _, in := range []string{"", "  \r\n", "[]"} {
		if _, err := Parse([]byte(in)); !errors.Is(err, ErrEmpty) {
			t.Errorf("Parse(%q) = %v, want ErrEmpty", in, err)
		}
	}
}

func TestIDKey(t *testing.T) {
	if IDKey([]byte(`1`)) == IDKey([]byte(`"1"`)) {
		t.Error("number 1 and string \"1\" must not collide")
	}
	if IDKey([]byte(`"a"`)) != IDKey([]byte(`"\u0061"`)) {
		t.Error("equivalent string encodings must match")
	}
}
