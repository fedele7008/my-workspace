package repoaddon

import (
	"fmt"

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

// askRm is a compiling stub for the RED step.
func askRm(prompt string) (bool, error) { return false, nil }

// runRm is `repo rm <target>` (REPO-07, D-04): it removes the profile from
// repo.yaml and its recent-use entry, and nothing else. It calls no function that
// removes or changes files outside those two, so the checkout is never touched.
func runRm(a *App, args []string) int {
	rest, code, done := rmSpec().Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	target, code := resolveOne(a, "rm", rest)
	if code != 0 {
		return code
	}
	path := target.Path(a.Home)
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
