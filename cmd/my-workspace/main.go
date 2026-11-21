// Command my-workspace is the core of the personal workspace helper.
package main

import (
	"os"

	"my-workspace/internal/cli"
)

// version is overridden at release time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	cli.Version = version
	os.Exit(cli.Main())
}
