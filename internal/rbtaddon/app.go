package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// App is one invocation of the add-on: the protocol context, the output streams
// and the process environment.
type App struct {
	Ctx            addonsdk.Context
	Stdout, Stderr io.Writer
	Home, StateDir string
	// Getenv reads the process environment; a test replaces it.
	Getenv func(string) string
	// launched is set once real rbt has been started (or its start was attempted),
	// so a fault afterwards never starts it a second time.
	launched bool
	// repoAsked, repo and repoNote memoise currentRepo for the one call this App is.
	repoAsked bool
	repo      *protocol.RepoProfile
	repoNote  string
}

// subcommand is one verb of `review <verb> ...`, which the rbt wrapper mirrors.
// Each verb file registers itself from init(), so adding a verb never edits this
// file.
type subcommand struct {
	names   []string // the first is the canonical name
	summary string
	run     func(a *App, args []string) int
	// spec builds a fresh CommandSpec whose flags are bound to throwaway values,
	// so flag completion can list them without running the handler. Nil for a verb
	// that has no spec.
	spec func() addonsdk.CommandSpec
}

var subcommands []subcommand

func register(sc subcommand) { subcommands = append(subcommands, sc) }

func findSubcommand(name string) (subcommand, bool) {
	for _, sc := range subcommands {
		if slices.Contains(sc.names, name) {
			return sc, true
		}
	}
	return subcommand{}, false
}

// summaryText is the verb's one-line description: the spec's Summary when it has
// a spec, else its own summary field.
func (sc subcommand) summaryText() string {
	if sc.spec != nil {
		return sc.spec().Summary
	}
	return sc.summary
}

// newApp builds the App for ctx.
func newApp(ctx addonsdk.Context, stdout, stderr io.Writer) (*App, error) {
	home := os.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return nil, errors.New("HOME must be set to an absolute path")
	}
	if ctx.AddonConfig == "" {
		return nil, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	return &App{Ctx: ctx, Stdout: stdout, Stderr: stderr, Home: home, StateDir: ctx.StateDir, Getenv: os.Getenv}, nil
}

// name is the user's name for the command id (their init's function name; the
// manifest default or the id without one). Every message that tells the user what
// to type or who is speaking builds its text from it, never from a literal default.
func (a *App) name(id string) string { return a.Ctx.CommandName(id) }

// Run is the add-on's run handler: cmdID rbt is the wrapper, cmdID review holds
// the tool's own verbs.
func Run(ctx addonsdk.Context, cmdID string, args []string) int {
	return run(ctx, cmdID, args, os.Stdout, os.Stderr)
}

func run(ctx addonsdk.Context, cmdID string, args []string, stdout, stderr io.Writer) int {
	if cmdID != "rbt" && cmdID != "review" {
		fmt.Fprintf(stderr, "%s: unknown command id %q\n", ctx.CommandName("rbt"), cmdID)
		return 2
	}
	// The core sets MW_COMMAND_ID to the same id; a caller without it (a test, a
	// hand-started add-on) still gets messages that name the command that ran.
	ctx.CommandID = cmdID
	a, err := newApp(ctx, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", ctx.CommandName(cmdID), err)
		if cmdID == "rbt" {
			// A problem with the add-on's own setup never costs the user their rbt
			// call: say so and run real rbt with the arguments unchanged.
			a = &App{Ctx: ctx, Stdout: stdout, Stderr: stderr, Getenv: os.Getenv}
			fmt.Fprintf(stderr, "%s: running rbt unchanged\n", ctx.CommandName(cmdID))
			return a.passthrough(args)
		}
		return 1
	}
	if cmdID == "rbt" {
		return a.safeWrap(args)
	}
	return a.review(args)
}

// review runs the verbs command: no verb prints the overview and exits 2, a
// registered verb runs, a help word prints the overview and exits 0, anything
// else is a usage error naming the word.
func (a *App) review(args []string) int {
	name := a.name("review")
	if len(args) == 0 {
		a.printOverview(a.Stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		a.printOverview(a.Stdout)
		return 0
	}
	if sc, ok := findSubcommand(args[0]); ok {
		return sc.run(a, args[1:])
	}
	fmt.Fprintf(a.Stderr, "%s %s: unknown verb; run '%s' for the list\n", name, matcher.Sanitize(args[0]), name)
	return 2
}

// printOverview writes the verbs under the user's name for the command, each with
// its one-line summary.
func (a *App) printOverview(w io.Writer) {
	review := a.name("review")
	scs := slices.Clone(subcommands)
	slices.SortFunc(scs, func(x, y subcommand) int { return strings.Compare(x.names[0], y.names[0]) })
	fmt.Fprintf(w, "usage: %s <verb> [args]\n\n", review)
	fmt.Fprintln(w, "verbs:")
	width := 0
	words := make([]string, len(scs))
	for i, sc := range scs {
		words[i] = review + " " + sc.names[0]
		width = max(width, len(words[i]))
	}
	for i, sc := range scs {
		line := fmt.Sprintf("  %-*s  %s", width, words[i], sc.summaryText())
		if len(sc.names) > 1 {
			line += " (also: " + strings.Join(sc.names[1:], ", ") + ")"
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "every verb also works under the %s command\n", a.name("rbt"))
}
