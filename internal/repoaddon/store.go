package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
)

// StoreMax caps the repo.yaml bytes read before parsing (T-02-03).
const StoreMax = 4 << 20

// schemaVersion is the repo.yaml schema this add-on reads and writes.
const schemaVersion = 1

// profileKeys are the keys of a profile entry, in the order the tool writes
// them. Anything else in an entry is kept and warned about.
var profileKeys = []string{"alias", "parent", "dir", "project", "version", "remote", "ref", "ref_type"}

// profileKeyComments is the one-line comment written after each profileKeys
// entry (D-30), so a user reading repo.yaml sees what every key is for.
var profileKeyComments = map[string]string{
	"alias":    "short name you jump with",
	"parent":   "folder that holds the checkout",
	"dir":      "checkout folder name",
	"project":  "project name",
	"version":  "project version",
	"remote":   "git remote URL",
	"ref":      "branch, tag or commit to check out",
	"ref_type": "kind of ref: branch, tag or commit",
}

// Store is repo.yaml: the registered profiles. Path is MW_ADDON_CONFIG
// (<config>/repo.yaml) and Home the user's home directory for "~/" expansion.
//
// Every write (Add, Update, Remove) is a locked read-modify-write through
// fsutil.UpdateFile that edits the YAML node tree and never re-marshals a Go
// struct, so a hand-edited file keeps what the tool did not touch (CONF-04):
// comments, the spelling of untouched scalars (an unquoted 7.10 stays 7.10) and
// unknown keys. The YAML encoder does not model blank lines or the spacing
// before an inline comment, so they do not survive an edit that changes the
// file (accepted: CONF-04 names comments and scalar spelling only); an edit that
// changes nothing leaves the bytes untouched. A file that does not
// parse, or whose schema is newer than 1, is never rewritten: the command fails
// with the line and the file stays byte-identical.
//
// Every entry the tool writes lists every profileKeys key, blank ("") when unset
// (a blank loads exactly like an absent key), each followed by its one-line
// profileKeyComments comment; a key that already has a line comment of its own
// keeps it and gets none of ours (D-30, D-31). Missing keys and comments are
// added when the tool saves an entry anyway and, for the whole file, by Fill,
// which `my-workspace config edit repo` runs through `__fill` before the editor
// opens. A plain read (Load, ls, jump, doctor, the queries) never writes (D-32).
type Store struct {
	Path, Home string
}

// AddOptions tunes Store.Add.
type AddOptions struct {
	// SkipRegistered silently drops profiles whose path is already registered
	// instead of failing.
	SkipRegistered bool
	// InLock, when set, runs after validation and before the file is encoded,
	// with the profiles currently in the file. Its error aborts the write.
	InLock func(current []Profile) error
}

// entry is one element of the profiles sequence.
type entry struct {
	node *yamlio.Node
	p    Profile
	ok   bool // false: skipped by Load (kept in the file untouched)
}

// state is a parsed repo.yaml.
type state struct {
	doc           *yamlio.Node // nil for an empty or comment-only file
	root          *yamlio.Node // the top-level mapping; nil with doc
	seq           *yamlio.Node // the profiles sequence; nil when absent
	schemaMissing bool
	comment       string // text of a comment-only file, to carry into the bootstrap
}

var yamlLineRE = regexp.MustCompile(`line (\d+): (.*)`)

// parseError turns a YAML library error into `repo.yaml line N: msg`.
func parseError(err error) error {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	if m := yamlLineRE.FindStringSubmatch(msg); m != nil {
		return fmt.Errorf("repo.yaml line %s: %s", m[1], strings.SplitN(m[2], "\n", 2)[0])
	}
	return fmt.Errorf("repo.yaml: %s", strings.SplitN(msg, "\n", 2)[0])
}

func lineErr(n *yamlio.Node, format string, args ...any) error {
	return fmt.Errorf("repo.yaml line %d: %s", n.Line, fmt.Sprintf(format, args...))
}

