//go:build !windows

package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type recorder struct{ bytes.Buffer }

func (*recorder) Flush() {}

func run(t *testing.T, stdin io.Reader, stdout io.Writer, command ...string) (code int, requests, responses *recorder, err error) {
	t.Helper()
	requests, responses = &recorder{}, &recorder{}
	code, err = Run(context.Background(), Config{
		Command: command, Stdin: stdin, Stdout: stdout, Stderr: io.Discard,
		Requests: requests, Responses: responses,
	})
	return code, requests, responses, err
}

// Arbitrary binary data, not just valid JSON, must survive untouched.
func TestRelaysBytesVerbatim(t *testing.T) {
	t.Parallel()
	want := make([]byte, 3<<20+17)
	_, _ = rand.Read(want)
	var stdout bytes.Buffer
	code, requests, responses, err := run(t, bytes.NewReader(want), &stdout, "cat")
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	for name, got := range map[string][]byte{
		"stdout": stdout.Bytes(), "observed requests": requests.Bytes(), "observed responses": responses.Bytes(),
	} {
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from input (%d bytes, want %d)", name, len(got), len(want))
		}
	}
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	for script, want := range map[string]int{"exit 0": 0, "exit 7": 7, "kill -TERM $$": 143} {
		code, _, _, err := run(t, strings.NewReader(""), io.Discard, "sh", "-c", script)
		if err != nil || code != want {
			t.Errorf("%q: code=%d err=%v, want %d", script, code, err, want)
		}
	}
	code, _, _, err := run(t, strings.NewReader(""), io.Discard, "mcp-tap-no-such-command")
	if err == nil || code != 127 {
		t.Errorf("missing command: code=%d err=%v", code, err)
	}
}

func TestReturnsWhenServerExitsWhileClientIsIdle(t *testing.T) {
	t.Parallel()
	stdin, w := io.Pipe() // never written, never closed
	defer func() { _ = w.Close() }()
	var stdout bytes.Buffer
	code, _, _, err := run(t, stdin, &stdout, "sh", "-c", "echo bye; exit 3")
	if err != nil || code != 3 || stdout.String() != "bye\n" {
		t.Fatalf("code=%d err=%v stdout=%q", code, err, stdout.String())
	}
}

func TestDoesNotHangOnGrandchildHoldingStdout(t *testing.T) {
	t.Parallel()
	start := time.Now()
	var stdout bytes.Buffer
	code, _, _, err := run(t, strings.NewReader(""), &stdout, "sh", "-c", "sleep 8 & echo done")
	if err != nil || code != 0 || stdout.String() != "done\n" {
		t.Fatalf("code=%d err=%v stdout=%q", code, err, stdout.String())
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Errorf("took %v", d)
	}
}

type slowWriter struct{ bytes.Buffer }

func (w *slowWriter) Write(p []byte) (int, error) {
	time.Sleep(100 * time.Millisecond)
	return w.Buffer.Write(p)
}

// Output still buffered when the server exits belongs to the client.
func TestDrainsToSlowClientAfterExit(t *testing.T) {
	t.Parallel()
	var stdout slowWriter
	_, _, _, err := run(t, strings.NewReader(""), &stdout, "sh", "-c", "head -c 60000 /dev/zero; exit 0")
	if err != nil || stdout.Len() != 60000 {
		t.Fatalf("got %d bytes, err=%v", stdout.Len(), err)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("client gone") }

func TestServerStopsWhenClientGoesAway(t *testing.T) {
	t.Parallel()
	stdin, w := io.Pipe()
	defer func() { _ = w.Close() }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _, _ = run(t, stdin, brokenWriter{}, "yes")
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("server kept running with no client")
	}
}

func TestContextCancelKillsServer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	code, err := Run(ctx, Config{
		Command: []string{"sleep", "8"}, Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
		Requests: &recorder{}, Responses: &recorder{},
	})
	if err != nil || code != 137 {
		t.Fatalf("code=%d err=%v", code, err)
	}
}
