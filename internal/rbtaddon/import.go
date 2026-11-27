package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Lifecycle = append(m.Lifecycle, protocol.LifecycleImport)
		h.Import = Import
	})
}

// bundleFiles is the payload of a bundle, decoded and checked, nothing written yet.
type bundleFiles struct {
	profiles *model    // rbt.yaml; nil when the bundle has none
	records  *recModel // rbt.reviews.yaml; nil when the bundle has none
	state    *State    // state.json; nil when the bundle has none or it was unusable
	cookie   []byte    // the login cookie; nil when the bundle has none
}

// Import is the add-on's `__import` handler (D-32): it merges the bundle's rbt
// profiles, links, bugs, review request aliases and link-offer memory into this
// machine's files with existing-wins (Phase 3 D-13). Everything is decoded and
// checked first; a file that does not parse, or a cookie under any path but
// cookies/rbtools-cookies, fails the call before anything is written.
//
//   - A profile, link, bug or alias the user already has is kept; when it differs
//     the line names the fields (or says what the bundle had). A bundle alias whose
//     name or (server, id) the user already has is kept as the user's own and listed.
//     The default is taken only when there is none.
//   - Profiles pass the same checks as `profile add` (checkValue, checkExtra); one
//     that fails is left out with the reason as a warning, and a link to it is
//     skipped.
//   - A link whose repo is not registered on this machine yet is imported and named
//     in the warning `links waiting for their repo`. The core imports the rbt
//     add-on before repo, so this is the usual case on a new machine; when the repo
//     list cannot be had nothing is claimed.
//   - Before a file is changed it is copied into req.BackupDir; a file the import
//     does not change is never copied. A dry run computes the same lines and writes
//     nothing.
//   - The cookie is written only when this machine has none (writeCookieIfAbsent).
//
// A second import of the same bundle changes nothing.
func Import(ctx addonsdk.Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
	res := protocol.ImportResult{Schema: 1, Changes: []protocol.Change{}}
	home := req.Target.Home
	if home == "" || !filepath.IsAbs(home) {
		return res, errors.New("import request carries no absolute target home directory")
	}
	if ctx.AddonConfig == "" {
		return res, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	cfgDir := ctx.ConfigDir
	if cfgDir == "" {
		cfgDir = filepath.Dir(ctx.AddonConfig)
	}

	b, err := decodeBundle(req.Files, &res)
	if err != nil {
		return res, err
	}

	if b.profiles != nil {
		if err := importProfiles(req, &ProfileStore{Path: ctx.AddonConfig}, b.profiles, &res); err != nil {
			return res, err
		}
		warnWaitingLinks(ctx, &res)
	}
	if b.records != nil {
		if err := importRecords(req, &RecordStore{Path: filepath.Join(cfgDir, recordsFile)}, b.records, &res); err != nil {
			return res, err
		}
	}
	if b.state != nil {
		importState(ctx, req, *b.state, &res)
	}
	if b.cookie != nil {
		importCookie(req, home, b.cookie, &res)
	}
	return res, nil
}

// decodeBundle reads the payload files. A file the add-on does not know is skipped
// with a warning; anything that looks like a cookie but is not at the one fixed path
// refuses the whole import.
func decodeBundle(files []protocol.PayloadFile, res *protocol.ImportResult) (bundleFiles, error) {
	var b bundleFiles
	for _, f := range files {
		switch f.Path {
		case "rbt.yaml":
			doc, _, err := parseDoc(f.Data)
			if err != nil {
				return b, fmt.Errorf("bundle %w", err)
			}
			b.profiles = &model{root: bootstrap("").Content[0]}
			if doc != nil {
				m, err := buildModel(doc.Content[0])
				if err != nil {
					return b, fmt.Errorf("bundle %w", err)
				}
				b.profiles = m
				for _, w := range m.warns {
					res.Warnings = append(res.Warnings, "bundle "+w)
				}
			}
		case recordsFile:
			doc, _, err := parseDocFor(recordsFile, f.Data)
			if err != nil {
				return b, fmt.Errorf("bundle %w", err)
			}
			b.records = &recModel{root: bootstrap("").Content[0]}
			if doc != nil {
				m, err := buildRecModel(doc.Content[0])
				if err != nil {
					return b, fmt.Errorf("bundle %w", err)
				}
				b.records = m
				for _, w := range m.warns {
					res.Warnings = append(res.Warnings, "bundle "+w)
				}
			}
		case "state.json":
			s, err := parseState(f.Data)
			if err != nil {
				res.Warnings = append(res.Warnings, "the bundle's link-offer memory was not imported: "+err.Error())
				continue
			}
			b.state = &s
		case cookiePayloadPath:
			if len(f.Data) > cookieMax {
				return b, fmt.Errorf("the bundle's rbt cookie file is larger than %d bytes", cookieMax)
			}
			b.cookie = f.Data
			if b.cookie == nil {
				b.cookie = []byte{}
			}
		default:
			if strings.Contains(strings.ToLower(f.Path), "cookie") {
				return b, fmt.Errorf("refusing the bundle: a cookie file under %q; the only path accepted is %s", matcher.Sanitize(f.Path), cookiePayloadPath)
			}
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipped %s: this version of the rbt add-on does not know it", matcher.Sanitize(f.Path)))
		}
	}
	return b, nil
}

// planned collects the lines of one merge.
type planned struct{ changes []protocol.Change }

// add appends one line of the report.
func (r *planned) add(action, kind, subject, note string) {
	r.changes = append(r.changes, protocol.Change{Action: action, Kind: kind, Subject: subject, Note: note})
}

// importProfiles merges the bundle's rbt.yaml into the store.
func importProfiles(req protocol.ImportRequest, store *ProfileStore, bundle *model, res *protocol.ImportResult) error {
	if req.DryRun {
		m, err := planModel(store)
		if err != nil {
			return err
		}
		p, _, err := mergeProfiles(m, bundle)
		if err != nil {
			return err
		}
		res.Changes = append(res.Changes, p.changes...)
		if changed := hasChange(p.changes); changed && fileExists(store.Path) {
			res.BackedUp = append(res.BackedUp, "rbt.yaml")
		}
		return nil
	}
	var p planned
	// The store writes rbt.yaml 0600, so a bundled token is private from the
	// first byte (D-28, B-WR-01).
	err := store.mutate(func(m *model) (bool, error) {
		var changed bool
		var err error
		p, changed, err = mergeProfiles(m, bundle)
		if err != nil || !changed {
			return false, err
		}
		if err := backUp(req, store.Path, "rbt.yaml", res); err != nil {
			return false, err
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	res.Changes = append(res.Changes, p.changes...)
	return nil
}

// planModel is the model of the file as it is now, or of an empty one when there is
// none, for a dry run: nothing is created or locked.
func planModel(store *ProfileStore) (*model, error) {
	data, err := fsutil.ReadResolved(store.Path, StoreMax)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	doc, comment, err := parseDoc(data)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		doc = bootstrap(comment)
	}
	return buildModel(doc.Content[0])
}

// hasChange reports whether any line is an add (the only action that writes).
func hasChange(changes []protocol.Change) bool {
	for _, c := range changes {
		if c.Action == "add" {
			return true
		}
	}
	return false
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// backUp copies the file about to change into the import's backup folder and notes
// it. A file that is not there yet needs no copy.
func backUp(req protocol.ImportRequest, path, rel string, res *protocol.ImportResult) error {
	resolved, err := fsutil.ResolveForWrite(path)
	if err != nil {
		return err
	}
	done, err := addonsdk.BackupFile(req.BackupDir, resolved, rel)
	if err != nil {
		return err
	}
	if done {
		res.BackedUp = append(res.BackedUp, rel)
	}
	return nil
}

// profileDiff names the fields in which two profiles differ, by their rbt.yaml
// keys; it never prints a value. A blank api_token in the bundle is unset, not a
// difference: an export without --with-rbt-tokens sends every token blank (D-28).
// The bug patterns are compared as the patterns they mean (effectivePatterns):
// an old bug_from_branch X equals bug_patterns [X] (D-22), and any other
// difference in either key is named bug_patterns (B-WR-03).
func profileDiff(have, want Profile) []string {
	var out []string
	for _, f := range profileFields {
		if f.key == "api_token" && want.APIToken == "" || f.key == "bug_from_branch" {
			continue
		}
		if f.boolean && *have.boolField(f.key) != *want.boolField(f.key) ||
			!f.boolean && *have.strField(f.key) != *want.strField(f.key) {
			out = append(out, f.key)
		}
	}
	if !slices.Equal(have.effectivePatterns(), want.effectivePatterns()) {
		out = append(out, "bug_patterns")
	}
	if !slices.Equal(have.Extra, want.Extra) {
		out = append(out, "extra")
	}
	return out
}

// mergeProfiles merges the bundle's profiles, default and links into m, existing
// wins, and reports whether it changed anything.
func mergeProfiles(m, bundle *model) (p planned, changed bool, err error) {
	for _, bp := range bundle.file.Profiles {
		if i := m.find(bp.Name); i >= 0 {
			if diff := profileDiff(m.entries[i].p, bp); len(diff) > 0 {
				p.add("keep", "profile", bp.Name, "kept your profile; differs in "+strings.Join(diff, ", "))
			} else {
				p.add("same", "profile", bp.Name, "")
			}
			continue
		}
		m.ensureSeq()
		node := profileNode(bp)
		yamlio.SeqAppend(m.seq, node)
		m.entries = append(m.entries, entry{node: node, p: bp, ok: true})
		m.file.Profiles = append(m.file.Profiles, bp)
		changed = true
		p.add("add", "profile", bp.Name, "")
	}

	if d := bundle.file.Default; d != "" {
		switch {
		case m.file.Default == d:
			p.add("same", "default", d, "")
		case m.file.Default != "":
			p.add("keep", "default", d, "kept your default "+m.file.Default)
		case m.find(d) < 0:
			p.add("skip", "default", d, "no profile "+d+" here")
		default:
			setDefaultNode(m.root, d)
			m.file.Default = d
			changed = true
			p.add("add", "default", d, "")
		}
	}

	for _, l := range bundle.file.Links {
		if err := validLinkKey(l.Repo); err != nil {
			p.add("skip", "link", matcher.Sanitize(l.Repo), err.Error())
			continue
		}
		if at := linkItems(linksSeq(m.root), l.Repo); len(at) > 0 {
			have, _ := decodeLink(linksSeq(m.root).Content[at[0]])
			if have.Profile == l.Profile {
				p.add("same", "link", l.Repo, "")
			} else {
				p.add("keep", "link", l.Repo, fmt.Sprintf("kept your link to %s; bundle had %s", have.Profile, l.Profile))
			}
			continue
		}
		if m.find(l.Profile) < 0 {
			p.add("skip", "link", l.Repo, "no profile "+l.Profile+" here")
			continue
		}
		seq, err := ensureLinksSeq(m.root)
		if err != nil {
			return p, false, err
		}
		yamlio.SeqAppend(seq, yamlio.NewMapping("repo", l.Repo, "profile", l.Profile))
		changed = true
		p.add("add", "link", l.Repo, "")
	}
	return p, changed, nil
}

// warnWaitingLinks names the imported links whose repo this machine does not have
// registered yet. Patterns never wait. When the repo list cannot be had, or is cut
// short, nothing is claimed.
func warnWaitingLinks(ctx addonsdk.Context, res *protocol.ImportResult) {
	repos, truncated, err := (&App{Ctx: ctx}).listRepos()
	if err != nil || truncated {
		return
	}
	have := map[string]bool{}
	for _, r := range repos {
		have[entryKey(r)] = true
	}
	var waiting []string
	for _, c := range res.Changes {
		if c.Kind == "link" && c.Action != "skip" && !isGlob(c.Subject) && !have[c.Subject] && !slices.Contains(waiting, c.Subject) {
			waiting = append(waiting, c.Subject)
		}
	}
	if len(waiting) > 0 {
		res.Warnings = append(res.Warnings, "links waiting for their repo: "+strings.Join(waiting, ", "))
	}
}

// importRecords merges the bundle's bugs and review request aliases into the store.
func importRecords(req protocol.ImportRequest, store *RecordStore, bundle *recModel, res *protocol.ImportResult) error {
	if req.DryRun {
		data, err := fsutil.ReadResolved(store.Path, StoreMax)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		doc, comment, err := parseDocFor(recordsFile, data)
		if err != nil {
			return err
		}
		if doc == nil {
			doc = bootstrap(comment)
		}
		m, err := buildRecModel(doc.Content[0])
		if err != nil {
			return err
		}
		p, _ := mergeRecords(m, bundle)
		res.Changes = append(res.Changes, p.changes...)
		if hasChange(p.changes) && fileExists(store.Path) {
			res.BackedUp = append(res.BackedUp, recordsFile)
		}
		return nil
	}
	var p planned
	err := store.mutate(func(m *recModel) (bool, error) {
		var changed bool
		p, changed = mergeRecords(m, bundle)
		if !changed {
			return false, nil
		}
		if err := backUp(req, store.Path, recordsFile, res); err != nil {
			return false, err
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	res.Changes = append(res.Changes, p.changes...)
	return nil
}

// requestDiff names the fields in which two requests for the same (server, id)
// differ.
func requestDiff(have, want Request) []string {
	var out []string
	if have.ServerSource != want.ServerSource {
		out = append(out, "server_source")
	}
	if have.Repo != want.Repo {
		out = append(out, "repo")
	}
	if have.Note != want.Note {
		out = append(out, "note")
	}
	hb, wb := slices.Clone(have.Bugs), slices.Clone(want.Bugs)
	slices.Sort(hb)
	slices.Sort(wb)
	if !slices.Equal(hb, wb) {
		out = append(out, "bugs")
	}
	if !have.Created.Equal(want.Created) {
		out = append(out, "created")
	}
	return out
}

// mergeRecords merges the bundle's bugs and requests into m, existing wins.
func mergeRecords(m, bundle *recModel) (p planned, changed bool) {
	recs := bundle.records()
	for _, bb := range recs.Bugs {
		if i := m.findBug(bb.ID); i >= 0 {
			have := m.bugs[i].b
			var diff []string
			if have.Title != bb.Title {
				diff = append(diff, "title")
			}
			if have.Note != bb.Note {
				diff = append(diff, "note")
			}
			if have.Profile != bb.Profile {
				diff = append(diff, "profile")
			}
			if len(diff) > 0 {
				p.add("keep", "bug", bb.ID, "kept your bug; differs in "+strings.Join(diff, ", "))
			} else {
				p.add("same", "bug", bb.ID, "")
			}
			continue
		}
		// bugNode keeps the profile key. An older add-on importing such a file rebuilds
		// bug nodes and drops it, which only costs the link template choice.
		node := bugNode(bb)
		yamlio.SeqAppend(m.seqFor("bugs"), node)
		m.bugs = append(m.bugs, recBug{node: node, b: bb, ok: true})
		changed = true
		p.add("add", "bug", bb.ID, "")
	}

	for _, q := range recs.Requests {
		bundleHad := fmt.Sprintf("bundle had %s #%d", q.Server, q.ID)
		if i := m.findReq(q.Alias); i >= 0 {
			have := m.reqs[i].q
			switch {
			case have.ID != q.ID || normServer(have.Server) != normServer(q.Server):
				p.add("keep", "alias", q.Alias, "kept your alias; "+bundleHad)
			case len(requestDiff(have, q)) > 0:
				p.add("keep", "alias", q.Alias, "kept your alias; differs in "+strings.Join(requestDiff(have, q), ", "))
			default:
				p.add("same", "alias", q.Alias, "")
			}
			continue
		}
		if other, ok := (Records{Requests: requestsOf(m)}).byID(q.Server, q.ID); ok {
			p.add("keep", "alias", q.Alias, fmt.Sprintf("review request %d is already recorded as alias %s; %s", q.ID, other.Alias, bundleHad))
			continue
		}
		for _, id := range m.ensureBugs(q.Bugs, "") {
			p.add("add", "bug", id, "filed under alias "+q.Alias)
		}
		node := requestNode(q)
		yamlio.SeqAppend(m.seqFor("requests"), node)
		m.reqs = append(m.reqs, recReq{node: node, q: q, ok: true})
		changed = true
		p.add("add", "alias", q.Alias, "")
	}
	return p, changed
}

// requestsOf lists the usable requests of m.
func requestsOf(m *recModel) []Request {
	var out []Request
	for _, e := range m.reqs {
		if e.ok {
			out = append(out, e.q)
		}
	}
	return out
}

// importState unites the bundle's declined link offers with this machine's: a repo
// already declined keeps the user's own date. The memory is a convenience, so a
// failure is a warning and never fails the import.
func importState(ctx addonsdk.Context, req protocol.ImportRequest, in State, res *protocol.ImportResult) {
	const kind, subject = "link offers", "declined link offers"
	if len(in.DeclinedLinks) == 0 {
		return
	}
	if ctx.StateDir == "" {
		res.Warnings = append(res.Warnings, "the bundle's link-offer memory was not imported: MW_STATE_DIR is unset")
		return
	}
	have, err := LoadState(ctx.StateDir)
	if err != nil {
		res.Warnings = append(res.Warnings, "the bundle's link-offer memory was not imported: "+err.Error())
		return
	}
	var fresh []string
	skipped := 0
	for key := range in.DeclinedLinks {
		switch {
		case checkValue("repo name", key) != nil || key == "" || len(key) > maxLinkKey:
			skipped++
		case have.DeclinedLinks[key].IsZero():
			fresh = append(fresh, key)
		}
	}
	if skipped > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d declined link offers in the bundle were left out: not a repo name", skipped))
	}
	if len(fresh) == 0 {
		res.Changes = append(res.Changes, protocol.Change{Action: "same", Kind: kind, Subject: subject})
		return
	}
	slices.Sort(fresh)
	note := countOf(len(fresh), "entry", "entries")
	if req.DryRun {
		if fileExists(statePath(ctx.StateDir)) {
			res.BackedUp = append(res.BackedUp, "state.json")
		}
	} else {
		if err := backUp(req, statePath(ctx.StateDir), "state.json", res); err != nil {
			res.Warnings = append(res.Warnings, "the bundle's link-offer memory was not imported: "+err.Error())
			return
		}
		err := updateState(ctx.StateDir, func(s *State) bool {
			added := false
			for _, key := range fresh {
				if _, exists := s.DeclinedLinks[key]; !exists {
					s.DeclinedLinks[key] = in.DeclinedLinks[key].UTC().Truncate(time.Second)
					added = true
				}
			}
			return added
		})
		if err != nil {
			res.Warnings = append(res.Warnings, "the bundle's link-offer memory was not imported: "+err.Error())
			return
		}
	}
	res.Changes = append(res.Changes, protocol.Change{Action: "add", Kind: kind, Subject: subject, Note: note})
}

// importCookie writes the bundle's cookie file when this machine has none.
func importCookie(req protocol.ImportRequest, home string, data []byte, res *protocol.ImportResult) {
	const kind, subject = "cookie", "rbt cookies"
	target := "~/" + cookieFile
	if fileExists(filepath.Join(home, cookieFile)) {
		res.Changes = append(res.Changes, protocol.Change{Action: "keep", Kind: kind, Subject: subject, Note: "kept your " + target})
		return
	}
	if req.DryRun {
		res.Changes = append(res.Changes, protocol.Change{Action: "add", Kind: kind, Subject: subject, Note: "would write " + target})
		return
	}
	written, err := writeCookieIfAbsent(home, data)
	switch {
	case err != nil:
		res.Changes = append(res.Changes, protocol.Change{Action: "fail", Kind: kind, Subject: subject, Note: err.Error()})
	case written:
		res.Changes = append(res.Changes, protocol.Change{Action: "add", Kind: kind, Subject: subject, Note: "wrote " + target})
	default:
		res.Changes = append(res.Changes, protocol.Change{Action: "keep", Kind: kind, Subject: subject, Note: "kept your " + target})
	}
}

// writeCookieIfAbsent writes the cookie file under home with mode 0600, and only
// when nothing stands at that path: not a file, not a directory, not a symlink,
// not even a dangling one. It looks with Lstat and then creates the file with
// O_CREAT|O_EXCL|O_NOFOLLOW, so a file or link that appears in between is never
// followed, truncated or replaced; that race too ends as kept. A half-written file
// this call created is removed again. written reports whether it created the file.
func writeCookieIfAbsent(home string, data []byte) (written bool, err error) {
	path := filepath.Join(home, cookieFile)
	if _, err := os.Lstat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return false, err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return false, err
	}
	return true, nil
}
