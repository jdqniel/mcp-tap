package cli_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jdqniel/mcp-tap/internal/stats"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

// These tests run the real binary against a real child process.
var tapBin, serverBin string

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "mcp-tap-e2e")
		if err != nil {
			panic(err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		out, err := exec.Command("go", "build", "-o", dir+string(filepath.Separator),
			"github.com/jdqniel/mcp-tap/cmd/mcp-tap", "github.com/jdqniel/mcp-tap/internal/mockserver").CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "build: %v\n%s", err, out)
			return 1
		}
		ext := ""
		if runtime.GOOS == "windows" {
			ext = ".exe"
		}
		tapBin, serverBin = filepath.Join(dir, "mcp-tap"+ext), filepath.Join(dir, "mockserver"+ext)
		return m.Run()
	}())
}

type result struct {
	stdout, stderr string
	code           int
}

func run(t *testing.T, stdin, bin string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

func readTrace(t *testing.T, path string) []trace.Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var events []trace.Event
	if skipped, err := trace.Read(f, func(e trace.Event) { events = append(events, e) }); err != nil || skipped > 0 {
		t.Fatalf("skipped=%d err=%v", skipped, err)
	}
	return events
}

const session = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_docs","arguments":{"text":"s3cret"}}}
{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"name":"echo","arguments":{"text":"héllo \u2028 <b>"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"update_index"}}
{"jsonrpc":"2.0","id":5,"method":"resources/list"}
`

func sortedLines(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	slices.Sort(lines)
	return lines
}

func TestProxyIsTransparent(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "trace.jsonl")
	direct := run(t, session, serverBin, "--fail")
	tapped := run(t, session, tapBin, "--log", log, "--ui", "127.0.0.1:0", "--", serverBin, "--fail")

	// The mock answers concurrently, so line order varies between runs.
	if !slices.Equal(sortedLines(tapped.stdout), sortedLines(direct.stdout)) {
		t.Errorf("stdout differs\ndirect:\n%s\ntapped:\n%s", direct.stdout, tapped.stdout)
	}
	if direct.code != 3 || tapped.code != direct.code {
		t.Errorf("exit code %d, want %d", tapped.code, direct.code)
	}
	if !strings.Contains(tapped.stderr, direct.stderr) {
		t.Errorf("server's stderr was lost:\n%s", tapped.stderr)
	}
}

func TestTraceAndReport(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "trace.jsonl")
	run(t, session, tapBin, "--log", log, "--quiet", "--", serverBin)

	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("s3cret")) {
		t.Error("trace contains arguments without --payloads")
	}
	if info, err := os.Stat(log); err == nil && runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("trace is readable by others: %v", info.Mode())
	}

	events := readTrace(t, log)
	if first, last := events[0], events[len(events)-1]; first.Type != trace.TypeSession || last.Type != trace.TypeEnd {
		t.Errorf("trace runs from %s to %s", first.Type, last.Type)
	}
	for _, e := range events {
		if e.Type == trace.TypeCall && e.Tool == "search_docs" && (e.LatencyMS < 150 || e.LatencyMS > 5000) {
			t.Errorf("search_docs waits 150ms but was measured at %vms", e.LatencyMS)
		}
	}

	var s stats.Summary
	out := run(t, "", tapBin, "report", log, "--json")
	if err := json.Unmarshal([]byte(out.stdout), &s); err != nil {
		t.Fatalf("%v\n%s", err, out.stderr)
	}
	if s.ServerName != "mock-docs" || s.Calls != 6 || s.Errors != 2 || s.Notifications != 1 || len(s.Anomalies) != 0 {
		t.Errorf("summary: %+v", s)
	}
	if s.Groups[0].Tool != "search_docs" {
		t.Errorf("slowest call is %+v", s.Groups[0])
	}
	if len(s.Tools) != 4 || s.Tools[0].Name != "update_index" || s.Tools[0].Total < 100 {
		t.Errorf("heaviest tool: %+v", s.Tools)
	}

	text := run(t, "", tapBin, "report", "--top", "2", log)
	for _, want := range []string{"mock-docs 1.2.0", "Slowest tools (top 2 of 3)", "Heaviest tool definitions (top 2 of 4)", "index unavailable", "rpc -32601", "Never called: 1 of 4"} {
		if !strings.Contains(text.stdout, want) {
			t.Errorf("report lacks %q:\n%s", want, text.stdout)
		}
	}
}

func TestPayloadsFlag(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "trace.jsonl")
	run(t, session, tapBin, "--log", log, "--payloads", "--", serverBin)
	raw, _ := os.ReadFile(log)
	if !bytes.Contains(raw, []byte("s3cret")) {
		t.Error("--payloads did not record arguments")
	}
}

func TestLiveView(t *testing.T) {
	t.Parallel()
	cmd := exec.Command(tapBin, "--ui", ":0", "--", serverBin)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	var url string
	for lines := bufio.NewScanner(stderr); url == "" && lines.Scan(); {
		url = regexp.MustCompile(`http://127\.0\.0\.1:\d+`).FindString(lines.Text())
	}
	if url == "" {
		t.Fatal("no live view address on stderr")
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()

	// A full round trip proves the session is live while the UI is queried.
	_, _ = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: 5 * time.Second}
	var tools int
	for deadline := time.Now().Add(5 * time.Second); tools == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		resp, err := client.Get(url + "/api/state")
		if err != nil {
			t.Fatal(err)
		}
		var st struct{ Summary stats.Summary }
		err = json.NewDecoder(resp.Body).Decode(&st)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		tools = len(st.Summary.Tools)
	}
	if tools != 4 {
		t.Errorf("live view shows %d tools, want 4", tools)
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Errorf("exit after client closed stdin: %v", err)
	}
}

func TestTerminationIsForwardedAndTraced(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("no SIGTERM on Windows")
	}
	log := filepath.Join(t.TempDir(), "trace.jsonl")
	cmd := exec.Command(tapBin, "--log", log, "--", serverBin)
	stdin, _ := cmd.StdinPipe()
	defer func() { _ = stdin.Close() }()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n")
	if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 143 {
		t.Errorf("exit code %d, want 143", code)
	}
	events := readTrace(t, log)
	if last := events[len(events)-1]; last.Type != trace.TypeEnd || *last.ExitCode != 143 {
		t.Errorf("trace was cut short: %+v", last)
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "Usage:"},
		{[]string{"--nope"}, 2, "not defined: -nope"},
		{[]string{"--", "mcp-tap-no-such-command"}, 127, "cannot start server"},
		{[]string{"--log", t.TempDir(), "--", serverBin}, 1, "cannot open trace"},
		{[]string{"report"}, 2, "usage: mcp-tap report"},
		{[]string{"report", "missing.jsonl"}, 1, "cannot read trace"},
	}
	for _, tt := range tests {
		got := run(t, "", tapBin, tt.args...)
		if got.code != tt.code || !strings.Contains(got.stderr, tt.want) || got.stdout != "" {
			t.Errorf("%v: %+v, want code %d and %q on stderr", tt.args, got, tt.code, tt.want)
		}
	}
	busy := run(t, session, tapBin, "--ui", "256.0.0.1:1", "--", serverBin)
	if busy.code != 0 || strings.Count(busy.stdout, "\n") != 6 {
		t.Errorf("an unusable --ui address broke the proxy: %+v", busy)
	}
}
