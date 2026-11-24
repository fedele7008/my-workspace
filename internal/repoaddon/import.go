package repoaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Import is the add-on's `__import` handler: it merges the bundle's profiles
// into this machine's repo.yaml with existing-wins (Store.Merge, D-13). A profile
// whose checkout path is already registered is unchanged when it is equal and
// kept as the user has it when it differs (the differing fields are named); a new
// path is added, without its alias when another profile has that alias; one that
// fails the profile checks is skipped with the reason. Before repo.yaml is
// changed it is copied into the backup folder the core handed over, so a profile
// list that was already there can be put back by hand (D-16). An import that adds
// nothing touches nothing and makes no backup.
//
// Paths are decoded against this machine (D-11, D-26): a parent that travelled as
// `{work_root}/...` lands under the work root here (req.WorkRootOverride when the
// user named one, else the work_root setting of the merged config, default
// ~/work), `~/...` under this home, and an absolute parent stays as written and is
// named on the profile's line as `absolute path kept` when it is outside this
// home and the work root. A parent in any other form is skipped with its own
// line, never guessed at. The override only decides where imported profiles
// land; it never changes the work_root setting. A profile is never lost to an
// alias clash.
//
// recent.json, when the bundle has one, is merged into this machine's
// recent-jump history with existing entries winning (D-03): only paths that have
// no entry yet are added, after repo/recent.json is copied into the backup folder.
func Import(ctx addonsdk.Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
	res := protocol.ImportResult{Schema: 1, Changes: []protocol.Change{}}
	var data []byte
	found := false
	for _, f := range req.Files {
		if f.Path == "repo.yaml" {
			data, found = f.Data, true
		}
	}
	if !found {
		return res, nil
	}
	home := req.Target.Home
	if home == "" || !filepath.IsAbs(home) {
		return res, errors.New("import request carries no absolute target home directory")
	}
	if ctx.AddonConfig == "" {
		return res, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}

	st, err := parse(data)
	if err != nil {
		return res, err
	}
	settings, _ := LoadSettings(ctx, home)
	root := settings.WorkRoot
	if o := req.WorkRootOverride; o != "" && filepath.IsAbs(o) {
		root = filepath.Clean(o)
	}
	pp := addonsdk.PortablePaths{Home: home, WorkRoot: root}
	undecodable, usedToken := decodeParents(st, pp, home)
	es, warns := st.entries(home)
	res.Warnings = append(res.Warnings, warns...)
	if usedToken {
		res.Warnings = append(res.Warnings, "profiles from the bundle's work root were placed under "+CollapseHome(root, home))
	}
	bundled := profilesOf(es)
	outside := map[string]string{}
	store := &Store{Path: ctx.AddonConfig, Home: home}
	for _, p := range bundled {
		if abs := p.Path(home); filepath.IsAbs(p.Parent) && !underDir(p.Parent, home) && !underDir(p.Parent, root) {
			outside[store.identity(p)] = "absolute path kept: " + abs
		}
	}

	merged, err := store.Merge(bundled, MergeOptions{
		DryRun: req.DryRun,
		Backup: func() error {
			resolved, err := fsutil.ResolveForWrite(store.Path)
			if err != nil {
				return err
			}
			backedUp, err := addonsdk.BackupFile(req.BackupDir, resolved, "repo.yaml")
			if err != nil {
				return err
			}
			if backedUp {
				res.BackedUp = append(res.BackedUp, "repo.yaml")
			}
			return nil
		},
	})
	if err != nil {
		return res, err
	}
	if req.DryRun && len(merged.Added)+len(merged.AliasDropped) > 0 {
		// backed_up says what a real run would copy first: repo.yaml, when there is one.
		if _, err := os.Lstat(store.Path); err == nil {
			res.BackedUp = append(res.BackedUp, "repo.yaml")
		}
	}

	// One change per checkout, in the bundle's order: a path listed twice in the
	// bundle is reported once, by the first listing.
	byID := map[string]protocol.Change{}
	put := func(p Profile, ch protocol.Change) {
		id := store.identity(p)
		if _, dup := byID[id]; !dup {
			ch.Kind, ch.Subject = "profile", p.Name()
			if n := outside[id]; n != "" && ch.Action != "same" && ch.Action != "skip" {
				ch.Note = joinNote(ch.Note, n)
			}
			byID[id] = ch
		}
	}
	for _, p := range merged.Added {
		put(p, protocol.Change{Action: "add"})
	}
	for i, p := range merged.AliasDropped {
		lost := merged.AliasLost[i]
		note := "alias " + lost.Alias + " is used by " + lost.UsedBy + "; added without an alias"
		if lost.UsedBy == "" {
			note = "alias " + lost.Alias + " is a repo subcommand name; added without an alias"
		}
		put(p, protocol.Change{Action: "add", Note: note})
	}
	for _, p := range merged.Same {
		put(p, protocol.Change{Action: "same"})
	}
	for _, k := range merged.Kept {
		put(k.Profile, protocol.Change{Action: "keep", Note: "kept your profile; differs in " + strings.Join(k.Fields, ", ")})
	}
	for _, sk := range merged.Skipped {
		put(sk.Profile, protocol.Change{Action: "skip", Note: sk.Reason})
	}
	seen := map[string]bool{}
	for _, p := range bundled {
		id := store.identity(p)
		if seen[id] {
			continue
		}
		seen[id] = true
		if ch, ok := byID[id]; ok {
			res.Changes = append(res.Changes, ch)
		}
	}
	res.Changes = append(res.Changes, undecodable...)

	if err := importRecent(ctx, req, pp, &res); err != nil {
		return res, err
	}

	added := map[string]bool{}
	registered := map[string]bool{}
	for _, p := range merged.Added {
		added[store.identity(p)], registered[store.identity(p)] = true, true
	}
	for _, p := range merged.AliasDropped {
		added[store.identity(p)], registered[store.identity(p)] = true, true
	}
	for _, p := range merged.Same {
		registered[store.identity(p)] = true
	}
	var cands []Profile
	seenID := map[string]bool{}
	for _, p := range bundled {
		id := store.identity(p)
		if registered[id] && !seenID[id] {
			seenID[id] = true
			cands = append(cands, p)
		}
	}
	return restore(req, home, cands, settings.SingleBranch, func(p Profile) bool { return added[store.identity(p)] }, res)
}

