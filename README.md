# mcp-tap

[![CI](https://github.com/jdqniel/mcp-tap/actions/workflows/ci.yml/badge.svg)](https://github.com/jdqniel/mcp-tap/actions/workflows/ci.yml)

`tcpdump` for [MCP](https://modelcontextprotocol.io) servers. Put it in front of any stdio server to see every call, how long it took, and how many tokens each tool definition adds to your context window.

```sh
go install github.com/jdqniel/mcp-tap/cmd/mcp-tap@latest
```

![Live view: token cost per tool, followed by recent calls with latency and errors](docs/live-view.png)

## Why

An MCP client and a stdio server talk over a private pipe. When a tool is slow, fails quietly or never answers, you can't see it. You also can't log to stdout from the server, because stdout is the protocol.

There is a hidden cost too. Clients commonly put the definitions of a server's tools into the model's context, whether or not the model ever calls them. mcp-tap shows what each one costs and which ones you never use.

## Usage

Put `mcp-tap [flags] --` before the command that starts your server:

```sh
mcp-tap --log trace.jsonl --ui :8787 -- npx -y @modelcontextprotocol/server-everything
```

In an MCP client's configuration, that becomes:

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

Desktop clients may not inherit your shell's `PATH`. If the server doesn't start, use the absolute path that `which mcp-tap` prints.

| Flag | Effect |
| --- | --- |
| `--log <file>` | Append a JSONL trace to a file |
| `--ui <addr>` | Serve the live view. `:8787` binds to loopback only; give a host to expose it |
| `--payloads` | Include params and results in the trace. They may contain secrets |
| `--quiet` | Do not print calls to stderr |

### On stderr

Each call is printed as it finishes, next to the server's own logs:

```
[mcp-tap] → initialize                       ok           4.3ms     146B
[mcp-tap] → tools/list                       ok           0.4ms    2.0KB
[mcp-tap] → tools/call search_docs           ok           159ms     110B
[mcp-tap] → tools/call update_index          tool_error   0.4ms     119B  index unavailable: update_index
[mcp-tap] → resources/list                   rpc_error    0.3ms      93B  Method not found: resources/list
[mcp-tap] 7 calls, 2 errors, p95 159ms, 4 tools ≈ 447 tokens
```

`→` is a request from the client. `←` is one from the server, such as sampling.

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
  Total ≈ 447 tokens for 4 tools, estimated at 4 characters per token
  Never called: 1 of 4, ≈ 52 tokens

Errors
  CALL            COUNT  KIND        MESSAGE
  update_index        1  tool error  index unavailable: update_index
  resources/list      1  rpc -32601  Method not found: resources/list
```

(The table for requests other than tool calls is left out here.)

`--top <n>` sets the rows per table and `--json` prints the same numbers for scripts. Restarted servers append to the same trace, and the report covers all of its sessions. Use one trace file per server.

The trace is plain JSONL, so `jq` works on it as well:

```sh
jq -r 'select(.type == "call" and .latency_ms > 1000) | "\(.tool // .method) \(.latency_ms)"' trace.jsonl
```

## What to expect

- **Transparent.** Bytes are forwarded unmodified, including invalid ones. The server's stderr and exit code pass through, and signals are relayed.
- **Out of the way.** Inspection runs on a copy in the background. If it falls behind, mcp-tap skips inspecting messages and says how many. Traffic is not held back.
- **Private by default.** Traces hold names, sizes, timings and error messages. Arguments and results are only written with `--payloads`. Trace files are created readable by you alone.
- **Token counts are estimates.** They use 4 characters per token over each tool's name, description and input schema. That is good for comparing tools; the exact number depends on your model and on how your client formats tools.
- **Stdio only.** Servers that use the HTTP transport are not supported.
- **Platforms.** Tested on Linux and macOS. It compiles for Windows but is not tested there.

## Architecture

```
client ──stdin──▶ ┌─────────┐ ──▶ server
       ◀─stdout── │  proxy  │ ◀──
                  └────┬────┘
                       │ copy
                 tap ▶ inspect ▶ trace events ─┬▶ stderr
                                               ├▶ JSONL file ▶ mcp-tap report
                                               └▶ live view
```

| Package | Responsibility |
| --- | --- |
| `internal/proxy` | Child process, byte relay, signals, exit code |
| `internal/tap` | Line splitting and the bounded queue between traffic and inspection |
| `internal/inspect` | Request and response pairing, latency, MCP semantics |
| `internal/trace` | Event model and JSONL format |
| `internal/stats` | Aggregation shared by the report and the live view |
| `internal/tokens` | Token estimates |
| `internal/report`, `internal/ui` | Presentation |

It uses only the Go standard library, and the live view needs no JavaScript build.

## Contributing

```sh
make check   # format, vet, lint, race tests, build
make demo    # live view against a mock server
```

You need Go 1.24 or newer. [AGENTS.md](AGENTS.md) lists the invariants a change has to preserve; it is written for coding agents and is just as useful to people. Please include a test with bug fixes.

## License

[MIT](LICENSE)
