// Command mediagen is an MCP server and CLI for generating images, music,
// sound effects and speech with OpenAI, Google and ElevenLabs, directly or through
// a simple-llm-proxy.
package main

import (
	"os"
	"runtime/debug"

	"github.com/pridkett/mediagen/internal/cli"
	_ "github.com/pridkett/mediagen/internal/providers/all"
)

var version = "dev"

func main() {
	if version == "dev" {
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			version = bi.Main.Version
		}
	}
	os.Exit(cli.Main(os.Args[1:], version))
}