// parse reads the bytes of repo.yaml into a state.
func parse(data []byte) (*state, error) {
	n, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return nil, parseError(err)
	}
	st := &state{}
	// An empty or comment-only file, a bare "---" and a document that is only
	// "null" or "~" all mean "no profiles yet" and are bootstrapped on write (WR-07).
	if n.Kind == 0 || len(n.Content) == 0 || isNullDocument(n) {
		var comments []string
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimRight(line, " \t\r")
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				comments = append(comments, strings.TrimSpace(line))
			}
		}
		st.comment = strings.Join(comments, "\n")
		return st, nil
	}
	st.doc = n
	st.root = n.Content[0]
	if st.root.Kind != yamlio.MappingNode {
		return nil, lineErr(st.root, "the top level must be a mapping with schema and profiles")
	}
	if _, v, idx := yamlio.MapLookup(st.root, "schema"); idx < 0 {
		st.schemaMissing = true
	} else {
		ver, err := strconv.Atoi(v.Value)
		if v.Kind != yamlio.ScalarNode || err != nil {
			return nil, lineErr(v, "schema must be an integer")
		}
		if ver > schemaVersion {
			return nil, lineErr(v, "schema %d is newer than this add-on supports (%d); upgrade my-workspace-repo", ver, schemaVersion)
		}
	}
	if _, v, idx := yamlio.MapLookup(st.root, "profiles"); idx >= 0 {
		switch {
		case v.Kind == yamlio.SequenceNode:
			st.seq = v
		case v.Kind == yamlio.ScalarNode && v.Tag == "!!null":
			// "profiles:" with nothing after it: an empty list, replaced on write.
		default:
			return nil, lineErr(v, "profiles must be a list")
		}
	}
	return st, nil
}

// isNullDocument reports a document whose only content is a null scalar.
func isNullDocument(n *yamlio.Node) bool {
	return n.Kind == yamlio.DocumentNode && len(n.Content) == 1 &&
		n.Content[0].Kind == yamlio.ScalarNode && n.Content[0].Tag == "!!null"
}

// scalarOf returns a node's text, "" for null, and ok=false for a non-scalar.
func scalarOf(n *yamlio.Node) (string, bool) {
	if n.Kind != yamlio.ScalarNode {
		return "", false
	}
	if n.Tag == "!!null" {
		return "", true
	}
	return n.Value, true
}

// entries reads the profiles sequence. warns carries one line per problem.
func (st *state) entries(home string) (es []entry, warns []string) {
	if st.seq == nil {
		return nil, nil
	}
	for i, item := range st.seq.Content {
		e := entry{node: item}
		if item.Kind != yamlio.MappingNode {
			warns = append(warns, fmt.Sprintf("repo.yaml line %d: profiles[%d]: not a mapping, ignored", item.Line, i))
			es = append(es, e)
			continue
		}
		e.p.Line = item.Line
		bad := false
		seen := map[string]bool{}
		for j := 0; j+1 < len(item.Content); j += 2 {
			k, v := item.Content[j], item.Content[j+1]
			known := false
			for _, name := range profileKeys {
				if k.Value == name {
					known = true
				}
			}
			if !known {
				warns = append(warns, fmt.Sprintf("repo.yaml line %d: profiles[%d].%s: unknown key, kept", k.Line, i, k.Value))
				continue
			}
			// Load keeps the last of two equal keys but the node editor finds the
			// first, so an edit would report success and change nothing (WR-08):
			// refuse the entry, as config.yaml refuses duplicate keys.
			if seen[k.Value] {
				warns = append(warns, fmt.Sprintf("repo.yaml line %d: profiles[%d].%s: duplicate key, entry ignored", k.Line, i, k.Value))
				bad = true
				continue
			}
			seen[k.Value] = true
			text, ok := scalarOf(v)
			if !ok {
				warns = append(warns, fmt.Sprintf("repo.yaml line %d: profiles[%d].%s: not a plain value, entry ignored", k.Line, i, k.Value))
				bad = true
				continue
			}
			switch k.Value {
			case "alias":
				e.p.Alias = text
			case "parent":
				e.p.Parent = text
			case "dir":
				e.p.Dir = text
			case "project":
				e.p.Project = text
			case "version":
				e.p.Version = text
			case "remote":
				e.p.Remote = text
			case "ref":
				e.p.Ref = text
			case "ref_type":
				e.p.RefType = text
			}
		}
		if !bad && (e.p.Parent == "" || e.p.Dir == "") {
			warns = append(warns, fmt.Sprintf("repo.yaml line %d: profiles[%d]: needs parent and dir, entry ignored", item.Line, i))
			bad = true
		}
		if !bad && !parentIsAbsolute(e.p.Parent, home) {
			warns = append(warns, fmt.Sprintf("repo.yaml line %d: profiles[%d]: parent must be an absolute path or start with ~/, entry ignored", item.Line, i))
			bad = true
		}
		e.ok = !bad
		es = append(es, e)
	}
	return es, warns
}

