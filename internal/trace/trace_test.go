package trace

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	in := Event{Type: TypeCall, Time: time.Unix(1, 0).UTC(), Session: "s", Method: "tools/call", Tool: "echo", Status: StatusOK, LatencyMS: 1.5}
	for range 2 {
		if err := w.Write(in); err != nil {
			t.Fatal(err)
		}
	}
	buf.WriteString(`{"type":"call","ti`) // crash mid-write

	var got []Event
	skipped, err := Read(&buf, func(e Event) { got = append(got, e) })
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 1 || len(got) != 2 {
		t.Fatalf("skipped=%d events=%d, want 1 and 2", skipped, len(got))
	}
	if got[0].Tool != "echo" || got[0].LatencyMS != 1.5 || !got[0].Time.Equal(in.Time) {
		t.Errorf("event changed in round trip: %+v", got[0])
	}
}

func TestReadRejectsNewerFormat(t *testing.T) {
	_, err := Read(strings.NewReader(`{"type":"session","v":99}`), func(Event) {})
	if err == nil {
		t.Fatal("want an error for a newer trace format")
	}
}