// cloneOut is where progress lines and git's own output go during an import.
var cloneOut io.Writer = os.Stderr

// unsafeArg reports whether a bundle-supplied remote or ref could be read by git
// as an option or carries a control character (T-03-34).
func unsafeArg(v string) bool {
	return strings.HasPrefix(v, "-") || strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// redactErr is err's text with every occurrence of the raw remote replaced by its
// redacted form, so a wrapped error that names the URL never carries its
// password (MIG-02).
func redactErr(err error, remote string) string {
	text := err.Error()
	if remote != "" {
		text = strings.ReplaceAll(text, remote, RedactURL(remote))
	}
	return text
}

// cloneChecklistTitle heads the checklist of the repositories import offers.
const cloneChecklistTitle = "Clone these repositories?"

// chooseClones asks on the terminal which of the rows to clone, every row
// pre-selected, and returns the chosen paths.
func chooseClones(rows []scanRow, home string) ([]string, error) {
	tty, err := openTTY()
	if err != nil {
		return nil, err
	}
	defer tty.Close()
	var chosen []string
	form, fit := checklistForm(cloneChecklistTitle, rows, home, &chosen)
	if err := runForm(tty, form, fit); err != nil {
		return nil, err
	}
	return chosen, nil
}

// restore brings back the checkouts of the registered bundle profiles whose
// directory is missing (MIG-03, D-12). A profile that cannot be cloned again (no
// remote, no ref, a bare commit, an option-looking value) is registered and
// reported with the reason; a directory that exists is never written into or
// replaced (MIG-04). A profile named in req.Trees is not cloned at all: its folder
// is reported in res.Trees for the core to restore. With --dry-run the clones are only announced, with
// --no-clone or without a terminal and without --yes they are skipped, and with
// --yes every one is cloned in profile order: one failure is reported and the
// next clone still runs. single makes the re-clones single-branch (the
// importing machine's single_branch setting). fresh says whether this import registered the profile
// (a directory that already stood there gets its origin compared and named).
// Cancelling or interrupting stops the cloning and returns the result with the
// exit status to end the add-on with.
func restore(req protocol.ImportRequest, home string, cands []Profile, single bool, fresh func(Profile) bool, res protocol.ImportResult) (protocol.ImportResult, error) {
	type job struct {
		p     Profile
		final string
	}
	var jobs []job
	change := func(action, name, note string) {
		res.Changes = append(res.Changes, protocol.Change{Action: action, Kind: "repo", Subject: name, Note: note})
	}
	// A profile whose working tree travelled in the bundle (req.Trees names it) is
	// never cloned: the add-on says where it lives and the core restores it, or
	// leaves an existing folder alone (D-21). It gets no clone or skip line.
	inTrees := map[string]bool{}
	for _, id := range req.Trees {
		inTrees[id] = true
	}
	for _, p := range cands {
		final := p.Path(home)
		restored := inTrees[p.Name()]
		if restored {
			res.Trees = append(res.Trees, protocol.TreeTarget{ID: p.Name(), Path: filepath.Clean(final)})
		}
		if fi, err := os.Lstat(final); err == nil {
			if fresh(p) {
				note := "directory exists; kept"
				if !fi.IsDir() {
					note = "a file stands there; kept"
				}
				change("same", p.Name(), note)
				if co, err := Inspect(final); err == nil && co.Remote != p.Remote {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s: origin is %s, the profile says %s",
						p.Name(), RedactURL(co.Remote), RedactURL(p.Remote)))
				}
			}
			continue
		}
		if restored {
			continue
		}
		switch {
		case p.Remote == "":
			change("skip", p.Name(), "no remote — copy the folder yourself")
		case p.Ref == "":
			change("skip", p.Name(), "cannot re-clone: no ref")
		case p.RefType == "commit":
			change("skip", p.Name(), "cannot re-clone: ref_type commit")
		case unsafeArg(p.Remote) || unsafeArg(p.Ref):
			change("skip", p.Name(), "cannot re-clone: unsafe remote or ref")
		default:
			jobs = append(jobs, job{p, final})
		}
	}

	stop := func(i int, why string) {
		for _, j := range jobs[i:] {
			change("skip", j.p.Name(), why)
		}
	}
	switch {
	case len(jobs) == 0:
		return res, nil
	case req.DryRun:
		for _, j := range jobs {
			change("clone", j.p.Name(), "would clone "+j.p.Ref+" from "+RedactURL(j.p.Remote))
		}
		return res, nil
	case req.NoClone:
		stop(0, "not cloned (--no-clone)")
		return res, nil
	case !req.Yes && !req.Interactive:
		stop(0, "not cloned: no terminal")
		return res, nil
	}

	if !req.Yes {
		// On a terminal the user picks (D-12): every row starts selected, and what
		// is deselected is left alone.
		rows := make([]scanRow, len(jobs))
		for i, j := range jobs {
			rows[i] = scanRow{Checkout: Checkout{Path: j.final}, Project: j.p.Project, Version: j.p.Version}
		}
		chosen, err := chooseClones(rows, home)
		if errors.Is(err, ErrFormCancelled) {
			stop(0, "not cloned: cancelled")
			return res, addonsdk.ExitCode(exitCancelled)
		}
		if err != nil {
			stop(0, "not cloned: no terminal")
			res.Warnings = append(res.Warnings, "could not ask which repositories to clone: "+err.Error())
			return res, nil
		}
		picked := map[string]bool{}
		for _, c := range chosen {
			picked[c] = true
		}
		var keep []job
		for _, j := range jobs {
			if picked[j.final] {
				keep = append(keep, j)
			} else {
				change("skip", j.p.Name(), "not cloned (deselected)")
			}
		}
		jobs = keep
	}

	for i, j := range jobs {
		p, final := j.p, j.final
		fmt.Fprintf(cloneOut, "cloning %s (%s) into %s\n", p.Name(), p.Ref, CollapseHome(final, home))
		err := cloneWith(importGitEnv(), cloneOut, p.Remote, p.Ref, filepath.Dir(final), single, func(cloned string) error {
			if _, err := os.Lstat(final); err == nil {
				return fmt.Errorf("%s appeared meanwhile; not replaced", CollapseHome(final, home))
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return os.Rename(cloned, final)
		})
		var ie *interruptedError
		switch {
		case errors.As(err, &ie):
			change("skip", p.Name(), "not cloned: interrupted")
			stop(i+1, "not cloned: interrupted")
			return res, addonsdk.ExitCode(ie.exitCode())
		case err != nil:
			change("fail", p.Name(), redactErr(err, p.Remote))
		default:
			change("clone", p.Name(), p.Ref)
		}
	}
	return res, nil
}

