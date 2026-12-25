// Package report renders a session summary for the terminal.
package report

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jdqniel/mcp-tap/internal/stats"
	"github.com/jdqniel/mcp-tap/internal/termtext"
	"github.com/jdqniel/mcp-tap/internal/trace"
)

const (
	maxName    = 40
	maxMessage = 70
)

// Render writes s to w, listing at most top rows per table.
func Render(w io.Writer, s stats.Summary, top int) error {
	var b strings.Builder
	header(&b, s)
	var tools, other []stats.Group
	for _, g := range s.Groups {
		if g.Tool != "" {
			tools = append(tools, g)
		} else {
			other = append(other, g)
		}
	}
	latency(&b, "Slowest tools", "TOOL", tools, top)
	latency(&b, "Other requests", "METHOD", other, top)
	schemas(&b, s, top)
	failures(&b, s, top)
	anomalies(&b, s)
	_, err := io.WriteString(w, b.String())
	return err
}

// OneLine is the summary printed when a live session ends.
func OneLine(s stats.Summary) string {
	line := plural(s.Calls, "call") + ", " + plural(s.Errors, "error")
	if s.Calls > 0 {
		line += ", p95 " + termtext.Millis(s.Latency.P95)
	}
	if s.ToolsListed {
		line += fmt.Sprintf(", %s ≈ %s tokens", plural(len(s.Tools), "tool"), termtext.Count(s.ToolTokens))
	}
	if s.Dropped > 0 {
		line += fmt.Sprintf(" (%s not inspected: tap fell behind)", plural(s.Dropped, "message"))
	}
	return line
}

func header(b *strings.Builder, s stats.Summary) {
	name := "unknown server"
	switch {
	case s.ServerName != "":
		name = s.ServerName
	case s.Command != "":
		name = s.Command
	}
	b.WriteString(termtext.Clean(name, maxName))
	if s.ServerVersion != "" {
		b.WriteString(" " + termtext.Clean(s.ServerVersion, maxName))
	}
	if s.Protocol != "" {
		fmt.Fprintf(b, " (MCP %s)", termtext.Clean(s.Protocol, maxName))
	}
	fmt.Fprintf(b, "\n%s over %s", plural(s.Calls, "call"), s.Last.Sub(s.Started).Round(100*time.Millisecond))
	if s.Sessions > 1 {
		fmt.Fprintf(b, " in %d sessions", s.Sessions)
	}
	fmt.Fprintf(b, ", %s (%.1f%%)", plural(s.Errors, "error"), s.ErrorRate*100)
	if s.Calls > 0 {
		fmt.Fprintf(b, ", p50 %s, p95 %s", termtext.Millis(s.Latency.P50), termtext.Millis(s.Latency.P95))
	}
	b.WriteString("\n")
	if s.Cancelled > 0 {
		fmt.Fprintf(b, "%s cancelled by the requester\n", plural(s.Cancelled, "call"))
	}
	if n := s.Unanswered + len(s.InFlight); n > 0 {
		fmt.Fprintf(b, "%s never got a response\n", plural(n, "call"))
	}
}

func latency(b *strings.Builder, title, label string, groups []stats.Group, top int) {
	if len(groups) == 0 {
		return
	}
	t := table{columns: []column{{label, true}, {"CALLS", false}, {"ERRORS", false}, {"P50", false}, {"P95", false}, {"MAX", false}, {"AVG RESPONSE", false}}}
	for _, g := range groups[:min(top, len(groups))] {
		name := g.Tool
		if name == "" {
			name = g.Method
		}
		name = termtext.Clean(name, maxName)
		if g.Direction == trace.ServerToClient {
			name += " (from server)"
		}
		t.add(name, termtext.Count(g.Calls), termtext.Count(g.Errors),
			termtext.Millis(g.Latency.P50), termtext.Millis(g.Latency.P95), termtext.Millis(g.Latency.Max),
			termtext.Bytes(g.ResponseBytes/g.Calls))
	}
	heading(b, title, len(t.rows), len(groups))
	t.write(b)
}

