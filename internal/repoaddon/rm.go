package repoaddon

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names: []string{"rm", "remove"},
		run:   runRm,
		spec:  rmSpec,
	})
}

// rmSpec is the one definition of `repo rm`: the text of its help and usage
// errors (D-01, D-02). It takes at most one target and no flag; without one the
// profile is picked (D-05).
func rmSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:      "rm",
		Summary:  "unregister a profile; the folder is never touched",
		Usage:    "rm [<target>]",
		Examples: []string{"rm p72"},
		Flags:    pflag.NewFlagSet("rm", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  1,
	}
}

// confirmRm asks a y/N question on the controlling terminal; a test replaces it.
// An error means no answer could be asked for (no terminal): never a yes.
var confirmRm = askRm

// askRm prints prompt on the controlling terminal and reads one line from it
// (never from stdin, which may be a pipe or the output of another command). Only
// y or yes, in any case, is a yes.
func askRm(prompt string) (bool, error) {
	tty, err := openTTY()
	if err != nil {
		return false, err
	}
	defer tty.Close()
	fmt.Fprint(tty, prompt+" ")
	line, err := bufio.NewReader(tty).ReadString('\n')
	if err != nil && line == "" {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// runRm is `repo rm [<target>]` (REPO-07, D-04): it removes the profile from
// repo.yaml and its recent-use entry, and nothing else. It calls no function that
// removes or changes files outside those two, so the checkout is never touched.
// On a terminal, and always for a picked profile, it first asks y/N there; only
// y or yes removes (D-08). Without a terminal an exact target is removed without
// asking, so scripts keep working.
func runRm(a *App, args []string) int {
	rest, code, done := rmSpec().Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	target, picked, code := resolveOnePicked(a, "rm", rest)
	if code != 0 {
		return code
	}
	path := target.Path(a.Home)
	if code, ok := a.rmConfirmed(target, path, picked); !ok {
		return code
	}
	removed, err := a.Store.Remove(func(p Profile) bool { return p.Path(a.Home) == path })
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	if err := Forget(a.Ctx.StateDir, path); err != nil {
		a.errRepo("warning: cannot drop the recent-use entry: %v\n", err)
	}
	fmt.Fprintf(a.Stderr, "removed %s (%s); the directory was not touched\n",
		matcher.Sanitize(removed.Name()), matcher.Sanitize(CollapseHome(path, a.Home)))
	return 0
}

// rmConfirmed reports whether rm may go on. On a terminal (or for a picked
// target, which implies one) it asks y/N there; a no prints `nothing removed`
// and ends rm with 0, and an error asking is never a yes and ends it with 1.
// Without a terminal an exact target goes on without asking.
func (a *App) rmConfirmed(target Profile, path string, picked bool) (int, bool) {
	if !picked {
		tty, err := openTTY()
		if err != nil {
			return 0, true
		}
		tty.Close()
	}
	ok, err := confirmRm(fmt.Sprintf("remove %s (%s)? the folder is not touched [y/N]",
		matcher.Sanitize(target.Name()), matcher.Sanitize(CollapseHome(path, a.Home))))
	if err != nil {
		a.errSub("rm", "cannot ask for confirmation: %v; nothing removed\n", err)
		return 1, false
	}
	if !ok {
		a.errSub("rm", "nothing removed\n")
		return 0, false
	}
	return 0, true
}
