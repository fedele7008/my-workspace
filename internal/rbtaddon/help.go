package rbtaddon

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/pkg/addonsdk"
)

// This file is how the add-on explains itself: the wrapper's help (real rbt's own
// help, then what the wrapper adds), the overview of the verbs command and the
// CommandSpec of each verb group, so a mistaken word gets the same three-line
// usage error as every other command (03.2 D-01..D-10).

// isHelpWord reports whether w is one of the three ways to ask for help.
func isHelpWord(w string) bool { return w == "-h" || w == "--help" || w == "help" }

// wrapperHelp is `rbt -h`, `rbt --help` and `rbt help`: real rbt's own help first,
// then a section for what the wrapper adds, so the wrapper never hides what rbt
// can do (RESEARCH Pitfall 6, D-01). Real rbt runs as a waited child on the one
// word the user typed; its status is ignored, because help must exit 0, and when
// rbt is not on PATH only the section is printed and nothing goes to stderr. It
// runs only on an explicit help request, never at init or on Tab (T-04-36).
func (a *App) wrapperHelp(arg string) int {
	heading := false
	if path, err := findRealRbt(); err == nil {
		a.launched = true
		if _, _, err := runChildFn(path, []string{"rbt", arg}, os.Environ(), false); err == nil {
			heading = true
		}
	}
	a.wrapperSection(a.Stdout, heading)
	return 0
}

// wrapperSection writes what the wrapper adds to rbt: the usage line, its verbs,
// its flags and the way to the original rbt. With heading set (real rbt's help
// came before it) it opens with the line that says where rbt's help ends.
func (a *App) wrapperSection(w io.Writer, heading bool) {
	rbt := a.name("rbt")
	if heading {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "added by my-workspace:")
	}
	fmt.Fprintf(w, "usage: %s [--profile NAME | -P NAME] [--no-profile] [--dry-run] <rbt command> [args]\n\n", rbt)
	fmt.Fprintf(w, "%s applies your rbt profile to every rbt command and adds these:\n", rbt)
	writeVerbLines(w, rbt, sortedSubcommands())
	fmt.Fprintln(w)
	fmt.Fprintln(w, "wrapper flags (taken out before rbt sees the line):")
	fmt.Fprintln(w, "  --profile NAME, -P NAME  use this rbt profile for this call")
	fmt.Fprintln(w, "  --no-profile             add no profile options to this call")
	fmt.Fprintln(w, "  --dry-run                show the rbt command line and run nothing")
	fmt.Fprintln(w, "  --bug ID                 file the post under this bug; repeat or use commas (post and update)")
	fmt.Fprintln(w, "  --no-bugs                no bug IDs from the saved record or the branch this time (post and update)")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "the original rbt: %s\n", a.Ctx.OriginalName("rbt"))
}

// sortedSubcommands is the registered verbs in name order.
func sortedSubcommands() []subcommand {
	scs := slices.Clone(subcommands)
	slices.SortFunc(scs, func(x, y subcommand) int { return strings.Compare(x.names[0], y.names[0]) })
	return scs
}

// writeVerbLines writes one line per verb: `  <name> <verb>  summary`, aligned.
func writeVerbLines(w io.Writer, name string, scs []subcommand) {
	width := 0
	words := make([]string, len(scs))
	for i, sc := range scs {
		words[i] = name + " " + sc.names[0]
		width = max(width, len(words[i]))
	}
	for i, sc := range scs {
		line := fmt.Sprintf("  %-*s  %s", width, words[i], sc.summaryText())
		if len(sc.names) > 1 {
			line += " (also: " + strings.Join(sc.names[1:], ", ") + ")"
		}
		fmt.Fprintln(w, line)
	}
}

// reviewOverview writes `review -h`: the verbs under the user's name for the
// command, each with its one-line summary, and the name they also work under.
func (a *App) reviewOverview(w io.Writer) {
	review := a.name("review")
	fmt.Fprintf(w, "usage: %s <verb> [args]\n\n", review)
	fmt.Fprintln(w, "verbs:")
	writeVerbLines(w, review, sortedSubcommands())
	fmt.Fprintln(w)
	fmt.Fprintf(w, "these also work as %s <verb>\n", a.name("rbt"))
}

// reviewSpec is the verbs command's own spec: it has no flags, so any word that is
// no verb is a usage error.
func reviewSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Summary:  "review profiles, links, bugs and aliases",
		Usage:    "<verb> [args]",
		Examples: []string{"profile ls", "alias add 4567 p72-fix", "update p72-fix"},
		Flags:    pflag.NewFlagSet("review", pflag.ContinueOnError),
		MaxArgs:  -1,
	}
}

// groupSpec is the CommandSpec of a verb group (profile, alias, bug): its usage
// line and the sub-verbs it has. The group's help is its overview, which says what
// each sub-verb does; the spec is what an unknown sub-verb or flag is reported
// with.
func groupSpec(group string) addonsdk.CommandSpec {
	usage, subs := group+" [args]", ""
	switch group {
	case "profile":
		usage, subs = "profile [add|ls|use|edit|rm] [args]", "add, ls, use, edit, rm"
	case "alias":
		usage, subs = "alias <add|ls|edit|rm> [args]", "add, ls, edit, rm"
	case "bug":
		usage, subs = "bug <add|ls|show|edit|rm> [args]", "add, ls, show, edit, rm"
	}
	return addonsdk.CommandSpec{
		Sub:     group,
		Summary: group + " sub-verbs: " + subs,
		Usage:   usage,
		Flags:   pflag.NewFlagSet(group, pflag.ContinueOnError),
		MaxArgs: -1,
	}
}

// unknownWord is the usage error of a word that is no sub-verb: a flag when it
// starts with "-", else an unknown sub-verb. The word is sanitised by UsageError.
func unknownWord(w string) error {
	if strings.HasPrefix(w, "-") {
		return fmt.Errorf("unknown flag %q", w)
	}
	return fmt.Errorf("unknown sub-verb %q", w)
}

// groupUsage reports an unknown word of a verb group as its usage error (exit 2).
func (a *App) groupUsage(group, word string) int {
	return groupSpec(group).UsageError(a.Stderr, a.Ctx, a.cmdID(), unknownWord(word))
}
