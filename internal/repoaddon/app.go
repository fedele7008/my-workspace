package repoaddon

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
)

// App is one invocation of the add-on: the protocol context, the output streams
// and the profile store.
type App struct {
	Ctx            addonsdk.Context
	Stdout, Stderr io.Writer
	Home           string
	Store          *Store
	// quietJump is set by jump from addons.repo.settings.quiet_jump (D-12):
	// the "→ name (path)" line is not printed.
	quietJump bool
}

// subcommand is one word of `repo <word> ...`. Each subcommand file registers
// itself from init(), so adding a subcommand never edits this file.
type subcommand struct {
	names []string // the first is the canonical name
	usage string   // one or more usage lines, printed by `repo help`
	run   func(a *App, args []string) int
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

// newApp builds the App for ctx.
func newApp(ctx addonsdk.Context, stdout, stderr io.Writer) (*App, error) {
	home := os.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return nil, errors.New("HOME must be set to an absolute path")
	}
	if ctx.AddonConfig == "" {
		return nil, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	return &App{
		Ctx:    ctx,
		Stdout: stdout,
		Stderr: stderr,
		Home:   home,
		Store:  &Store{Path: ctx.AddonConfig, Home: home},
	}, nil
}

// Run is the add-on's run handler: cmdID repo dispatches a registered
// subcommand or jumps; cmdID jump always jumps.
func Run(ctx addonsdk.Context, cmdID string, args []string) int {
	return run(ctx, cmdID, args, os.Stdout, os.Stderr)
}

func run(ctx addonsdk.Context, cmdID string, args []string, stdout, stderr io.Writer) int {
	if cmdID != "repo" && cmdID != "jump" {
		fmt.Fprintf(stderr, "repo: unknown command id %q\n", cmdID)
		return 2
	}
	if cmdID == "repo" && len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		printUsage(stdout)
		return 0
	}
	// The core sets MW_COMMAND_ID to the same id; a caller without it (a test, a
	// hand-started add-on) still gets messages that name the command that ran.
	ctx.CommandID = cmdID
	a, err := newApp(ctx, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "repo: %v\n", err)
		return 1
	}
	if cmdID == "repo" && len(args) > 0 {
		if sc, ok := findSubcommand(args[0]); ok {
			return sc.run(a, args[1:])
		}
	}
	return a.jump(args)
}

func printUsage(w io.Writer) {
	scs := slices.Clone(subcommands)
	slices.SortFunc(scs, func(x, y subcommand) int { return strings.Compare(x.names[0], y.names[0]) })
	fmt.Fprintln(w, "usage:")
	for _, sc := range scs {
		for _, line := range strings.Split(strings.TrimRight(sc.usage, "\n"), "\n") {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
	fmt.Fprintln(w, "  repo <alias|dir>        jump to a profile")
	fmt.Fprintln(w, "  rj <alias|dir>          jump to a profile")
	fmt.Fprintln(w, "  repo help               show this help")
}

// load reads the profiles and prints the store's warnings to stderr.
func (a *App) load() ([]Profile, error) {
	ps, warns, err := a.Store.Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "repo: %s\n", matcher.Sanitize(w))
	}
	return ps, err
}

// errf writes one message to stderr. Every string and error argument is passed
// through matcher.Sanitize first, so a directory name, path or stored value that
// carries an escape sequence reaches the terminal without it (T-02-13). Use it
// for every message that interpolates anything not fixed in the source, so a new
// message cannot forget to sanitise (WR-04).
func (a *App) errf(format string, args ...any) {
	clean := make([]any, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			clean[i] = matcher.Sanitize(v)
		case error:
			clean[i] = matcher.Sanitize(v.Error())
		default:
			clean[i] = arg
		}
	}
	fmt.Fprintf(a.Stderr, format, clean...)
}
