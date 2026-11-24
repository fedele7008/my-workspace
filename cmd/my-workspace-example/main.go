// Command my-workspace-example is the bookmark-jumper add-on that doubles as the
// protocol conformance fixture. It imports only the public contract
// (pkg/protocol, pkg/addonsdk) plus internal/yamlio, the module's leaf YAML
// codec, so it cannot hide a protocol gap.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/pflag"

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
	os.Exit(addonsdk.MainFull(protocol.Manifest{
		Protocol: protocol.Version,
		Name:     "example",
		Version:  version,
		Summary:  "bookmark jumper (conformance add-on)",
		Commands: []protocol.Command{{ID: "go", DefaultName: "bm", Summary: "jump to a bookmark"}},
		// D-10: every verb answers -h, --help and help, and Tab completes the verbs
		// and bookmark names (the SDK adds "complete" by itself).
		Features: []string{protocol.FeatureHelp},
		// D-21: a static init directive, applied in every new shell.
		Init: protocol.InitSpec{Directives: []protocol.Directive{
			{Op: protocol.OpExport, Name: "MW_EXAMPLE_READY", Value: &ready},
		}, Emit: true},
	}, addonsdk.Handlers{Run: run, Init: initDirectives, Complete: complete}))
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

// verb is one word of `bm <verb> ...`: its spec (help, usage errors, flag
// completion) and the handler that runs once the arguments parsed.
type verb struct {
	name string
	spec func() addonsdk.CommandSpec
	run  func(ctx addonsdk.Context, spec addonsdk.CommandSpec, args []string) int
}

// verbs is the whole command, in the order help and Tab list it.
var verbs = []verb{
	{"go", goSpec, func(ctx addonsdk.Context, _ addonsdk.CommandSpec, a []string) int { return verbGo(ctx, a[0]) }},
	{"forget", forgetSpec, func(ctx addonsdk.Context, _ addonsdk.CommandSpec, _ []string) int {
		return report(ctx, ctx.Unset("MW_EXAMPLE_LAST"))
	}},
	{"path", pathSpec, func(ctx addonsdk.Context, _ addonsdk.CommandSpec, a []string) int { return verbPath(ctx, "path", a[0]) }},
	{"unpath", unpathSpec, func(ctx addonsdk.Context, _ addonsdk.CommandSpec, a []string) int {
		return verbPath(ctx, "unpath", a[0])
	}},
	{"emit", emitSpec, verbEmit},
	{"list", listSpec, func(ctx addonsdk.Context, _ addonsdk.CommandSpec, _ []string) int { return verbList(ctx) }},
	{"settings", settingsSpec, func(ctx addonsdk.Context, _ addonsdk.CommandSpec, _ []string) int { return verbSettings(ctx) }},
	{"where", whereSpec, func(ctx addonsdk.Context, _ addonsdk.CommandSpec, _ []string) int { return verbWhere(ctx) }},
}

func findVerb(name string) (verb, bool) {
	for _, v := range verbs {
		if v.name == name {
			return v, true
		}
	}
	return verb{}, false
}

// newSpec builds one verb's CommandSpec. The flag set is fresh on every call, so
// the handler and the completer never share parsed state.
func newSpec(sub, summary, usage string, examples []string, minArgs, maxArgs int) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet(sub, pflag.ContinueOnError)
	// Stop at the first positional: an emitted line is data, whatever it starts with.
	fs.SetInterspersed(false)
	return addonsdk.CommandSpec{Sub: sub, Summary: summary, Usage: usage, Examples: examples, Flags: fs, MinArgs: minArgs, MaxArgs: maxArgs}
}

func goSpec() addonsdk.CommandSpec {
	return newSpec("go", "jump to a bookmark and remember it in MW_EXAMPLE_LAST", "go <bookmark>", []string{"go work"}, 1, 1)
}

func forgetSpec() addonsdk.CommandSpec {
	return newSpec("forget", "unset MW_EXAMPLE_LAST", "forget", []string{"forget"}, 0, 0)
}

func pathSpec() addonsdk.CommandSpec {
	return newSpec("path", "put a bookmark's folder on PATH", "path <bookmark>", []string{"path work"}, 1, 1)
}

func unpathSpec() addonsdk.CommandSpec {
	return newSpec("unpath", "take a bookmark's folder off PATH", "unpath <bookmark>", []string{"unpath work"}, 1, 1)
}

func emitSpec() addonsdk.CommandSpec {
	s := newSpec("emit", "send each line to the directive channel as it is, then exit", "emit [--exit N] <line>...",
		[]string{"emit --exit 3 '{\"op\":\"unset\",\"name\":\"X\"}'"}, 0, -1)
	s.Flags.Int("exit", 0, "exit with this status (0 to 255) after the lines")
	return s
}

func listSpec() addonsdk.CommandSpec {
	return newSpec("list", "list the bookmarks and their folders", "list", []string{"list"}, 0, 0)
}

func settingsSpec() addonsdk.CommandSpec {
	return newSpec("settings", "print the add-on's settings as it received them", "settings", []string{"settings"}, 0, 0)
}

func whereSpec() addonsdk.CommandSpec {
	return newSpec("where", "name the registered repo that holds the current folder", "where", []string{"where"}, 0, 0)
}

// topSpec is the command without a verb: it only carries the text of the
// overview's usage line and of the "unknown verb" error.
func topSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{Usage: "<verb> [args]"}
}

