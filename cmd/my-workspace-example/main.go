// Command my-workspace-example is the bookmark-jumper add-on that doubles as the
// protocol conformance fixture. It imports only the public contract
// (pkg/protocol, pkg/addonsdk) plus internal/yamlio, the module's leaf YAML
// codec, so it cannot hide a protocol gap.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

var version = "0.1.0"

// exampleConfig is example.yaml, owned by this add-on (CONF-02).
type exampleConfig struct {
	Schema    int               `yaml:"schema"`
	Bookmarks map[string]string `yaml:"bookmarks"`
}

func main() {
	os.Exit(addonsdk.Main(protocol.Manifest{
		Protocol: protocol.Version,
		Name:     "example",
		Version:  version,
		Summary:  "bookmark jumper (conformance add-on)",
		Commands: []protocol.Command{{ID: "go", DefaultName: "bm", Summary: "jump to a bookmark"}},
	}, run))
}

func run(ctx addonsdk.Context, cmdID string, args []string) int {
	if cmdID != "go" {
		fmt.Fprintf(os.Stderr, "example: unknown command id %q\n", cmdID)
		return 2
	}
	if len(args) != 2 || args[0] != "go" {
		fmt.Fprintln(os.Stderr, "example: usage: go <bookmark>")
		return 1
	}
	cfg, err := load(ctx.AddonConfig)
	if err != nil {
		fmt.Fprintf(os.Stderr, "example: %v\n", err)
		return 1
	}
	target, ok := cfg.Bookmarks[args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "example: no bookmark %q\n", args[1])
		return 1
	}
	if target == "~" || strings.HasPrefix(target, "~/") {
		target = filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(target, "~"))
	}
	if err := ctx.Cd(target); err != nil {
		fmt.Fprintf(os.Stderr, "example: %v\n", err)
		return 1
	}
	if err := ctx.Export("MW_EXAMPLE_LAST", args[1]); err != nil {
		fmt.Fprintf(os.Stderr, "example: %v\n", err)
		return 1
	}
	return 0
}

func load(path string) (exampleConfig, error) {
	var cfg exampleConfig
	if path == "" {
		return cfg, fmt.Errorf("%s is unset", protocol.EnvAddonConfig)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read example.yaml: %w", err)
	}
	if err := yamlio.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse example.yaml: %w", err)
	}
	return cfg, nil
}
