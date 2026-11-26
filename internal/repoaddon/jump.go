package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// noProfilesMsg is the message when no profile is registered at all, in the
// user's own names: it starts with the name of the command the user typed and
// points at the repo command's add, clone and scan.
func (a *App) noProfilesMsg() string {
	return fmt.Sprintf("%s: no repo profiles yet; add one with: %s, %s or %s",
		a.invoked(), a.prefix("add"), a.prefix("clone"), a.prefix("scan"))
}

// invoked is the name of the command the user typed, from the command id the
// core ran: rj for the jump command, repo for the repo command, each as the
// user's init names them. Without a command id (a subcommand called directly by
// a test) it is the repo command.
func (a *App) invoked() string { return a.Ctx.CommandName(a.invokedID()) }

// invokedID is the id of the command that ran: jump or repo (repo when unset).
func (a *App) invokedID() string {
	if a.Ctx.CommandID == "" {
		return "repo"
	}
	return a.Ctx.CommandID
}

// jumpSpec is the one definition of the jump command (`go2 [target]`, also what
// `rp <alias>` does): the text of its help and usage errors (D-01, D-02). It has
// no flags of its own; more than two arguments is a usage mistake, as in
// Resolve. The display name is the one the user typed.
func jumpSpec(name string) addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:      "",
		Summary:  "jump to a repo profile; no argument opens the picker",
		Usage:    "[<alias|dir|project version>][/sub/dir]",
		Examples: []string{"p72", "p72/src/main", "prod 7.2"},
		Flags:    pflag.NewFlagSet(name, pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  2,
	}
}

// jump resolves a target by the D-07 tiers and changes the live shell's
// directory to it. Exactly one hit jumps (a unique fuzzy hit says where it
// went, D-08); no argument opens the core picker over every profile (REPO-06);
// several hits open it over the candidates, pre-filtered with the query (D-07).
// Without a terminal the core prints the candidates and the exit code is
// protocol.PickExitNoTTY.
func (a *App) jump(args []string) int {
	spec := jumpSpec(a.Ctx.CommandName(a.invokedID()))
	args, code, done := spec.Parse(a.Ctx, a.invokedID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	ps, err := a.load()
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	res, err := Resolve(ps, args)
	if err != nil {
		a.errRepo("%v\n", err)
		return 2
	}
	if len(ps) == 0 {
		fmt.Fprintln(a.Stderr, a.noProfilesMsg())
		return 1
	}
	if res.Kind == KindNone {
		a.errf("%s: no profile matches %q; see: %s\n", a.invoked(), matcher.Sanitize(res.Query), a.prefix("ls"))
		return 1
	}
	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errRepo("%s\n", w)
	}
	a.quietJump = st.QuietJump
	rec, rerr := LoadRecent(a.Ctx.StateDir)
	if rerr != nil {
		a.errRepo("warning: recent.json unreadable, ignoring it\n")
	}
	if res.Kind == KindOne {
		return a.jumpTo(res)
	}
	return a.pickAndJump(res, rec, st.Columns)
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
		a.errRepo("%v\n", err)
		return 1
	}
	path := p.Path(a.Home)
	if err := Touch(a.Ctx.StateDir, path, time.Now()); err != nil {
		a.errRepo("warning: cannot record recent use: %v\n", err)
	}
	if !a.quietJump {
		a.errf("%s %s (%s)\n", a.Ctx.Symbols().Arrow, matcher.Sanitize(p.Name()), matcher.Sanitize(CollapseHome(target, a.Home)))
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
			a.errf("profile %s: %s missing — it has no remote to re-clone from; copy the folder back, or remove it with: %s %s\n", name, shown, a.prefix("rm"), name)
			return "", 1
		}
		a.errf("profile %s: %s missing — re-clone with: %s %s %s --parent %s --dir %s, or remove it with: %s %s\n",
			name, shown, a.prefix("clone"), matcher.Sanitize(RedactURL(p.Remote)), matcher.Sanitize(p.Ref),
			matcher.Sanitize(p.Parent), matcher.Sanitize(p.Dir), a.prefix("rm"), name)
		return "", 1
	}
	if sub == "" {
		return path, 0
	}
	target := filepath.Join(path, sub)
	rel, err := filepath.Rel(path, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		a.errRepo("subpath %q escapes %s\n", matcher.Sanitize(sub), name)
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
				a.errRepo("warning: no %q in %s; stopped at the project root\n", matcher.Sanitize(c), name)
			} else {
				at, _ := filepath.Rel(path, deepest)
				at = matcher.Sanitize(filepath.ToSlash(at))
				a.errRepo("warning: no %q in %s; stopped at %s\n", matcher.Sanitize(c), at, at)
			}
			return deepest, 0
		}
		deepest = next
	}
	return deepest, 0
}

