package repoaddon

import (
	"fmt"
	"os"
)

// jump resolves a target and changes the live shell's directory to it. Tier 1
// is an exact alias, tier 2 an exact directory name (byte equality); the first
// tier with a hit decides.
func (a *App) jump(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(a.Stderr, "repo: give a target (alias or directory name)")
		return 2
	}
	target := args[0]
	ps, err := a.load()
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	var hits []Profile
	for _, tier := range []func(Profile) bool{
		func(p Profile) bool { return p.Alias != "" && p.Alias == target },
		func(p Profile) bool { return p.Dir == target },
	} {
		hits = nil
		for _, p := range ps {
			if tier(p) {
				hits = append(hits, p)
			}
		}
		if len(hits) > 0 {
			break
		}
	}
	switch len(hits) {
	case 0:
		fmt.Fprintf(a.Stderr, "repo: no profile matches %q\n", target)
		return 1
	case 1:
		return a.cd(hits[0])
	}
	fmt.Fprintf(a.Stderr, "repo: %q is ambiguous:\n", target)
	for _, p := range hits {
		fmt.Fprintf(a.Stderr, "%s  %s\n", p.Name(), CollapseHome(p.Path(a.Home), a.Home))
	}
	return 2
}

// cd emits the cd directive for p, or reports the missing directory (D-09)
// without any directive.
func (a *App) cd(p Profile) int {
	path := p.Path(a.Home)
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		fmt.Fprintf(a.Stderr, "profile %s: %s missing — re-clone with: repo clone %s %s --parent %s --dir %s, or remove it with: repo rm %s\n",
			p.Name(), CollapseHome(path, a.Home), p.Remote, p.Ref, p.Parent, p.Dir, p.Name())
		return 1
	}
	if err := a.Ctx.Cd(path); err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	return 0
}