func schemas(b *strings.Builder, s stats.Summary, top int) {
	if !s.ToolsListed {
		b.WriteString("\nNo tools/list response in this trace, so there are no schema costs to show.\n")
		return
	}
	t := table{columns: []column{{"TOOL", true}, {"TOKENS", false}, {"SHARE", false}, {"DESCRIPTION", false}, {"SCHEMA", false}, {"CALLS", false}}}
	for _, c := range s.Tools[:min(top, len(s.Tools))] {
		share := 100 * float64(c.Total) / float64(max(s.ToolTokens, 1))
		t.add(termtext.Clean(c.Name, maxName), termtext.Count(c.Total), fmt.Sprintf("%.0f%%", share),
			termtext.Count(c.Description), termtext.Count(c.Schema), termtext.Count(c.Calls))
	}
	heading(b, "Heaviest tool definitions", len(t.rows), len(s.Tools))
	t.write(b)
	fmt.Fprintf(b, "  Total ≈ %s tokens for %s, estimated at 4 characters per token\n",
		termtext.Count(s.ToolTokens), plural(len(s.Tools), "tool"))
	if n, tok := s.UnusedTools(); n > 0 {
		fmt.Fprintf(b, "  Never called: %d of %d, ≈ %s tokens\n", n, len(s.Tools), termtext.Count(tok))
	}
}

func failures(b *strings.Builder, s stats.Summary, top int) {
	if len(s.Failures) == 0 {
		return
	}
	type failure struct{ name, kind, message string }
	counts := make(map[failure]int)
	var order []failure
	for _, e := range s.Failures {
		f := failure{e.Tool, "tool error", e.ErrorMessage}
		if e.Tool == "" {
			f.name = e.Method
		}
		if e.Status == trace.StatusRPCError {
			f.kind = fmt.Sprintf("rpc %d", e.ErrorCode)
		}
		if counts[f] == 0 {
			order = append(order, f)
		}
		counts[f]++
	}
	slices.SortStableFunc(order, func(x, y failure) int { return counts[y] - counts[x] })

	t := table{columns: []column{{"CALL", true}, {"COUNT", false}, {"KIND", true}, {"MESSAGE", true}}}
	for _, f := range order[:min(top, len(order))] {
		t.add(termtext.Clean(f.name, maxName), termtext.Count(counts[f]), f.kind, termtext.Clean(f.message, maxMessage))
	}
	heading(b, "Errors", len(t.rows), len(order))
	t.write(b)
	if s.Errors > len(s.Failures) {
		fmt.Fprintf(b, "  Grouped from the last %d of %s errors\n", len(s.Failures), termtext.Count(s.Errors))
	}
}

func anomalies(b *strings.Builder, s stats.Summary) {
	if len(s.Anomalies) == 0 && s.Dropped == 0 {
		return
	}
	b.WriteString("\nProtocol problems\n")
	for _, reason := range slices.Sorted(maps.Keys(s.Anomalies)) {
		fmt.Fprintf(b, "  %d × %s\n", s.Anomalies[reason], termtext.Clean(reason, maxMessage))
	}
	if s.Dropped > 0 {
		fmt.Fprintf(b, "  %d × forwarded but not inspected (tap fell behind)\n", s.Dropped)
	}
}

func heading(b *strings.Builder, title string, shown, total int) {
	b.WriteString("\n" + title)
	if shown < total {
		fmt.Fprintf(b, " (top %d of %d)", shown, total)
	}
	b.WriteString("\n")
}

func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return termtext.Count(n) + " " + noun
}

type column struct {
	name string
	left bool // align left instead of right
}

type table struct {
	columns []column
	rows    [][]string
}

func (t *table) add(cells ...string) { t.rows = append(t.rows, cells) }

func (t *table) write(b *strings.Builder) {
	head := make([]string, len(t.columns))
	for i, c := range t.columns {
		head[i] = c.name
	}
	lines := append([][]string{head}, t.rows...)

	widths := make([]int, len(t.columns))
	for _, cells := range lines {
		for i, cell := range cells {
			widths[i] = max(widths[i], utf8.RuneCountInString(cell))
		}
	}
	for _, cells := range lines {
		var line strings.Builder
		for i, cell := range cells {
			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(cell))
			if t.columns[i].left {
				line.WriteString("  " + cell + pad)
			} else {
				line.WriteString("  " + pad + cell)
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " ") + "\n")
	}
}