// joinNote appends a second note to a first with "; ".
func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// decodeParents rewrites, in the parsed bundle (never written anywhere), each
// profile's parent from its portable form to this machine's: `{work_root}/...`
// and `~/...` are expanded through pp.Decode and stored with this home collapsed
// to `~`, an absolute parent is left as it is. A profile whose parent is in a
// form pp cannot decode (a relative path, a token this version does not know, a
// `..` that climbs out of its root) is dropped from the tree and returned as a
// skip change that names the form, so it is never guessed at (T-03-28). usedToken
// reports whether any parent travelled under the work root token.
func decodeParents(st *state, pp addonsdk.PortablePaths, home string) (skipped []protocol.Change, usedToken bool) {
	if st.seq == nil {
		return nil, false
	}
	kept := st.seq.Content[:0:0]
	for i, item := range st.seq.Content {
		if item.Kind != yamlio.MappingNode {
			kept = append(kept, item)
			continue
		}
		_, v, idx := yamlio.MapLookup(item, "parent")
		parent, ok := "", false
		if idx >= 0 {
			parent, ok = scalarOf(v)
		}
		if !ok || parent == "" {
			kept = append(kept, item) // entries() says what is wrong with it
			continue
		}
		abs, decoded := pp.Decode(parent)
		if !decoded {
			skipped = append(skipped, protocol.Change{
				Action: "skip", Kind: "profile", Subject: profileSubject(item, i),
				Note: "unknown path form " + parent,
			})
			continue
		}
		if parent == protocol.WorkRootToken || strings.HasPrefix(parent, protocol.WorkRootToken+"/") {
			usedToken = true
		}
		yamlio.MapSetScalar(item, "parent", CollapseHome(abs, home))
		kept = append(kept, item)
	}
	st.seq.Content = kept
	return skipped, usedToken
}

