package repoaddon

import (
	"fmt"

	"github.com/spf13/pflag"

	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names: []string{"ls", "list"},
		run:   runLs,
		spec:  lsSpec,
	})
}

// lsSpec is the one definition of `repo ls`: the text of its help and usage
// errors (D-01, D-02). It takes no flag and no argument.
func lsSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:      "ls",
		Summary:  "list every profile (recently used first) with its remote; a mark shows a missing folder",
		Usage:    "ls",
		Examples: []string{"ls"},
		Flags:    pflag.NewFlagSet("ls", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  0,
	}
}

// runLs is `repo ls`: every profile as aligned plain text on stdout, in the D-12
// order the picker uses, the error mark (✗, or x under ASCII symbols) in front of the ones whose directory is missing
// (D-09). The remote is shown with any password masked.
func runLs(a *App, args []string) int {
	if _, code, done := lsSpec().Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr); done {
		return code
	}
	ps, err := a.load()
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	if len(ps) == 0 {
		fmt.Fprintln(a.Stderr, a.noProfilesMsg())
		return 0
	}
	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errRepo("%s\n", w)
	}
	rec, rerr := LoadRecent(a.Ctx.StateDir)
	if rerr != nil {
		a.errRepo("warning: recent.json unreadable, ignoring it\n")
	}
	ordered := Order(ps, rec, a.Home)
	rows := make([][]string, len(ordered))
	marks := make([]string, len(ordered))
	for i, p := range ordered {
		rows[i] = append(CellsFor(p, a.Home, st.Columns), RedactURL(p.Remote))
		if Missing(p, a.Home) {
			marks[i] = a.Ctx.Symbols().Error
		}
	}
	// The picker's columns plus the remote (REPO-07).
	WriteTable(a.Stdout, append(HeaderFor(st.Columns), "remote"), rows, marks)
	return 0
}