// pickFn asks the core picker for one of req's items and returns the chosen ID. It
// is a variable so host tests can answer without a core or a terminal.
var pickFn = func(a *App, req protocol.PickRequest) (string, error) { return a.Ctx.Pick(req) }

// repoPickRequest builds the core picker request over cands: ordered by recent
// use (D-12), one item per profile keyed by its absolute path (with "#i" added
// when two profiles share a path), the cells of the user's columns cols (D-22)
// and the search haystack, which does not depend on them, so a hidden column
// still matches. A missing checkout is dimmed and marked. It also returns the
// ID-to-profile map every answer must be looked up in: an ID that is not in it
// was never offered.
func (a *App) repoPickRequest(title string, cands []Profile, query string, rec Recent, cols []Column) (protocol.PickRequest, map[string]Profile) {
	if len(cols) == 0 {
		cols = AllColumns
	}
	ordered := Order(cands, rec, a.Home)
	req := protocol.PickRequest{Title: title, Header: HeaderFor(cols), Query: query, Prompt: "> ", Items: make([]protocol.PickItem, len(ordered))}
	byID := make(map[string]Profile, len(ordered))
	for i, p := range ordered {
		id := p.Path(a.Home)
		if _, dup := byID[id]; dup {
			id += "#" + strconv.Itoa(i) // two profiles on one path still get distinct ids
		}
		byID[id] = p
		it := protocol.PickItem{ID: id, Cells: CellsFor(p, a.Home, cols), Search: Haystack(p)}
		if Missing(p, a.Home) {
			it.Dim, it.Mark = true, a.Ctx.Symbols().Error
		}
		req.Items[i] = it
	}
	return req, byID
}

// askPick asks the core picker req and returns the chosen profile from byID, or a
// non-zero exit code: 130 when the picker was cancelled, protocol.PickExitNoTTY
// without a terminal (the core has already listed the candidates on stderr), 1
// for any other failure or an answer that was never offered.
func (a *App) askPick(req protocol.PickRequest, byID map[string]Profile) (Profile, int) {
	id, err := pickFn(a, req)
	switch {
	case errors.Is(err, addonsdk.ErrCancelled):
		return Profile{}, protocol.PickExitCancelled
	case errors.Is(err, addonsdk.ErrNoTTY):
		return Profile{}, protocol.PickExitNoTTY
	case err != nil:
		a.errRepo("%v\n", err)
		return Profile{}, 1
	}
	p, ok := byID[id]
	if !ok {
		a.errRepo("the picker returned an unknown choice\n")
		return Profile{}, 1
	}
	return p, 0
}

// pickAndJump asks the core to draw the picker over res.Candidates with
// res.Query as the initial filter (repoPickRequest), and jumps to the chosen
// profile through the same path as a typed target: the D-09 missing check, then
// res.Subpath with the D-10 containment rules, the cd directive and the recent
// record. A cancelled picker exits 130 and no terminal exits
// protocol.PickExitNoTTY (the core has already printed the list), both without a
// directive. cols are the columns the user chose (D-22).
func (a *App) pickAndJump(res Resolution, rec Recent, cols []Column) int {
	req, byID := a.repoPickRequest(a.invoked()+": choose a repo", res.Candidates, res.Query, rec, cols)
	p, code := a.askPick(req, byID)
	if code != 0 {
		return code
	}
	return a.jumpTo(Resolution{Kind: KindOne, Profile: p, Subpath: res.Subpath})
}
