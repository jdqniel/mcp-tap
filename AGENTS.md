# mcp-tap

Transparent stdio proxy and inspector for MCP servers. Go standard library only.

## Commands

- `make check`: gofmt, vet, golangci-lint, race tests, build. A change is done when this passes.
- `go test ./internal/cli`: end-to-end; builds the real binary and runs it against `internal/mockserver`.
- `go test ./internal/report -update`: accept a deliberate change to the report layout, then review the golden diff.
- `make demo`: live view on http://127.0.0.1:8787 against the mock server; paste JSON-RPC on stdin.

## Data flow

```
client stdin  ─▶ proxy.pump ─▶ server stdin        bytes, verbatim
client stdout ◀─ proxy.pump ◀─ server stdout
                     │ copy, before forwarding
                     ▼
                 tap.Stream    splits lines, queues (bounded)
                     ▼         one goroutine from here on
              inspect.Inspector   correlates, times, extracts
                     ▼
                trace.Event ─▶ trace.Writer (JSONL), console, ui, stats
mcp-tap report:  trace.Read ─▶ stats.Aggregator ─▶ report.Render
```

`trace.Event` is the contract between the two halves. `stats` is the only place that computes numbers, so the UI, the exit line and the report agree.

## Invariants

1. **Stdout belongs to the protocol.** In proxy mode only `proxy.Run` writes to it. Everything mcp-tap says goes to stderr.
2. **Forward the original bytes.** The proxy relays invalid JSON, partial lines and CRLF as they came. Parsing happens on a copy.
3. **Inspection yields to traffic.** `Observer.Write` never blocks or fails. Under pressure the tap drops inspection and reports the count.
4. **Observe, then forward.** Queue order depends on it: a request must be inspected before its response.
5. **Key pending requests by requester and id.** Client and server number their requests independently, and `1` differs from `"1"`.
6. **Payloads are opt-in.** Params and results reach the trace only with `--payloads`, and the UI never. Only the server's program name is recorded, because its arguments may hold credentials. Error messages are always recorded.
7. **Server text is hostile.** Pass it through `termtext.Clean` for the terminal and `textContent` in the browser.
8. **Observability failures are survivable.** A busy UI port or a full disk warns on stderr and the proxy carries on. The exception is a `--log` file that cannot be opened, which fails before the server starts.

## Conventions

- Adding an event field is compatible. Changing the meaning of an existing one requires bumping `trace.Version`.
- The UI is plain HTML, CSS and JS under `internal/ui/static`, embedded at build time. The CSP forbids inline scripts, inline styles and external requests.
- Time comes in as an argument in `inspect`, which keeps its tests exact and instant.
- Fix a bug with a test that fails first, at the lowest layer that shows it. Behavior visible to a client also gets an end-to-end test.
