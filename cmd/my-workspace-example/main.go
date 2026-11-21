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
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 1
	}
	switch args[0] {
	case "go":
		return verbGo(ctx, args[1:])
	case "forget":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, usage)
			return 1
		}
		return report(ctx.Unset("MW_EXAMPLE_LAST"))
	}
	fmt.Fprintln(os.Stderr, usage)
	return 1
}

const usage = "example: usage: go <bookmark> | forget"

func report(err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "example: %v\n", err)
		return 1
	}
	return 0
}

func verbGo(ctx addonsdk.Context, args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, usage)
		return 1
	}
	cfg, err := load(ctx.AddonConfig)
	if err != nil {
		fmt.Fprintf(os.Stderr, "example: %v\n", err)
		return 1
	}
	target, ok := cfg.Bookmarks[args[0]]
	if !ok {
		fmt.Fprintf(os.Stderr, "example: no bookmark %q\n", args[0])
		return 1
	}
	if target == "~" || strings.HasPrefix(target, "~/") {
		target = filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(target, "~"))
	}
	if err := ctx.Cd(target); err != nil {
		fmt.Fprintf(os.Stderr, "example: %v\n", err)
		return 1
	}
	return report(ctx.Export("MW_EXAMPLE_LAST", args[0]))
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
