// Package tap connects the proxy's data path to inspection without letting
// inspection slow the data path down.
package tap

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"github.com/jdqniel/mcp-tap/internal/inspect"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

const (
	// maxLine bounds the memory spent reassembling one message.
	maxLine = 16 << 20
	// maxQueued bounds messages waiting for inspection.
	maxQueued = 64 << 20
)

// Sink consumes events. Sinks run in order on one goroutine.
type Sink func(trace.Event)

// Tap reassembles lines from proxied chunks and inspects them in the
// background. Lines are queued in the order Stream.Write saw them; as long as
// the proxy calls Write before forwarding, a request is always inspected before
// its response.
type Tap struct {
	inspector *inspect.Inspector
	emit      func(trace.Event)
	done      chan struct{}

	mu      sync.Mutex
	wake    *sync.Cond
	queue   []frame
	queued  int // bytes in queue
	dropped int
	closed  bool
}

type frame struct {
	from trace.Direction
	line []byte
	size int // exceeds len(line) when the line was too large to keep
	at   time.Time
}

// New starts a tap on a server launched as command.
func New(command string, opts inspect.Options, sinks ...Sink) *Tap {
	id := make([]byte, 4)
	_, _ = rand.Read(id) // never fails; see crypto/rand
	session := hex.EncodeToString(id)

	t := &Tap{done: make(chan struct{})}
	t.wake = sync.NewCond(&t.mu)
	t.emit = func(e trace.Event) {
		e.Session = session
		e.Time = e.Time.UTC()
		for _, sink := range sinks {
			sink(e)
		}
	}
	t.inspector = inspect.New(opts, t.emit)
	t.emit(trace.Event{Type: trace.TypeSession, Time: time.Now(), Version: trace.Version, Command: command})
	go t.loop()
	return t
}

// Stream returns a writer for one direction of traffic.
func (t *Tap) Stream(from trace.Direction) *Stream {
	return &Stream{tap: t, from: from}
}

// Close waits for queued traffic to be inspected and ends the session. Streams
// must not be written to afterwards; late writes are ignored.
func (t *Tap) Close(exitCode int) {
	t.mu.Lock()
	t.closed = true
	t.wake.Signal()
	t.mu.Unlock()
	<-t.done

	now := time.Now()
	t.inspector.Close(now)
	t.emit(trace.Event{Type: trace.TypeEnd, Time: now, ExitCode: &exitCode, Dropped: t.dropped})
}

func (t *Tap) push(f frame) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if t.queued+len(f.line) > maxQueued {
		t.dropped++
		return
	}
	t.queued += len(f.line)
	t.queue = append(t.queue, f)
	t.wake.Signal()
}

func (t *Tap) loop() {
	defer close(t.done)
	for {
		t.mu.Lock()
		for len(t.queue) == 0 && !t.closed {
			t.wake.Wait()
		}
		batch := t.queue
		t.queue, t.queued = nil, 0
		t.mu.Unlock()
		if len(batch) == 0 {
			return
		}
		for _, f := range batch {
			if f.size > len(f.line) {
				t.inspector.Oversized(f.from, f.size, f.at)
			} else {
				t.inspector.Line(f.from, f.line, f.at)
			}
		}
	}
}

// Stream splits one direction of traffic into lines. It implements io.Writer
// and never fails or blocks.
type Stream struct {
	tap  *Tap
	from trace.Direction
	buf  []byte
	size int // bytes in the current line, including any not kept in buf
}

// Write observes a chunk. The chunk is copied, so the caller may reuse p.
func (s *Stream) Write(p []byte) (int, error) {
	n := len(p)
	now := time.Now()
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			s.add(p)
			return n, nil
		}
		s.add(p[:i])
		s.flush(now)
		p = p[i+1:]
	}
}

// Flush submits a final line that had no trailing newline.
func (s *Stream) Flush() { s.flush(time.Now()) }

func (s *Stream) add(p []byte) {
	s.size += len(p)
	if s.size > maxLine {
		s.buf = nil
		return
	}
	s.buf = append(s.buf, p...)
}

func (s *Stream) flush(at time.Time) {
	if s.size > 0 {
		s.tap.push(frame{from: s.from, line: s.buf, size: s.size, at: at})
	}
	s.buf, s.size = nil, 0
}