// importRecent merges the bundle's recent.json into this machine's history:
// keys are decoded against this home and work root, a path that already has an
// entry keeps its timestamp (D-13), and only absent paths are added, after
// repo/recent.json is copied into the backup folder. A dry run only counts.
// Nothing is touched when there is no new path.
func importRecent(ctx addonsdk.Context, req protocol.ImportRequest, pp addonsdk.PortablePaths, res *protocol.ImportResult) error {
	var body []byte
	for _, f := range req.Files {
		if f.Path == "recent.json" {
			body = f.Data
		}
	}
	if body == nil {
		return nil
	}
	in, err := parseRecent(body)
	if err != nil {
		res.Warnings = append(res.Warnings, "the bundle's recent-jump history was not imported: "+err.Error())
		return nil
	}
	incoming := map[string]time.Time{}
	for key, at := range in.LastUsed {
		if abs, ok := pp.Decode(key); ok {
			incoming[abs] = at
		}
	}
	if ctx.StateDir == "" {
		res.Warnings = append(res.Warnings, "the bundle's recent-jump history was not imported: MW_STATE_DIR is unset")
		return nil
	}
	have, _ := LoadRecent(ctx.StateDir)
	var fresh []string
	for abs := range incoming {
		if _, exists := have.LastUsed[abs]; !exists {
			fresh = append(fresh, abs)
		}
	}
	if len(incoming) == 0 {
		return nil
	}
	if len(fresh) == 0 {
		res.Changes = append(res.Changes, protocol.Change{Action: "same", Kind: "recent", Subject: "recent history"})
		return nil
	}
	note := fmt.Sprintf("%d entries", len(fresh))
	if req.DryRun {
		if _, err := os.Lstat(recentPath(ctx.StateDir)); err == nil {
			res.BackedUp = append(res.BackedUp, "recent.json")
		}
	} else {
		resolved, err := fsutil.ResolveForWrite(recentPath(ctx.StateDir))
		if err != nil {
			return err
		}
		backedUp, err := addonsdk.BackupFile(req.BackupDir, resolved, "recent.json")
		if err != nil {
			return err
		}
		if backedUp {
			res.BackedUp = append(res.BackedUp, "recent.json")
		}
		err = updateRecent(ctx.StateDir, func(r *Recent) bool {
			added := false
			for _, abs := range fresh {
				if _, exists := r.LastUsed[abs]; !exists {
					r.LastUsed[abs] = incoming[abs]
					added = true
				}
			}
			return added
		})
		if err != nil {
			// The history is a convenience (a newer file is left alone): say so, and
			// do not fail the import of the profiles that already went in.
			res.Warnings = append(res.Warnings, "the bundle's recent-jump history was not imported: "+err.Error())
			return nil
		}
	}
	res.Changes = append(res.Changes, protocol.Change{Action: "add", Kind: "recent", Subject: "recent history", Note: note})
	return nil
}

// underDir reports whether path is dir or below it.
func underDir(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	return path == dir || strings.HasPrefix(path, dir+"/")
}
