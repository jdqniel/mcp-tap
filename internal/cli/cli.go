// Package cli implements the mcp-tap command line.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/jdqniel/mcp-tap/internal/inspect"
	"github.com/jdqniel/mcp-tap/internal/proxy"
	"github.com/jdqniel/mcp-tap/internal/report"
	"github.com/jdqniel/mcp-tap/internal/stats"
	"github.com/jdqniel/mcp-tap/internal/tap"
	"github.com/jdqniel/mcp-tap/internal/termtext"
	"github.com/jdqniel/mcp-tap/internal/trace"
	"github.com/jdqniel/mcp-tap/internal/ui"
)

// Version is set at release time with -ldflags.
var Version = ""

const (
	exitFailure = 1
	exitUsage   = 2
)

const usage = `mcp-tap is tcpdump for MCP: it sits between a client and a stdio server,
forwards every byte untouched, and shows what goes over the wire.

Usage:
  mcp-tap [flags] -- <command> [args...]   run a server through the tap
  mcp-tap report [flags] <trace.jsonl>     summarize a recorded session
  mcp-tap --version

Flags:
  --log <file>   append a JSONL trace to file
  --ui <addr>    serve a live view, e.g. --ui :8787 (loopback unless a host is given)
  --payloads     include params and results in the trace; they may contain secrets
  --quiet        do not print calls to stderr

Report flags:
  --top <n>      rows per table (default 10)
  --json         print the summary as JSON

Use "-" as the trace file to read from stdin.
`

// Main runs mcp-tap and returns the process exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "report" {
		return runReport(args[1:], stdin, stdout, stderr)
	}
	return runProxy(args, stdin, stdout, stderr)
}

func newFlagSet(stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("mcp-tap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {} // parse errors are printed alone; --help prints usage
	return fs
}

// parseFailed maps a flag parsing error to output and an exit code.
func parseFailed(err error, stdout, stderr io.Writer) int {
	if errors.Is(err, flag.ErrHelp) {
		_, _ = io.WriteString(stdout, usage)
		return 0
	}
	_, _ = fmt.Fprintln(stderr, `Run "mcp-tap --help" for usage.`)
	return exitUsage
}

func logf(stderr io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(stderr, "[mcp-tap] "+format+"\n", args...)
}

func runProxy(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet(stderr)
	logPath := fs.String("log", "", "")
	uiAddr := fs.String("ui", "", "")
	payloads := fs.Bool("payloads", false, "")
	quiet := fs.Bool("quiet", false, "")
	showVersion := fs.Bool("version", false, "")
	if err := fs.Parse(args); err != nil {
		return parseFailed(err, stdout, stderr)
	}
	if *showVersion {
		_, _ = fmt.Fprintln(stdout, "mcp-tap", version())
		return 0
	}
	command := fs.Args()
	if len(command) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	if *payloads && *logPath == "" {
		logf(stderr, "--payloads has no effect without --log")
	}

	// From here on stdout belongs to the protocol: only proxy.Run may use it.
	agg := stats.New()
	sinks := []tap.Sink{agg.Add}
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			logf(stderr, "cannot open trace: %v", err)
			return exitFailure
		}
		defer func() { _ = f.Close() }()
		sinks = append(sinks, traceSink(f, stderr))
	}
	if *uiAddr != "" {
		server := ui.New()
		// MCP clients restart servers and run several at once, so a busy port
		// is routine and must not take the server down with it.
		if url, err := server.Listen(*uiAddr); err != nil {
			logf(stderr, "live view disabled: %v", err)
		} else {
			logf(stderr, "live view at %s", url)
			defer server.Close()
			sinks = append(sinks, server.Event)
		}
	}
	if !*quiet {
		sinks = append(sinks, consoleSink(stderr))
	}

	// Only the program name is recorded: arguments often carry credentials.
	t := tap.New(filepath.Base(command[0]), inspect.Options{Payloads: *payloads}, sinks...)
	code, err := proxy.Run(context.Background(), proxy.Config{
		Command:   command,
		Stdin:     stdin,
		Stdout:    stdout,
		Stderr:    stderr,
		Requests:  t.Stream(trace.ClientToServer),
		Responses: t.Stream(trace.ServerToClient),
	})
	t.Close(code)
	if err != nil {
		logf(stderr, "cannot start server: %v", err)
	} else if !*quiet {
		logf(stderr, "%s", report.OneLine(agg.Summary()))
	}
	return code
}

// traceSink records events, giving up with a single warning if the disk fails.
func traceSink(w io.Writer, stderr io.Writer) tap.Sink {
	out, failed := trace.NewWriter(w), false
	return func(e trace.Event) {
		if failed {
			return
		}
		if err := out.Write(e); err != nil {
			failed = true
			logf(stderr, "trace stopped: %v", err)
		}
	}
}

func consoleSink(stderr io.Writer) tap.Sink {
	return func(e trace.Event) {
		switch e.Type {
		case trace.TypeCall:
			name := e.Method
			if e.Tool != "" {
				name += " " + e.Tool
			}
			arrow := "→"
			if e.Direction == trace.ServerToClient {
				arrow = "←"
			}
			line := fmt.Sprintf("%s %-32s %-10s %7s %8s", arrow, termtext.Clean(name, 60), e.Status,
				termtext.Millis(e.LatencyMS), termtext.Bytes(e.ResponseBytes))
			if e.ErrorMessage != "" {
				line += "  " + termtext.Clean(e.ErrorMessage, 100)
			}
			logf(stderr, "%s", line)
		case trace.TypeAnomaly:
			who := "client"
			if e.Direction == trace.ServerToClient {
				who = "server"
			}
			logf(stderr, "! %s sent %s (%s)", who, e.Reason, termtext.Bytes(e.RequestBytes))
		}
	}
}

func runReport(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet(stderr)
	top := fs.Int("top", 10, "")
	asJSON := fs.Bool("json", false, "")

	// Accept flags on either side of the file name.
	var files []string
	for {
		if err := fs.Parse(args); err != nil {
			return parseFailed(err, stdout, stderr)
		}
		if fs.NArg() == 0 {
			break
		}
		files, args = append(files, fs.Arg(0)), fs.Args()[1:]
	}
	if len(files) != 1 || *top < 1 {
		_, _ = fmt.Fprintln(stderr, "usage: mcp-tap report [--top n] [--json] <trace.jsonl>")
		return exitUsage
	}

	in := stdin
	if files[0] != "-" {
		f, err := os.Open(files[0])
		if err != nil {
			logf(stderr, "cannot read trace: %v", err)
			return exitFailure
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	agg, events := stats.New(), 0
	skipped, err := trace.Read(in, func(e trace.Event) { agg.Add(e); events++ })
	if err != nil {
		logf(stderr, "cannot read trace: %v", err)
		return exitFailure
	}
	if events == 0 {
		logf(stderr, "%s contains no mcp-tap events", files[0])
		return exitFailure
	}
	if skipped > 0 {
		logf(stderr, "skipped %d unreadable lines", skipped)
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(agg.Summary())
	} else {
		err = report.Render(stdout, agg.Summary(), *top)
	}
	if err != nil {
		logf(stderr, "cannot write report: %v", err)
		return exitFailure
	}
	return 0
}

func version() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
