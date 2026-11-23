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
	usage string   // legacy usage text of a subcommand registered without a spec
	// summary is the one-line description in the overview (`rp -h`) of a
	// subcommand registered without a spec; with a spec the overview uses
	// spec().Summary, so the text is written once.
	summary string
	run     func(a *App, args []string) int
	// spec builds a fresh CommandSpec whose flags are bound to throwaway values,
	// so flag completion can list them without running the handler. The handler
	// builds its own spec through the same constructor. Nil for a subcommand not
	// yet converted to a spec.
	spec func() addonsdk.CommandSpec
}

var subcommands []subcommand

// topUsage turns a sub-command's spec into the legacy usage text of its
// registration. The overview (printUsage) no longer prints it: it is built from
// the user's names and the spec's Summary.
func topUsage(spec addonsdk.CommandSpec) string {
	return defaultRepoName + " " + spec.Usage + "\n                        " + spec.Summary
}

// defaultRepoName is the repo command's default name, used only by topUsage's
// legacy text.
const defaultRepoName = "repo"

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
		fmt.Fprintf(stderr, "%s: unknown command id %q\n", ctx.CommandName("repo"), cmdID)
		return 2
	}
	if cmdID == "repo" && len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || addonsdk.HelpRequested(args)) {
		printUsage(stdout, ctx)
		return 0
	}
	// The core sets MW_COMMAND_ID to the same id; a caller without it (a test, a
	// hand-started add-on) still gets messages that name the command that ran.
	ctx.CommandID = cmdID
	a, err := newApp(ctx, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", ctx.CommandName(cmdID), err)
		return 1
	}
	interruptName = a.name(cmdID) // D-04: an interrupted form names the user's command
	if cmdID == "repo" && len(args) > 0 {
		if sc, ok := findSubcommand(args[0]); ok {
			return sc.run(a, args[1:])
		}
	}
	return a.jump(args)
}

// summaryText is the sub-command's one-line description: the spec's Summary
// when it has a spec, else its own summary field.
func (sc subcommand) summaryText() string {
	if sc.spec != nil {
		return sc.spec().Summary
	}
	return sc.summary
}

// printUsage writes the overview of the repo command (`rp -h`): every
// sub-command under the user's name for it with its one-line summary, and how to
// jump with the repo name and the jump name (D-01, D-04). The names come from ctx.
func printUsage(w io.Writer, ctx addonsdk.Context) {
	repo, jump := ctx.CommandName("repo"), ctx.CommandName("jump")
	scs := slices.Clone(subcommands)
	slices.SortFunc(scs, func(x, y subcommand) int { return strings.Compare(x.names[0], y.names[0]) })
	fmt.Fprintf(w, "usage: %s <sub-command> [args]  or  %s <alias|dir>[/sub/dir]\n\n", repo, repo)
	fmt.Fprintln(w, "sub-commands:")
	width := 0
	words := make([]string, len(scs))
	for i, sc := range scs {
		words[i] = repo + " " + sc.names[0]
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
	fmt.Fprintln(w, "jump:")
	fmt.Fprintf(w, "  %s <alias>\n", repo)
	fmt.Fprintf(w, "  %s <alias>\n", jump)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "run '%s <sub-command> -h' for its options\n", repo)
}

// load reads the profiles and prints the store's warnings to stderr.
func (a *App) load() ([]Profile, error) {
	ps, warns, err := a.Store.Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s: %s\n", a.invoked(), matcher.Sanitize(w))
	}
	return ps, err
}

// name is the user's name for the command id (their init's function name; the
// manifest default or the id without one). Every message that tells the user
// what to type or who is speaking builds its text from it, never from a literal
// default (D-04).
func (a *App) name(id string) string { return a.Ctx.CommandName(id) }

// prefix is "<name of repo> <sub>": the words a message about the sub-command
// starts with and a copy-paste hint is made of, in the user's names.
func (a *App) prefix(sub string) string { return a.name("repo") + " " + sub }

// errRepo writes "<repo command's name>: <message>" to stderr through errf, so
// every argument is sanitised. The message states its own newline.
func (a *App) errRepo(format string, args ...any) {
	a.errf("%s: "+format, append([]any{a.name("repo")}, args...)...)
}

// errSub writes "<repo command's name> <sub>: <message>" to stderr through errf.
func (a *App) errSub(sub, format string, args ...any) {
	a.errf("%s: "+format, append([]any{a.prefix(sub)}, args...)...)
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
