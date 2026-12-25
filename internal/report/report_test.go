package report

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jdqniel/mcp-tap/internal/stats"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestRenderGolden(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	agg := stats.New()
	if skipped, err := trace.Read(f, agg.Add); err != nil || skipped != 0 {
		t.Fatalf("skipped=%d err=%v", skipped, err)
	}
	var b strings.Builder
	if err := Render(&b, agg.Summary(), 3); err != nil {
		t.Fatal(err)
	}

	golden := filepath.Join("testdata", "session.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("report changed (go test ./internal/report -update to accept)\ngot:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestRenderEmpty(t *testing.T) {
	var b strings.Builder
	if err := Render(&b, stats.New().Summary(), 10); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "0 calls") {
		t.Errorf("got:\n%s", b.String())
	}
}

func TestRenderNeutralizesEscapeSequences(t *testing.T) {
	agg := stats.New()
	agg.Add(trace.Event{Type: trace.TypeServer, ServerName: "\x1b]0;owned\a"})
	agg.Add(trace.Event{Type: trace.TypeCall, Method: "tools/call", Tool: "\x1b[2Jx", Status: trace.StatusToolError, ErrorMessage: "\x1b[31mred"})
	var b strings.Builder
	if err := Render(&b, agg.Summary(), 10); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(b.String(), "\x1b\a") {
		t.Errorf("control characters reached the terminal: %q", b.String())
	}
}