// profiles returns the usable profiles of the entries.
func profilesOf(es []entry) []Profile {
	var out []Profile
	for _, e := range es {
		if e.ok {
			out = append(out, e.p)
		}
	}
	return out
}

// Load reads the profiles, in file order. A missing file is no profiles and no
// error. warnings describe recoverable problems (missing schema, unknown keys,
// entries left out); an error means the file cannot be used.
func (s *Store) Load() ([]Profile, []string, error) {
	data, err := fsutil.ReadResolved(s.Path, StoreMax)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return s.decode(data)
}

// decode reads the profiles out of the bytes of repo.yaml, with Load's warnings.
// Export decodes the bytes it sends, so the profiles it reports are the ones in
// the bundled file.
func (s *Store) decode(data []byte) ([]Profile, []string, error) {
	st, err := parse(data)
	if err != nil {
		return nil, nil, err
	}
	var warns []string
	if st.doc != nil && st.schemaMissing {
		warns = append(warns, "repo.yaml: schema is missing, reading it as 1")
	}
	es, ew := st.entries(s.Home)
	return profilesOf(es), append(warns, ew...), nil
}

// identity is the absolute path a profile points at, symlinks resolved when the
// directory exists.
func (s *Store) identity(p Profile) string {
	path := p.Path(s.Home)
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

// parentIsAbsolute reports whether parent is absolute once a leading "~/" is
// expanded. "~user/..." and any relative path are not: they would resolve against
// the current directory and make the profile point somewhere new in every shell
// (WR-09).
func parentIsAbsolute(parent, home string) bool {
	return filepath.IsAbs(ExpandHome(parent, home))
}

// validateProfile checks one profile's own fields, as a new profile: its alias
// must pass ValidateAlias.
func validateProfile(p Profile, home string) error {
	return validateProfileChange(p, "", home)
}

// validateProfileChange checks the profile p that replaces one whose alias was
// origAlias. The reserved-word rule applies only to an alias being set or changed:
// a stored alias that a later release reserved stays editable, so the entry can
// still be edited, moved or repointed (WR-01). Its charset and length are still
// checked.
func validateProfileChange(p Profile, origAlias, home string) error {
	if p.Parent == "" {
		return errors.New("parent directory is empty")
	}
	if !parentIsAbsolute(p.Parent, home) {
		return fmt.Errorf("parent %q is not an absolute path (use an absolute path or ~/...)", matcher.Sanitize(p.Parent))
	}
	if err := ValidateDir(p.Dir); err != nil {
		return err
	}
	// The same checks the form and the editor run, so the flag paths cannot store
	// what they would refuse (WR-05).
	for _, f := range []struct{ name, value string }{
		{"project", p.Project}, {"version", p.Version}, {"remote", p.Remote}, {"ref", p.Ref},
	} {
		if err := noControl(f.value); err != nil {
			return fmt.Errorf("%s %s", f.name, err)
		}
	}
	if strings.TrimSpace(p.Project) == "" {
		return errors.New("project is required")
	}
	if p.Alias != "" {
		check := ValidateAlias
		if p.Alias == origAlias {
			check = validateAliasShape
		}
		if err := check(p.Alias); err != nil {
			return err
		}
	}
	if p.RefType != "" {
		if err := ValidateRefType(p.RefType); err != nil {
			return err
		}
	}
	return nil
}

// checkUnique reports whether p collides with an existing entry other than the
// one at skip (-1 for none): the same path, or the same alias.
func (s *Store) checkUnique(p Profile, es []entry, skip int) error {
	id := s.identity(p)
	for i, e := range es {
		if !e.ok || i == skip {
			continue
		}
		if s.identity(e.p) == id {
			return &registeredError{path: id, name: e.p.Name()}
		}
		if p.Alias != "" && e.p.Alias == p.Alias {
			return fmt.Errorf("alias %q is already used by %s", p.Alias, matcher.Sanitize(CollapseHome(s.identity(e.p), s.Home)))
		}
	}
	return nil
}

type registeredError struct{ path, name string }

func (e *registeredError) Error() string {
	return fmt.Sprintf("%s is already registered as %s", matcher.Sanitize(e.path), matcher.Sanitize(e.name))
}

// profileNode builds a new entry node: every profileKeys entry, in the documented
// order, an unset one as an empty string, each with its profileKeyComments
// comment. An empty value loads exactly like an absent key, so the file shows
// each field the entry can have.
func profileNode(p Profile) *yamlio.Node {
	m := yamlio.NewMapping()
	for _, key := range profileKeys {
		yamlio.MapSetScalar(m, key, profileField(p, key))
		k, v, _ := yamlio.MapLookup(m, key)
		commentKey(k, v)
	}
	return m
}

// hasLineComment reports whether the key k with value v already carries a line
// comment: the decoder puts `key: v # c` on the value node, or on the key node
// when the value is null (`key: # c`).
func hasLineComment(k, v *yamlio.Node) bool {
	return k.LineComment != "" || v.LineComment != ""
}

// commentKey gives the profileKeys key k (value v) its profileKeyComments
// comment unless it has a line comment already, and reports whether it added
// one. The comment goes where the decoder would put it, so decoding and
// re-encoding the file gives the same bytes.
func commentKey(k, v *yamlio.Node) bool {
	text := profileKeyComments[k.Value]
	if text == "" || hasLineComment(k, v) {
		return false
	}
	if v.Kind == yamlio.ScalarNode && v.Tag == "!!null" {
		k.LineComment = "# " + text
	} else {
		v.LineComment = "# " + text
	}
	return true
}

// profileField is the value of the profileKeys entry key.
func profileField(p Profile, key string) string {
	switch key {
	case "alias":
		return p.Alias
	case "parent":
		return p.Parent
	case "dir":
		return p.Dir
	case "project":
		return p.Project
	case "version":
		return p.Version
	case "remote":
		return p.Remote
	case "ref":
		return p.Ref
	case "ref_type":
		return p.RefType
	}
	return ""
}

// fillProfileKeys inserts every absent profileKeys entry into the entry mapping
// node as an empty string, right after the nearest preceding known key that is
// present (at the start when none is), and gives every profileKeys key without a
// line comment its profileKeyComments comment. It never changes a value, an
// unknown key or a comment that is there, and reports whether it added anything.
// A flow entry it changes becomes a block entry (comments do not fit in a flow
// mapping; the meaning is the same). The tool calls it on an entry it is writing
// anyway and from Fill, so a plain read never rewrites the file.
func fillProfileKeys(node *yamlio.Node) bool {
	if node == nil || node.Kind != yamlio.MappingNode {
		return false
	}
	changed := false
	after := -1 // index in node.Content of the value of the nearest preceding present key
	for _, key := range profileKeys {
		if k, v, idx := yamlio.MapLookup(node, key); idx >= 0 {
			after = idx + 1
			changed = commentKey(k, v) || changed
			continue
		}
		at := after + 1
		kn, vn := yamlio.NewScalar(key), yamlio.NewScalar("")
		commentKey(kn, vn)
		if at == 0 && len(node.Content) > 0 {
			// A comment above the entry's first key stays above the entry: it moves
			// to the new first key.
			first := node.Content[0]
			kn.HeadComment, first.HeadComment = first.HeadComment, ""
		}
		node.Content = append(node.Content, nil, nil)
		copy(node.Content[at+2:], node.Content[at:])
		node.Content[at], node.Content[at+1] = kn, vn
		after = at + 1
		changed = true
	}
	if changed {
		node.Style &^= yamlio.FlowStyle
	}
	return changed
}

// bootstrap turns an empty or comment-only file into `schema: 1` and an empty
// block list; a comment-only file's text becomes the head comment.
func (st *state) bootstrap() {
	root := yamlio.NewMapping("schema", "1")
	root.Content[1] = &yamlio.Node{Kind: yamlio.ScalarNode, Tag: "!!int", Value: "1"}
	st.root = root
	st.doc = yamlio.NewDocument(root)
	if st.comment != "" {
		st.doc.HeadComment = st.comment
	}
	st.ensureSeq()
}

// ensureSeq makes st.seq a block sequence under the profiles key.
func (st *state) ensureSeq() {
	if st.seq != nil {
		st.seq.Style &^= yamlio.FlowStyle
		return
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	if _, v, idx := yamlio.MapLookup(st.root, "profiles"); idx >= 0 {
		*v = *seq
		st.seq = v
		return
	}
	st.root.Content = append(st.root.Content, yamlio.NewScalar("profiles"), seq)
	st.seq = seq
}

// edit runs fn on the parsed file inside the lock and writes the result.
func (s *Store) edit(fn func(st *state, es []entry) (changed bool, err error)) error {
	return fsutil.UpdateFile(s.Path, 0o600, StoreMax, func(old []byte) ([]byte, error) {
		st, err := parse(old)
		if err != nil {
			return nil, err
		}
		fresh := st.doc == nil
		if fresh {
			st.bootstrap()
		}
		es, _ := st.entries(s.Home)
		changed, err := fn(st, es)
		if err != nil {
			return nil, err
		}
		if !changed {
			return old, nil
		}
		st.blockSeqForBlockEntries()
		return yamlio.Encode(st.doc)
	})
}

// blockSeqForBlockEntries turns a flow profiles list (`profiles: [{...}]`) into
// a block list when one of its entries became a block entry (fillProfileKeys
// does that to add comments): the encoder would otherwise write that entry in
// flow style with comments inside the braces.
func (st *state) blockSeqForBlockEntries() {
	if st.seq == nil || st.seq.Style&yamlio.FlowStyle == 0 {
		return
	}
	for _, item := range st.seq.Content {
		if item.Kind == yamlio.MappingNode && item.Style&yamlio.FlowStyle == 0 {
			st.seq.Style &^= yamlio.FlowStyle
			return
		}
	}
}

// Fill adds, in one locked write, every missing profileKeys key and comment to
// each usable entry (fillProfileKeys) and reports whether it changed the file
// (D-32). It never changes a value; entries Load skips, unknown keys and the
// user's comments are left as they are. Nothing to add means no write, so a
// second Fill leaves the bytes and the mtime alone. A missing file is no change
// and creates nothing (not even the directory or the lock file); a file that
// does not parse, or whose schema is newer, is the error and stays untouched.
func (s *Store) Fill() (bool, error) {
	if _, err := fsutil.ReadResolved(s.Path, StoreMax); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	filled := false
	err := s.edit(func(st *state, es []entry) (bool, error) {
		for _, e := range es {
			if e.ok && fillProfileKeys(e.node) {
				filled = true
			}
		}
		return filled, nil
	})
	if err != nil {
		return false, err
	}
	return filled, nil
}

// view is edit without the write: it reads repo.yaml (a missing file is no
// profiles) and runs fn on the parsed state, never taking the lock, creating a
// directory or touching a byte. fn must not change the state; its changed result
// is ignored. A dry run (MergeOptions.DryRun) goes through it, because the locked
// path would leave a lock file behind.
func (s *Store) view(fn func(st *state, es []entry) (bool, error)) error {
	old, err := fsutil.ReadResolved(s.Path, StoreMax)
	if errors.Is(err, os.ErrNotExist) {
		old = nil
	} else if err != nil {
		return err
	}
	st, err := parse(old)
	if err != nil {
		return err
	}
	if st.doc == nil {
		st.bootstrap()
	}
	es, _ := st.entries(s.Home)
	_, err = fn(st, es)
	return err
}

// Add appends the profiles to repo.yaml and returns the ones actually added. A
// profile whose path (or alias) is already registered is an error, unless
// o.SkipRegistered, which drops a registered path silently.
func (s *Store) Add(ps []Profile, o AddOptions) ([]Profile, error) {
	var added []Profile
	err := s.edit(func(st *state, es []entry) (bool, error) {
		if o.InLock == nil && len(ps) == 0 {
			return false, nil
		}
		var fresh []entry
		for _, p := range ps {
			if err := validateProfile(p, s.Home); err != nil {
				return false, err
			}
			all := append(append([]entry(nil), es...), fresh...)
			if err := s.checkUnique(p, all, -1); err != nil {
				var re *registeredError
				if o.SkipRegistered && errors.As(err, &re) {
					continue
				}
				return false, err
			}
			added = append(added, p)
			fresh = append(fresh, entry{p: p, ok: true})
		}
		if o.InLock != nil {
			if err := o.InLock(profilesOf(es)); err != nil {
				return false, err
			}
		}
		if len(added) == 0 {
			return false, nil
		}
		st.ensureSeq()
		for _, p := range added {
			yamlio.SeqAppend(st.seq, profileNode(p))
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return added, nil
}

// MergeOptions tunes Store.Merge.
type MergeOptions struct {
	// DryRun classifies the profiles and writes nothing; Backup is not called.
	DryRun bool
	// Backup runs inside the file lock, before the write, and only when something
	// will be written. Its error aborts the write.
	Backup func() error
}

// KeptProfile is a bundle profile whose path is registered here with other
// field values: the registered entry stays as it is. Fields names the
// differing keys, in repo.yaml order.
type KeptProfile struct {
	Profile Profile
	Fields  []string
}

// SkippedProfile is a bundle profile that was not usable (it fails the checks
// every profile passes before it is stored); Reason is the error text.
type SkippedProfile struct {
	Profile Profile
	Reason  string
}

// AliasLoss says which alias an AliasDropped profile gave up and who holds it.
// UsedBy is empty when the alias was dropped because it is a reserved subcommand
// name, not because another entry has it.
type AliasLoss struct{ Alias, UsedBy string }

// MergeResult classifies the bundle's profiles. A profile is in exactly one of
// Added, Same, Kept, AliasDropped and Skipped. AliasDropped holds the copies that
// were added without their alias, and AliasLost the same number of entries in the
// same order, naming the alias and the directory name of the entry that has it.
type MergeResult struct {
	Added, Same  []Profile
	Kept         []KeptProfile
	AliasDropped []Profile
	AliasLost    []AliasLoss
	Skipped      []SkippedProfile
}

// Merge applies bundle profiles to repo.yaml with existing-wins (D-13), in one
// locked write. A profile that fails validateProfile is Skipped. One whose path
// is already registered is Same when every field is equal (parent compared after
// "~/" is expanded) and Kept, naming the differing fields, otherwise; the
// registered entry is never changed. One whose path is new is Added, or, when its
// alias is taken by another entry (registered or added earlier in this call),
// added without the alias and listed in AliasDropped: losing a nickname is better
// than losing a registration. The same goes for a reserved alias (a subcommand
// name), which an older repo.yaml may hold. Nothing to append means no write and no Backup;
// otherwise Backup runs before the write, and with DryRun neither happens: a dry
// run reads the file without locking it, so not even a lock file appears.
func (s *Store) Merge(ps []Profile, o MergeOptions) (MergeResult, error) {
	var res MergeResult
	run := s.edit
	if o.DryRun {
		run = s.view
	}
	err := run(func(st *state, es []entry) (bool, error) {
		res = MergeResult{}
		byID := map[string]Profile{}
		aliases := map[string]Profile{}
		for _, e := range es {
			if !e.ok {
				continue
			}
			byID[s.identity(e.p)] = e.p
			if e.p.Alias != "" {
				aliases[e.p.Alias] = e.p
			}
		}
		var fresh []Profile
		for _, p := range ps {
			// A reserved alias costs the nickname, not the registration (WR-01).
			reserved := isReservedAlias(p.Alias)
			check := p
			if reserved {
				check.Alias = ""
			}
			if err := validateProfile(check, s.Home); err != nil {
				res.Skipped = append(res.Skipped, SkippedProfile{Profile: p, Reason: matcher.Sanitize(err.Error())})
				continue
			}
			id := s.identity(p)
			if cur, ok := byID[id]; ok {
				if fields := s.differing(cur, p); len(fields) > 0 {
					res.Kept = append(res.Kept, KeptProfile{Profile: p, Fields: fields})
				} else {
					res.Same = append(res.Same, p)
				}
				continue
			}
			add := p
			if reserved {
				add.Alias = ""
				res.AliasDropped = append(res.AliasDropped, add)
				res.AliasLost = append(res.AliasLost, AliasLoss{Alias: p.Alias})
			} else if holder, taken := aliases[p.Alias]; p.Alias != "" && taken {
				add.Alias = ""
				res.AliasDropped = append(res.AliasDropped, add)
				res.AliasLost = append(res.AliasLost, AliasLoss{Alias: p.Alias, UsedBy: holder.Dir})
			} else {
				res.Added = append(res.Added, p)
			}
			byID[id] = add
			if add.Alias != "" {
				aliases[add.Alias] = add
			}
			fresh = append(fresh, add)
		}
		if len(fresh) == 0 || o.DryRun {
			return false, nil
		}
		if o.Backup != nil {
			if err := o.Backup(); err != nil {
				return false, err
			}
		}
		st.ensureSeq()
		for _, p := range fresh {
			yamlio.SeqAppend(st.seq, profileNode(p))
		}
		return true, nil
	})
	if err != nil {
		return MergeResult{}, err
	}
	return res, nil
}

// differing names the fields in which two profiles of the same checkout differ,
// in repo.yaml order. Parents are compared with "~/" expanded.
func (s *Store) differing(a, b Profile) []string {
	var out []string
	for _, f := range []struct {
		key  string
		a, b string
	}{
		{"alias", a.Alias, b.Alias},
		{"parent", ExpandHome(a.Parent, s.Home), ExpandHome(b.Parent, s.Home)},
		{"dir", a.Dir, b.Dir},
		{"project", a.Project, b.Project},
		{"version", a.Version, b.Version},
		{"remote", a.Remote, b.Remote},
		{"ref", a.Ref, b.Ref},
		{"ref_type", a.RefType, b.RefType},
	} {
		if f.a != f.b {
			out = append(out, f.key)
		}
	}
	return out
}

// findOne returns the index of the single usable entry match selects.
func findOne(es []entry, match func(Profile) bool) (int, error) {
	idx := -1
	for i, e := range es {
		if !e.ok || !match(e.p) {
			continue
		}
		if idx >= 0 {
			return -1, errors.New("more than one profile matches")
		}
		idx = i
	}
	if idx < 0 {
		return -1, errors.New("no profile matches")
	}
	return idx, nil
}

// Update applies mutate to the single profile match selects and writes back only
// the fields that changed; a cleared field is written as an empty string, the key
// stays. When it writes the entry it also adds the profileKeys the entry lacks, as
// empty strings (fillProfileKeys); an Update that changes nothing writes nothing.
// It returns the updated profile.
func (s *Store) Update(match func(Profile) bool, mutate func(*Profile) error) (Profile, error) {
	var out Profile
	err := s.edit(func(st *state, es []entry) (bool, error) {
		i, err := findOne(es, match)
		if err != nil {
			return false, err
		}
		orig := es[i].p
		p := orig
		if err := mutate(&p); err != nil {
			return false, err
		}
		if err := validateProfileChange(p, orig.Alias, s.Home); err != nil {
			return false, err
		}
		if err := s.checkUnique(p, es, i); err != nil {
			return false, err
		}
		out = p
		return writeChanges(es[i].node, orig, p), nil
	})
	return out, err
}

// writeChanges writes into node the fields of p that differ from orig and
// reports whether the node changed; nothing differing is no write. When it writes
// it first adds the profileKeys the entry lacks, as empty strings
// (fillProfileKeys), so a field that is set for the first time lands at its
// documented position instead of at the end of the entry. A cleared field keeps
// its key, empty: it reads back as absent. Update and UpdateEach share it.
func writeChanges(node *yamlio.Node, orig, p Profile) bool {
	fields := []struct{ key, before, after string }{
		{"alias", orig.Alias, p.Alias},
		{"parent", orig.Parent, p.Parent},
		{"dir", orig.Dir, p.Dir},
		{"project", orig.Project, p.Project},
		{"version", orig.Version, p.Version},
		{"remote", orig.Remote, p.Remote},
		{"ref", orig.Ref, p.Ref},
		{"ref_type", orig.RefType, p.RefType},
	}
	dirty := false
	for _, f := range fields {
		dirty = dirty || f.before != f.after
	}
	if !dirty {
		return false
	}
	changed := fillProfileKeys(node)
	for _, f := range fields {
		if f.before == f.after {
			continue
		}
		changed = yamlio.MapSetScalar(node, f.key, f.after) || changed
	}
	return changed
}

// EachResult is the outcome of UpdateEach for one profile it was asked about: the
// profile as it was, as it would be (or is, after a real run), and why it was left
// alone when Err is set (then New is Old).
type EachResult struct {
	Old, New Profile
	Err      error
}

// UpdateEach runs fn on every usable profile, in file order, inside one locked
// read-modify-write, so a whole set of profiles changes or none does. fn returns
// the profile unchanged and no error when it does not concern it (not reported);
// a changed profile is validated and checked for uniqueness against the working
// set, which already holds the changes accepted before it, and then written like
// Update writes a field; an error from fn, a failed validation or a clash is
// reported with Err and not written. With dryRun it only reads (view: no lock, no
// directory, no byte written) and the results are what a real run would give. No
// accepted change leaves the file byte-identical. Only a structural problem (a file
// that cannot be read or parsed, a newer schema) is the returned error.
func (s *Store) UpdateEach(fn func(Profile) (Profile, error), dryRun bool) ([]EachResult, error) {
	var results []EachResult
	run := func(st *state, es []entry) (bool, error) {
		results = nil
		work := append([]entry(nil), es...)
		changed := false
		for i, e := range es {
			if !e.ok {
				continue
			}
			p, err := fn(e.p)
			if err == nil && p == e.p {
				continue
			}
			if err == nil {
				if err = validateProfileChange(p, e.p.Alias, s.Home); err == nil {
					err = s.checkUnique(p, work, i)
				}
			}
			if err != nil {
				results = append(results, EachResult{Old: e.p, New: e.p, Err: err})
				continue
			}
			results = append(results, EachResult{Old: e.p, New: p})
			work[i].p = p
			if !dryRun {
				changed = writeChanges(e.node, e.p, p) || changed
			}
		}
		return changed, nil
	}
	var err error
	if dryRun {
		err = s.view(run)
	} else {
		err = s.edit(run)
	}
	if err != nil {
		return nil, err
	}
	return results, nil
}

// Remove deletes the single profile match selects and returns it.
func (s *Store) Remove(match func(Profile) bool) (Profile, error) {
	var out Profile
	err := s.edit(func(st *state, es []entry) (bool, error) {
		i, err := findOne(es, match)
		if err != nil {
			return false, err
		}
		out = es[i].p
		yamlio.SeqRemove(st.seq, i)
		return true, nil
	})
	return out, err
}
