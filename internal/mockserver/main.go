// Command mockserver is a scripted stdio MCP server used by the end-to-end
// tests and the README demo. It answers requests concurrently, so responses can
// arrive out of order, as they do with real servers.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   any             `json:"error,omitempty"`
}

type object = map[string]any

var (
	stdout sync.Mutex
	wg     sync.WaitGroup
)

func main() {
	fmt.Fprintln(os.Stderr, "mockserver: ready")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 32<<20)
	for in.Scan() {
		var m message
		if json.Unmarshal(in.Bytes(), &m) != nil || m.ID == nil || m.Method == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			handle(m)
		}()
	}
	wg.Wait()
	if len(os.Args) > 1 && os.Args[1] == "--fail" {
		os.Exit(3)
	}
}

func handle(m message) {
	reply := message{JSONRPC: "2.0", ID: m.ID}
	switch m.Method {
	case "initialize":
		reply.Result = object{
			"protocolVersion": "2025-06-18",
			"capabilities":    object{"tools": object{}},
			"serverInfo":      object{"name": "mock-docs", "version": "1.2.0"},
		}
	case "tools/list":
		reply.Result = object{"tools": tools}
	case "tools/call":
		reply.Result = call(m.Params)
	default:
		reply.Error = object{"code": -32601, "message": "Method not found: " + m.Method}
	}
	b, err := json.Marshal(reply)
	if err != nil {
		panic(err)
	}
	stdout.Lock()
	defer stdout.Unlock()
	fmt.Printf("%s\n", b)
}

func call(params json.RawMessage) any {
	var p struct {
		Name      string `json:"name"`
		Arguments struct {
			Text string `json:"text"`
		} `json:"arguments"`
	}
	_ = json.Unmarshal(params, &p)
	switch p.Name {
	case "search_docs":
		time.Sleep(150 * time.Millisecond)
		return text("3 matches for "+p.Arguments.Text, false)
	case "echo":
		return text(p.Arguments.Text, false)
	default:
		return text("index unavailable: "+p.Name, true)
	}
}

func text(s string, isError bool) object {
	return object{"content": []object{{"type": "text", "text": s}}, "isError": isError}
}

func str(description string) object {
	return object{"type": "string", "description": description}
}

func list(description string) object {
	return object{"type": "array", "items": object{"type": "string"}, "description": description}
}

var tools = []object{
	{
		"name":        "echo",
		"description": "Return the given text.",
		"inputSchema": object{"type": "object", "properties": object{"text": str("Text to return")}},
	},
	{
		"name":        "search_docs",
		"description": "Full-text search over the documentation. Returns the best matching sections with a relevance score, a snippet, and a stable link that can be passed to other tools.",
		"inputSchema": object{"type": "object", "required": []string{"text"}, "properties": object{
			"text":  str("Search terms. Quote a phrase to match it exactly."),
			"limit": object{"type": "integer", "minimum": 1, "maximum": 50, "default": 10, "description": "Maximum number of results"},
		}},
	},
	{
		"name":        "update_index",
		"description": "Rebuild the search index. Use after adding, moving or deleting documents, or when search results look stale. Rebuilding is incremental unless full is set.",
		"inputSchema": object{"type": "object", "properties": object{
			"full":    object{"type": "boolean", "default": false, "description": "Discard the existing index and start over"},
			"include": list("Glob patterns for the files to index, relative to the documentation root"),
			"exclude": list("Glob patterns for files to skip; applied after include"),
			"analyzer": object{"type": "object", "description": "Text analysis settings", "properties": object{
				"language":  object{"type": "string", "enum": []string{"en", "es", "fr", "de", "pt", "ja"}, "description": "Stemming language"},
				"stopwords": list("Words to ignore in addition to the language defaults"),
				"synonyms":  object{"type": "object", "additionalProperties": object{"type": "array", "items": object{"type": "string"}}, "description": "Map of a term to the terms it should also match"},
			}},
		}},
	},
	{
		"name":        "delete_document",
		"description": "Remove a document from the index. The source file is left untouched.",
		"inputSchema": object{"type": "object", "required": []string{"path"}, "properties": object{"path": str("Path of the document to remove")}},
	},
}
