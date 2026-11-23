package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// noProfilesMsg is the message when no profile is registered at all, in the
// user's own names: it starts with the name of the command the user typed and
// points at the repo command's add, clone and scan.
func (a *App) noProfilesMsg() string {
	repo := a.Ctx.CommandName("repo")
	return fmt.Sprintf("%s: no repo profiles yet; add one with: %s add, %s clone or %s scan",
		a.invoked(), repo, repo, repo)
}

// invoked is the name of the command the user typed, from the command id the
// core ran: rj for the jump command, repo for the repo command, each as the
// user's init names them. Without a command id (a subcommand called directly by
// a test) it is the repo command.
func (a *App) invoked() string {
	id := a.Ctx.CommandID
	if id == "" {
		id = "repo"
	}
	return a.Ctx.CommandName(id)
}

// jump resolves a target by the D-07 tiers and changes the live shell's
// directory to it. Exactly one hit jumps (a unique fuzzy hit says where it
// went, D-08); no argument opens the core picker over every profile (REPO-06);
// several hits open it over the candidates, pre-filtered with the query (D-07).
// Without a terminal the core prints the candidates and the exit code is
// protocol.PickExitNoTTY.
func (a *App) jump(args []string) int {
	ps, err := a.load()
	if err != nil {
		a.errf("repo: %v\n", err)
		return 1
	}
	res, err := Resolve(ps, args)
	if err != nil {
		a.errf("repo: %v\n", err)
		return 2
	}
	if len(ps) == 0 {
		fmt.Fprintln(a.Stderr, a.noProfilesMsg())
		return 1
	}
	if res.Kind == KindNone {
		a.errf("%s: no profile matches %q; see: %s ls\n", a.invoked(), matcher.Sanitize(res.Query), a.Ctx.CommandName("repo"))
		return 1
	}
	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errf("repo: %s\n", w)
	}
	a.quietJump = st.QuietJump
	rec, rerr := LoadRecent(a.Ctx.StateDir)
	if rerr != nil {
		fmt.Fprintln(a.Stderr, "repo: warning: recent.json unreadable, ignoring it")
	}
	if res.Kind == KindOne {
		return a.jumpTo(res)
	}
	return a.pickAndJump(res, rec)
}

// jumpTo emits the cd directive for the one resolved profile (and its subpath),
// records the use and prints where it went (D-11) unless quiet_jump is set
// (D-12). The path shown is the folder actually entered.
func (a *App) jumpTo(res Resolution) int {
	p := res.Profile
	target, code := a.target(p, res.Subpath)
	if code != 0 {
		return code
	}
	if err := a.Ctx.Cd(target); err != nil {
		a.errf("repo: %v\n", err)
		return 1
	}
	path := p.Path(a.Home)
	if err := Touch(a.Ctx.StateDir, path, time.Now()); err != nil {
		a.errf("repo: warning: cannot record recent use: %v\n", err)
	}
	if !a.quietJump {
		a.errf("→ %s (%s)\n", matcher.Sanitize(p.Name()), matcher.Sanitize(CollapseHome(target, a.Home)))
	}
	return 0
}

// target returns the directory to cd to for p and the subpath inside it, or a
// non-zero exit code after printing why not: the checkout is missing (D-09) or
// the subpath leaves the repository. A subpath that does not exist is not an
// error (D-10 as amended in Phase 03.1): the walk stops at the deepest existing
// folder, says so on stderr and the jump goes there with exit 0. Containment is
// lexical (filepath.Clean then Rel), so a symlinked directory inside the
// repository still works while "../.." is refused before any directive.
func (a *App) target(p Profile, sub string) (string, int) {
	path := p.Path(a.Home)
	name := matcher.Sanitize(p.Name())
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		shown := matcher.Sanitize(CollapseHome(path, a.Home))
		if p.Remote == "" {
			a.errf("profile %s: %s missing — it has no remote to re-clone from; copy the folder back, or remove it with: repo rm %s\n", name, shown, name)
			return "", 1
		}
		a.errf("profile %s: %s missing — re-clone with: repo clone %s %s --parent %s --dir %s, or remove it with: repo rm %s\n",
			name, shown, matcher.Sanitize(RedactURL(p.Remote)), matcher.Sanitize(p.Ref),
			matcher.Sanitize(p.Parent), matcher.Sanitize(p.Dir), name)
		return "", 1
	}
	if sub == "" {
		return path, 0
	}
	target := filepath.Join(path, sub)
	rel, err := filepath.Rel(path, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		a.errf("repo: subpath %q escapes %s\n", matcher.Sanitize(sub), name)
		return "", 1
	}
	if rel == "." {
		return path, 0
	}
	// Walk down while each component is a directory (a symlinked one counts).
	deepest := path
	for _, c := range strings.Split(rel, string(filepath.Separator)) {
		next := filepath.Join(deepest, c)
		if fi, err := os.Stat(next); err != nil || !fi.IsDir() {
			if deepest == path {
				a.errf("repo: warning: no %q in %s; stopped at the project root\n", matcher.Sanitize(c), name)
			} else {
				at, _ := filepath.Rel(path, deepest)
				at = matcher.Sanitize(filepath.ToSlash(at))
				a.errf("repo: warning: no %q in %s; stopped at %s\n", matcher.Sanitize(c), at, at)
			}
			return deepest, 0
		}
		deepest = next
	}
	return deepest, 0
}

// pickAndJump asks the core to draw the picker over res.Candidates (D-12 order,
// ids are absolute paths) with res.Query as the initial filter, and jumps to the
// chosen profile through the same path as a typed target: the D-09 missing check,
// then res.Subpath with the D-10 containment rules, the cd directive and the
// recent record. A cancelled picker exits 130 and no terminal exits
// protocol.PickExitNoTTY (the core has already printed the list), both without a
// directive.
func (a *App) pickAndJump(res Resolution, rec Recent) int {
	ordered := Order(res.Candidates, rec, a.Home)
	req := protocol.PickRequest{Header: Header, Query: res.Query, Prompt: "> ", Items: make([]protocol.PickItem, len(ordered))}
	byID := make(map[string]Profile, len(ordered))
	for i, p := range ordered {
		id := p.Path(a.Home)
		if _, dup := byID[id]; dup {
			id += "#" + strconv.Itoa(i) // two profiles on one path still get distinct ids
		}
		byID[id] = p
		it := protocol.PickItem{ID: id, Cells: Cells(p, a.Home), Search: Haystack(p)}
		if Missing(p, a.Home) {
			it.Dim, it.Mark = true, "✗"
		}
		req.Items[i] = it
	}
	id, err := a.Ctx.Pick(req)
	switch {
	case errors.Is(err, addonsdk.ErrCancelled):
		return protocol.PickExitCancelled
	case errors.Is(err, addonsdk.ErrNoTTY):
		return protocol.PickExitNoTTY
	case err != nil:
		a.errf("repo: %v\n", err)
		return 1
	}
	p, ok := byID[id]
	if !ok {
		fmt.Fprintln(a.Stderr, "repo: the picker returned an unknown choice")
		return 1
	}
	return a.jumpTo(Resolution{Kind: KindOne, Profile: p, Subpath: res.Subpath})
}