// printOverview writes `bm -h`: every verb under the user's name for the command
// with its one-line summary.
func printOverview(w io.Writer, ctx addonsdk.Context) {
	name := ctx.CommandName("go")
	fmt.Fprintf(w, "usage: %s <verb> [args]\n\n", name)
	fmt.Fprintln(w, "verbs:")
	width := 0
	for _, v := range verbs {
		width = max(width, len(name)+1+len(v.name))
	}
	for _, v := range verbs {
		fmt.Fprintf(w, "  %-*s  %s\n", width, name+" "+v.name, v.spec().Summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "run '%s <verb> -h' for its options\n", name)
}

func run(ctx addonsdk.Context, cmdID string, args []string) int {
	if cmdID != "go" {
		fmt.Fprintf(os.Stderr, "%s: unknown command id %q\n", ctx.CommandName(cmdID), cmdID)
		return 2
	}
	if len(args) == 0 {
		return topSpec().UsageError(os.Stderr, ctx, cmdID, errors.New("missing <verb>"))
	}
	if args[0] == "-h" || args[0] == "--help" || addonsdk.HelpRequested(args) {
		printOverview(os.Stdout, ctx)
		return 0
	}
	v, ok := findVerb(args[0])
	if !ok {
		return topSpec().UsageError(os.Stderr, ctx, cmdID, fmt.Errorf("unknown verb %q", args[0]))
	}
	spec := v.spec()
	rest, code, done := spec.Parse(ctx, cmdID, args[1:], os.Stdout, os.Stderr)
	if done {
		return code
	}
	return v.run(ctx, spec, rest)
}

// complete answers Tab (D-10): the first word completes to the verbs with their
// summaries, the bookmark verbs complete bookmark names described by their
// folder, and flags come from the verb's spec. Everything is data and any problem
// (no example.yaml, a broken one) reads as no candidates, never a message.
func complete(ctx addonsdk.Context, cmdID string, words []string) (protocol.CompleteAnswer, error) {
	none := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if cmdID != "go" || len(words) == 0 {
		return none, nil
	}
	cur := words[len(words)-1]
	if len(words) == 1 {
		var cands []protocol.CompleteCandidate
		for _, v := range verbs {
			if strings.HasPrefix(v.name, cur) {
				cands = append(cands, protocol.CompleteCandidate{Value: v.name, Description: v.spec().Summary})
			}
		}
		if strings.HasPrefix("--help", cur) && strings.HasPrefix(cur, "-") {
			cands = append(cands, protocol.CompleteCandidate{Value: "--help", Description: "show this help"})
		}
		none.Candidates = append(none.Candidates, cands...)
		return none, nil
	}
	v, ok := findVerb(words[0])
	if !ok {
		return none, nil
	}
	arg := addonsdk.ArgSpec{Spec: v.spec()}
	switch v.name {
	case "go", "path", "unpath":
		arg.Positional = func(index int, prefix string) []protocol.CompleteCandidate {
			if index != 0 {
				return nil
			}
			return bookmarkCandidates(ctx, prefix)
		}
		arg.NoSpace = func(string) bool { return false }
	}
	return addonsdk.CompleteArgs(arg, words[1:]), nil
}

// bookmarkCandidates lists the bookmark names that start with prefix, sorted,
// each described by its directory.
func bookmarkCandidates(ctx addonsdk.Context, prefix string) []protocol.CompleteCandidate {
	if ctx.AddonConfig == "" {
		return nil
	}
	cfg, err := load(ctx.AddonConfig)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(cfg.Bookmarks))
	for n := range cfg.Bookmarks {
		if strings.HasPrefix(n, prefix) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	out := make([]protocol.CompleteCandidate, 0, len(names))
	for _, n := range names {
		out = append(out, protocol.CompleteCandidate{Value: n, Description: cfg.Bookmarks[n]})
	}
	return out
}

// report prints err under the user's name for the command and returns 1; nil
// returns 0.
func report(ctx addonsdk.Context, err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", ctx.CommandName("go"), err)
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
		return report(ctx, err)
	}
	if err := ctx.Cd(target); err != nil {
		return report(ctx, err)
	}
	return report(ctx, ctx.Export("MW_EXAMPLE_LAST", name))
}

// verbPath puts a bookmark's directory on the live PATH (path) or takes it off
// again (unpath).
func verbPath(ctx addonsdk.Context, verb, name string) int {
	target, err := resolve(ctx, name)
	if err != nil {
		return report(ctx, err)
	}
	if verb == "path" {
		return report(ctx, ctx.PathPrepend(target))
	}
	return report(ctx, ctx.PathRemove(target))
}

// verbEmit pushes each argument onto the directive channel verbatim, then exits
// with the status given by --exit (default 0). It lets conformance tests send
// arbitrary batches, valid or not, through the real channel.
func verbEmit(ctx addonsdk.Context, spec addonsdk.CommandSpec, args []string) int {
	code, _ := spec.Flags.GetInt("exit")
	if code < 0 || code > 255 {
		return spec.UsageError(os.Stderr, ctx, "go", fmt.Errorf("--exit must be 0 to 255, received %d", code))
	}
	for _, line := range args {
		if err := ctx.AppendRaw(line); err != nil {
			return report(ctx, err)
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
		return report(ctx, err)
	}
	var resp protocol.RepoResolveResponse
	if err := ctx.Query(protocol.CapRepoResolve, protocol.RepoResolveRequest{Path: cwd}, &resp); err != nil {
		return report(ctx, err)
	}
	if !resp.Found || resp.Profile == nil {
		fmt.Fprintf(os.Stderr, "%s: not inside a registered repo\n", ctx.CommandName("go"))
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
		return report(ctx, err)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, ctx.Settings); err != nil {
		return report(ctx, fmt.Errorf("settings: %w", err))
	}
	fmt.Println(buf.String())
	return 0
}

// verbList prints name<TAB>path for every bookmark, sorted by name.
func verbList(ctx addonsdk.Context) int {
	cfg, err := load(ctx.AddonConfig)
	if err != nil {
		return report(ctx, err)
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
