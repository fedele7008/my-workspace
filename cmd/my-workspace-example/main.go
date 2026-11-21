// Command my-workspace-example is the bookmark-jumper add-on that doubles as the
// protocol conformance fixture. It imports only the public contract
// (pkg/protocol, pkg/addonsdk) plus internal/yamlio, the module's leaf YAML
// codec, so it cannot hide a protocol gap.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	ready := "1"
	os.Exit(addonsdk.Main(protocol.Manifest{
		Protocol: protocol.Version,
		Name:     "example",
		Version:  version,
		Summary:  "bookmark jumper (conformance add-on)",
		Commands: []protocol.Command{{ID: "go", DefaultName: "bm", Summary: "jump to a bookmark"}},
		// D-21: a static init directive, applied in every new shell.
		Init: protocol.InitSpec{Directives: []protocol.Directive{
			{Op: protocol.OpExport, Name: "MW_EXAMPLE_READY", Value: &ready},
		}},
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
	verb, rest := args[0], args[1:]
	switch verb {
	case "go":
		if len(rest) != 1 {
			break
		}
		return verbGo(ctx, rest[0])
	case "forget":
		if len(rest) != 0 {
			break
		}
		return report(ctx.Unset("MW_EXAMPLE_LAST"))
	case "path", "unpath":
		if len(rest) != 1 {
			break
		}
		return verbPath(ctx, verb, rest[0])
	case "emit":
		return verbEmit(ctx, rest)
	case "list":
		if len(rest) != 0 {
			break
		}
		return verbList(ctx)
	}
	fmt.Fprintln(os.Stderr, usage)
	return 1
}

const usage = "example: usage: go <bookmark> | forget | path <bookmark> | unpath <bookmark> | emit [--exit N] <line>... | list"

func report(err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "example: %v\n", err)
		return 1
	}
	return 0
}

// resolve maps a bookmark name to its directory, expanding a leading ~.
func resolve(ctx addonsdk.Context, name string) (string, error) {
	cfg, err := load(ctx.AddonConfig)
	if err != nil {
		return "", err
	}
	target, ok := cfg.Bookmarks[name]
	if !ok {
		return "", fmt.Errorf("no bookmark %q", name)
	}
	if target == "~" || strings.HasPrefix(target, "~/") {
		target = filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(target, "~"))
	}
	return target, nil
}

func verbGo(ctx addonsdk.Context, name string) int {
	target, err := resolve(ctx, name)
	if err != nil {
		return report(err)
	}
	if err := ctx.Cd(target); err != nil {
		return report(err)
	}
	return report(ctx.Export("MW_EXAMPLE_LAST", name))
}

// verbPath puts a bookmark's directory on the live PATH (path) or takes it off
// again (unpath).
func verbPath(ctx addonsdk.Context, verb, name string) int {
	target, err := resolve(ctx, name)
	if err != nil {
		return report(err)
	}
	if verb == "path" {
		return report(ctx.PathPrepend(target))
	}
	return report(ctx.PathRemove(target))
}

// verbEmit pushes each argument onto the directive channel verbatim, then exits
// with the status given by --exit (default 0). It lets conformance tests send
// arbitrary batches, valid or not, through the real channel.
func verbEmit(ctx addonsdk.Context, args []string) int {
	code := 0
	if len(args) >= 2 && args[0] == "--exit" {
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 0 || n > 255 {
			fmt.Fprintf(os.Stderr, "example: bad --exit value %q\n", args[1])
			return 1
		}
		code, args = n, args[2:]
	}
	for _, line := range args {
		if err := ctx.AppendRaw(line); err != nil {
			return report(err)
		}
	}
	return code
}

// verbList prints name<TAB>path for every bookmark, sorted by name.
func verbList(ctx addonsdk.Context) int {
	cfg, err := load(ctx.AddonConfig)
	if err != nil {
		return report(err)
	}
	names := make([]string, 0, len(cfg.Bookmarks))
	for n := range cfg.Bookmarks {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Printf("%s\t%s\n", n, cfg.Bookmarks[n])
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
