// Command mcp-tap is a transparent stdio proxy and live inspector for MCP
// servers.
package main

import (
	"os"

	"github.com/jdqniel/mcp-tap/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
