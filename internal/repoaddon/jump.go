package repoaddon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"my-workspace/internal/matcher"
)

// noProfilesMsg is printed when a jump finds no profile registered at all.
const noProfilesMsg = "repo: no repo profiles yet; add one with: repo add, repo clone or repo scan"

// jump resolves a target by the D-07 tiers and changes the live shell's
// directory to it. Exactly one hit jumps (a unique fuzzy hit says where it
// went, D-08); several hits, and no argument, list the candidates in D-12 order
// and exit 2 until the core picker takes over (Plans 02-06 and 02-13).
func (a *App) jump(args []string) int {
	ps, err := a.load()
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	res, err := Resolve(ps, args)
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 2
	}
	if len(ps) == 0 {
		fmt.Fprintln(a.Stderr, noProfilesMsg)
		return 1
	}
	if res.Kind == KindNone {
		fmt.Fprintf(a.Stderr, "repo: no profile matches %q; see: repo ls\n", matcher.Sanitize(res.Query))
		return 1
	}
	rec, rerr := LoadRecent(a.Ctx.StateDir)
	if rerr != nil {
		fmt.Fprintln(a.Stderr, "repo: warning: recent.json unreadable, ignoring it")
	}
	if res.Kind == KindOne {
		return a.jumpTo(res)
	}
	a.listCandidates(res, rec)
	return 2
}

// jumpTo emits the cd directive for the one resolved profile (and its subpath),
// records the use and, for a fuzzy hit, prints where it went.
func (a *App) jumpTo(res Resolution) int {
	p := res.Profile
	target, code := a.target(p, res.Subpath)
	if code != 0 {
		return code
	}
	if err := a.Ctx.Cd(target); err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	path := p.Path(a.Home)
	if err := Touch(a.Ctx.StateDir, path, time.Now()); err != nil {
		fmt.Fprintf(a.Stderr, "repo: warning: cannot record recent use: %v\n", err)
	}
	if res.Fuzzy {
		fmt.Fprintf(a.Stderr, "→ %s (%s)\n", matcher.Sanitize(p.Name()), matcher.Sanitize(CollapseHome(path, a.Home)))
	}
	return 0
}

// target returns the directory to cd to for p and the subpath inside it, or a
// non-zero exit code after printing why not: the checkout is missing (D-09), the
// subpath leaves the repository, or it is not a directory (D-10). Containment is
// lexical (filepath.Clean then Rel), so a symlinked directory inside the
// repository still works while "../.." is refused before any directive.
func (a *App) target(p Profile, sub string) (string, int) {
	path := p.Path(a.Home)
	name := matcher.Sanitize(p.Name())
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		fmt.Fprintf(a.Stderr, "profile %s: %s missing — re-clone with: repo clone %s %s --parent %s --dir %s, or remove it with: repo rm %s\n",
			name, matcher.Sanitize(CollapseHome(path, a.Home)), matcher.Sanitize(p.Remote), matcher.Sanitize(p.Ref),
			matcher.Sanitize(p.Parent), matcher.Sanitize(p.Dir), name)
		return "", 1
	}
	if sub == "" {
		return path, 0
	}
	target := filepath.Join(path, sub)
	rel, err := filepath.Rel(path, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		fmt.Fprintf(a.Stderr, "repo: subpath %q escapes %s\n", matcher.Sanitize(sub), name)
		return "", 1
	}
	if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
		fmt.Fprintf(a.Stderr, "repo: no directory %q in %s (%s)\n", matcher.Sanitize(sub), name,
			matcher.Sanitize(CollapseHome(path, a.Home)))
		return "", 1
	}
	return target, 0
}

// listCandidates writes the D-13 candidate table to stderr: the candidates of
// the resolution in D-12 order, a ✗ in front of each whose directory is missing.
func (a *App) listCandidates(res Resolution, rec Recent) {
	if res.Kind == KindMany {
		fmt.Fprintf(a.Stderr, "repo: %q matches several profiles:\n", matcher.Sanitize(res.Query))
	}
	ordered := Order(res.Candidates, rec, a.Home)
	rows := make([][]string, len(ordered))
	marks := make([]string, len(ordered))
	for i, p := range ordered {
		rows[i] = Cells(p, a.Home)
		if Missing(p, a.Home) {
			marks[i] = "✗"
		}
	}
	WriteTable(a.Stderr, Header, rows, marks)
}
