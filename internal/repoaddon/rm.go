package repoaddon

import (
	"fmt"

	"my-workspace/internal/matcher"
)

func init() {
	register(subcommand{
		names: []string{"rm", "remove"},
		usage: "repo rm <target>    unregister a profile; the directory is never touched",
		run:   runRm,
	})
}

// runRm is `repo rm <target>` (REPO-07, D-04): it removes the profile from
// repo.yaml and its recent-use entry, and nothing else. It calls no function that
// removes or changes files outside those two, so the checkout is never touched.
func runRm(a *App, args []string) int {
	target, code := resolveOne(a, "rm", args)
	if code != 0 {
		return code
	}
	path := target.Path(a.Home)
	removed, err := a.Store.Remove(func(p Profile) bool { return p.Path(a.Home) == path })
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	if err := Forget(a.Ctx.StateDir, path); err != nil {
		fmt.Fprintf(a.Stderr, "repo: warning: cannot drop the recent-use entry: %v\n", err)
	}
	fmt.Fprintf(a.Stderr, "removed %s (%s); the directory was not touched\n",
		matcher.Sanitize(removed.Name()), matcher.Sanitize(CollapseHome(path, a.Home)))
	return 0
}
