package repoaddon

import (
	"fmt"
)

func init() {
	register(subcommand{
		names: []string{"ls", "list"},
		usage: "repo ls             list every profile (recently used first), with its remote; ✗ marks a missing directory",
		run:   runLs,
	})
}

// lsHeader is the picker's columns plus the remote (REPO-07).
var lsHeader = append(append([]string(nil), Header...), "remote")

// runLs is `repo ls`: every profile as aligned plain text on stdout, in the D-12
// order the picker uses, a ✗ in front of the ones whose directory is missing
// (D-09). The remote is shown with any password masked.
func runLs(a *App, args []string) int {
	if len(args) > 0 {
		fmt.Fprintf(a.Stderr, "repo ls: unexpected argument %q\n", args[0])
		return 2
	}
	ps, err := a.load()
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	if len(ps) == 0 {
		fmt.Fprintln(a.Stderr, a.noProfilesMsg())
		return 0
	}
	rec, rerr := LoadRecent(a.Ctx.StateDir)
	if rerr != nil {
		fmt.Fprintln(a.Stderr, "repo: warning: recent.json unreadable, ignoring it")
	}
	ordered := Order(ps, rec, a.Home)
	rows := make([][]string, len(ordered))
	marks := make([]string, len(ordered))
	for i, p := range ordered {
		rows[i] = append(Cells(p, a.Home), RedactURL(p.Remote))
		if Missing(p, a.Home) {
			marks[i] = "✗"
		}
	}
	WriteTable(a.Stdout, lsHeader, rows, marks)
	return 0
}
