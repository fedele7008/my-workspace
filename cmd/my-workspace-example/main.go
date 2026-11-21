// Command my-workspace-example is the bookmark-jumper add-on that doubles as the
// protocol conformance fixture. It imports only the public contract
// (pkg/protocol, pkg/addonsdk) plus internal/yamlio, the module's leaf YAML
// codec, so it cannot hide a protocol gap.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

var version = "0.1.0"

// exampleConfig is example.yaml, owned by this add-on (CONF-02).
type exampleConfig struct {
	Schema    int               `yaml:"schema"`
	Bookmarks map[string]string `yaml:"bookmarks"`
	// BinDirs are absolute or ~/ directories __init puts on every new shell's
	// PATH (D-21).
	BinDirs []string `yaml:"bin_dirs"`
	// InitMode is a conformance knob that makes __init misbehave on purpose, so
	// the real add-on exercises every D-21 failure path: hang, garbage, fail or
	// cd. Empty is normal behaviour.
	InitMode string `yaml:"init_mode"`
}

func main() {
	ready := "1"
	os.Exit(addonsdk.MainWithInit(protocol.Manifest{
		Protocol: protocol.Version,
		Name:     "example",
		Version:  version,
		Summary:  "bookmark jumper (conformance add-on)",
		Commands: []protocol.Command{{ID: "go", DefaultName: "bm", Summary: "jump to a bookmark"}},
		// D-21: a static init directive, applied in every new shell.
		Init: protocol.InitSpec{Directives: []protocol.Directive{
			{Op: protocol.OpExport, Name: "MW_EXAMPLE_READY", Value: &ready},
		}, Emit: true},
	}, run, initDirectives))
}

// initDirectives answers __init: one path_prepend per bin_dirs entry, plus the
// misbehaviour init_mode asks for. An absent example.yaml means no directives,
// not an error: the add-on works with no configuration.
func initDirectives(ctx addonsdk.Context, _ string) ([]protocol.Directive, error) {
	if ctx.AddonConfig == "" {
		return nil, nil
	}
	if _, err := os.Stat(ctx.AddonConfig); os.IsNotExist(err) {
		return nil, nil
	}
	cfg, err := load(ctx.AddonConfig)
	if err != nil {
		return nil, err
	}
	switch cfg.InitMode {
	case "":
	case "hang":
		time.Sleep(30 * time.Second)
	case "garbage":
		fmt.Println("this is not json")
		os.Exit(0)
	case "fail":
		os.Exit(3)
	case "cd":
		return []protocol.Directive{{Op: protocol.OpCd, Path: "/"}}, nil
	default:
		return nil, fmt.Errorf("unknown init_mode %q", cfg.InitMode)
	}
	var ds []protocol.Directive
	for _, d := range cfg.BinDirs {
		if d == "~" || strings.HasPrefix(d, "~/") {
			d = filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(d, "~"))
		}
		ds = append(ds, protocol.Directive{Op: protocol.OpPathPrepend, Path: d})
	}
	return ds, nil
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
	case "settings":
		if len(rest) != 0 {
			break
		}
		return verbSettings(ctx)
	case "where":
		if len(rest) != 0 {
			break
		}
		return verbWhere(ctx)
	}
	fmt.Fprintln(os.Stderr, usage)
	return 1
}

const usage = "example: usage: go <bookmark> | forget | path <bookmark> | unpath <bookmark> | emit [--exit N] <line>... | list | settings | where"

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

// verbWhere asks the core which registered repo contains the working directory
// (repo.resolve) and prints `<alias or dir><TAB><subpath>`. It is the
// conformance consumer of ADDON-05: it never reads repo.yaml, it asks the core.
func verbWhere(ctx addonsdk.Context) int {
	cwd, err := os.Getwd()
	if err != nil {
		return report(err)
	}
	var resp protocol.RepoResolveResponse
	if err := ctx.Query(protocol.CapRepoResolve, protocol.RepoResolveRequest{Path: cwd}, &resp); err != nil {
		return report(err)
	}
	if !resp.Found || resp.Profile == nil {
		fmt.Fprintln(os.Stderr, "example: not inside a registered repo")
		return 1
	}
	name := resp.Profile.Alias
	if name == "" {
		name = resp.Profile.Dir
	}
	fmt.Printf("%s\t%s\n", name, resp.Subpath)
	return 0
}

// exampleSettings is the one setting the example add-on knows (D-22).
type exampleSettings struct {
	Label string `json:"label"`
}

// verbSettings decodes the add-on's settings through the SDK, reports its
// unknown-key warnings on stderr and prints the settings it received, compact,
// on stdout.
func verbSettings(ctx addonsdk.Context) int {
	var s exampleSettings
	warns, err := addonsdk.DecodeSettings(ctx.Settings, "example", &s)
	for _, w := range warns {
		fmt.Fprintf(os.Stderr, "example: %s\n", w)
	}
	if err != nil {
		return report(err)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, ctx.Settings); err != nil {
		return report(fmt.Errorf("settings: %w", err))
	}
	fmt.Println(buf.String())
	return 0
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
