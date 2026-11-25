// Command my-workspace-rbt is the rbt add-on: the rbt wrapper and review aliases.
// The logic lives in internal/rbtaddon; this is the entrypoint.
package main

import (
	"os"

	"my-workspace/internal/rbtaddon"
	"my-workspace/pkg/addonsdk"
)

var version = "dev"

func main() {
	os.Exit(addonsdk.MainFull(rbtaddon.Manifest(version), rbtaddon.Handlers()))
}
