# mcp-tap

> **Archived. This tool is now [`mcp-check tap`](https://github.com/jdqniel/mcp-check#watching-live-traffic-mcp-check-tap).**

[![CI](https://github.com/jdqniel/mcp-tap/actions/workflows/ci.yml/badge.svg)](https://github.com/jdqniel/mcp-tap/actions/workflows/ci.yml)

`tcpdump` for stdio [MCP](https://modelcontextprotocol.io) servers. Inspect every JSON-RPC call, latency, error, and tool-schema token cost without touching the server.

```sh
go install github.com/jdqniel/mcp-tap/cmd/mcp-tap@latest
```

![Live view: token cost per tool and recent calls with latency and errors](docs/live-view.png)

## Usage

Prefix any stdio MCP server command with `mcp-tap [flags] --`:

```sh
mcp-tap --log trace.jsonl --ui :8787 -- npx -y @modelcontextprotocol/server-everything
```

In an MCP client config (use `which mcp-tap` if your client doesn't inherit `PATH`):

```json
{
  "mcpServers": {
    "everything": {
      "command": "mcp-tap",
      "args": ["--log", "/tmp/everything.jsonl", "--ui", ":8787", "--",
               "npx", "-y", "@modelcontextprotocol/server-everything"]
    }
  }
}
```

| Flag | Effect |
| --- | --- |
| `--log <file>` | Append JSONL trace (`0600`) |
| `--ui <addr>` | Serve embedded live UI (`:8787` binds loopback; specify host to expose) |
| `--payloads` | Record params & results (omitted by default to avoid leaking secrets) |
| `--quiet` | Suppress per-call stderr output |

### Live stderr

```
[mcp-tap] → initialize                       ok           4.3ms     146B
[mcp-tap] → tools/list                       ok           0.4ms    2.0KB
[mcp-tap] → tools/call search_docs           ok           159ms     110B
[mcp-tap] → tools/call update_index          tool_error   0.4ms     119B  index unavailable: update_index
[mcp-tap] → resources/list                   rpc_error    0.3ms      93B  Method not found: resources/list
[mcp-tap] 7 calls, 2 errors, p95 159ms, 4 tools ≈ 447 tokens
```

`→` client request · `←` server request (e.g. sampling).

### Reports

```console
$ mcp-tap report trace.jsonl
mock-docs 1.2.0 (MCP 2025-06-18)
7 calls over 1.9s, 2 errors (28.6%), p50 0.4ms, p95 159ms

Slowest tools
  TOOL          CALLS  ERRORS    P50    P95    MAX  AVG RESPONSE
  search_docs       2       0  151ms  159ms  159ms          109B
  update_index      1       1  0.4ms  0.4ms  0.4ms          119B
  echo              1       0  0.2ms  0.2ms  0.2ms           91B

Heaviest tool definitions
  TOOL             TOKENS  SHARE  DESCRIPTION  SCHEMA  CALLS
  update_index        259    58%           39     217      1
  search_docs         107    24%           41      63      2
  delete_document      52    12%           17      31      0
  echo                 29     6%            6      22      1
  Total ≈ 447 tokens for 4 tools (4 chars/token) · Never called: 1 of 4 (≈ 52 tokens)

Errors
  CALL            COUNT  KIND        MESSAGE
  update_index        1  tool error  index unavailable: update_index
  resources/list      1  rpc -32601  Method not found: resources/list
```

Supports `--top <n>`, `--json`, and plain `jq` queries on the JSONL trace:

```sh
jq -r 'select(.type == "call" and .latency_ms > 1000) | "\(.tool // .method) \(.latency_ms)"' trace.jsonl
```

## Design guarantees

- **Zero-copy transparency:** forwards bytes unmodified (including malformed JSON), relays signals, stderr, and exit codes.
- **Non-blocking:** inspection runs off a bounded background queue; if overwhelmed, it drops inspection events and reports the count rather than stalling traffic.
- **Private by default:** only metadata and error messages are logged unless `--payloads` is set.
- **Zero dependencies:** Go standard library only; embedded UI needs no JS build step.
- **Scope:** stdio transport only (no HTTP/SSE). Tested on Linux & macOS; compiles on Windows.

```
client ──stdin──▶ ┌─────────┐ ──▶ server
       ◀─stdout── │  proxy  │ ◀──
                  └────┬────┘
                       │ copy
                 tap ▶ inspect ▶ trace ─┬▶ stderr
                                        ├▶ JSONL ▶ mcp-tap report
                                        └▶ embedded live UI
```

## Development

```sh
make check   # fmt, vet, lint, race tests, build (Go 1.24+)
make demo    # live UI against a mock server
```

Invariants and module boundaries: [AGENTS.md](AGENTS.md). License: [MIT](LICENSE).
