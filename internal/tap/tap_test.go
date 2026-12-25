package tap

import (
	"fmt"
	"testing"

	"github.com/jdqniel/mcp-tap/internal/inspect"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

func collect(feed func(*Tap)) []trace.Event {
	var events []trace.Event
	t := New("server", inspect.Options{}, func(e trace.Event) { events = append(events, e) })
	feed(t)
	t.Close(0)
	return events
}

func TestReassemblesLinesFromChunks(t *testing.T) {
	events := collect(func(tap *Tap) {
		in, out := tap.Stream(trace.ClientToServer), tap.Stream(trace.ServerToClient)
		for _, b := range []byte(`{"id":1,"method":"ping"}` + "\r\n\n") {
			_, _ = in.Write([]byte{b})
		}
		_, _ = out.Write([]byte(`{"id":1,"result":{}}`)) // no trailing newline
		out.Flush()
	})
	want := []trace.Type{trace.TypeSession, trace.TypeRequest, trace.TypeCall, trace.TypeEnd}
	if len(events) != len(want) {
		t.Fatalf("got %+v", events)
	}
	for i, e := range events {
		if e.Type != want[i] {
			t.Errorf("event %d: %s, want %s", i, e.Type, want[i])
		}
		if e.Session == "" || e.Session != events[0].Session {
			t.Errorf("event %d has session %q", i, e.Session)
		}
	}
}

func TestOversizedLineIsReportedAndStreamRecovers(t *testing.T) {
	events := collect(func(tap *Tap) {
		out := tap.Stream(trace.ServerToClient)
		chunk := make([]byte, 1<<20)
		for range maxLine>>20 + 1 {
			_, _ = out.Write(chunk)
		}
		_, _ = fmt.Fprint(out, "\n"+`{"method":"notifications/message"}`+"\n")
	})
	if len(events) != 4 || events[1].Reason != inspect.ReasonOversized || events[2].Type != trace.TypeNotification {
		t.Fatalf("got %+v", events)
	}
	if events[1].RequestBytes != maxLine+1<<20 {
		t.Errorf("size = %d", events[1].RequestBytes)
	}
}

// A stuck sink must cost inspection coverage, never proxy throughput.
func TestSlowSinkDropsInsteadOfBlocking(t *testing.T) {
	release := make(chan struct{})
	var end trace.Event
	tap := New("server", inspect.Options{}, func(e trace.Event) {
		if e.Type == trace.TypeAnomaly {
			<-release
		}
		end = e
	})
	out := tap.Stream(trace.ServerToClient)
	line := append(make([]byte, 8<<20), '\n')
	for range 20 { // 160 MiB: more than the queue holds
		_, _ = out.Write(line)
	}
	close(release)
	tap.Close(0)
	if end.Type != trace.TypeEnd || end.Dropped == 0 {
		t.Fatalf("want an end event reporting drops, got %+v", end)
	}
}
