package rbtaddon

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
)

// This file is rbt.reviews.yaml, the add-on's record of review requests: which
// request (on which Review Board server) the user calls what, and under which
// bugs it is filed (RBT-06, D-24, D-25). A request id means something only on its
// own server, so a record is always (server, id) with an alias on top. The many
// to many link between bugs and requests lives in one place only, requests[].bugs
// (RESEARCH Pattern 7): one request can sit under several bugs or none, and a bug
// can hold several requests. The store follows rbt.yaml's discipline: locked
// read-modify-write on the YAML node tree, comments and unknown keys survive, a
// newer schema or an unparsable file is refused and never rewritten.

// recordsFile is the file in the config directory. A dotted name cannot collide
// with another add-on's <name>.yaml, because add-on names have no dot.
const recordsFile = "rbt.reviews.yaml"

// recordsSchema is the rbt.reviews.yaml schema this add-on reads and writes. It
// stays 1 when a bug gains the optional `profile` key: older readers keep unknown
// keys and only warn, so no reader misreads the file.
const recordsSchema = 1

// The reasons a request has the server it has (server_source).
const (
	sourceProfile = "profile" // the active rbt profile's server
	sourceFlag    = "flag"    // --server on the command
	sourceDerived = "derived" // read from the request the capture saw
)

// maxBugID is the longest bug id kept (a tracker key such as JIRA-1234).
const maxBugID = 64

// Bug is one bug (a tracker key) the user files review requests under.
type Bug struct {
	ID, Title, Note string
	// Profile is the rbt profile in use when the bug was created; its bug_url
	// builds the bug's tracker link. Optional: empty means the active profile.
	Profile string
}

// Request is one review request the user has named. Server is as the user or the
// profile gave it (comparison goes through normServer). Bugs are bug ids; none
// means unfiled.
type Request struct {
	Alias, Server            string
	ID                       int
	ServerSource, Repo, Note string
	Bugs                     []string
	Created                  time.Time
}

// Records is the decoded rbt.reviews.yaml in file order.
type Records struct {
	Bugs     []Bug
	Requests []Request
}

// byAlias finds the request with exactly this alias.
func (r Records) byAlias(alias string) (Request, bool) {
	for _, q := range r.Requests {
		if q.Alias == alias {
			return q, true
		}
	}
	return Request{}, false
}

// byID finds the request recorded for this review request on this server (servers
// compared after normalisation).
func (r Records) byID(server string, id int) (Request, bool) {
	want := normServer(server)
	for _, q := range r.Requests {
		if q.ID == id && normServer(q.Server) == want {
			return q, true
		}
	}
	return Request{}, false
}

// bug finds the bug with this id.
func (r Records) bug(id string) (Bug, bool) {
	for _, b := range r.Bugs {
		if b.ID == id {
			return b, true
		}
	}
	return Bug{}, false
}

// under lists the requests filed under the bug, in file order.
func (r Records) under(bugID string) []Request {
	var out []Request
	for _, q := range r.Requests {
		if slices.Contains(q.Bugs, bugID) {
			out = append(out, q)
		}
	}
	return out
}

// recentBugs is r's bugs most recently used first (D-19). A bug's recency is the
// newest created time among the requests filed under it, derived from the records
// without a schema change (research A5); a request with no created time counts as
// the oldest. Bugs without requests follow. Ties, and the bugs without requests,
// are in reverse file order, so a bug added later comes first.
func recentBugs(r Records) []Bug {
	latest := make(map[string]time.Time, len(r.Bugs))
	used := make(map[string]bool, len(r.Bugs))
	for _, q := range r.Requests {
		for _, id := range q.Bugs {
			used[id] = true
			if q.Created.After(latest[id]) {
				latest[id] = q.Created
			}
		}
	}
	out := slices.Clone(r.Bugs)
	slices.Reverse(out)
	slices.SortStableFunc(out, func(a, b Bug) int {
		if used[a.ID] != used[b.ID] {
			if used[a.ID] {
				return -1
			}
			return 1
		}
		return latest[b.ID].Compare(latest[a.ID])
	})
	return out
}

var aliasRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// validAlias refuses an alias that is not 1 to 64 characters of letters, digits,
// dot, underscore and hyphen starting with a letter or digit, or that is all
// digits (a bare number is a review request id, never an alias).
func validAlias(s string) error {
	if !aliasRE.MatchString(s) {
		return refuse("alias %q must be 1 to 64 characters: letters, digits, . _ -, starting with a letter or digit", matcher.Sanitize(s))
	}
	if strings.Trim(s, "0123456789") == "" {
		return refuse("alias %q is only digits; an alias must contain a letter so it is never mistaken for a review request id", s)
	}
	return nil
}

// validBugID refuses a bug id that is empty, longer than 64 characters or holds a
// tab, newline or any other control character (a record is printed as one line).
func validBugID(s string) error {
	if s == "" {
		return refuse("a bug id must not be empty")
	}
	if !utf8.ValidString(s) {
		return refuse("bug id is not valid UTF-8 text")
	}
	if utf8.RuneCountInString(s) > maxBugID {
		return refuse("bug id %q is longer than %d characters", matcher.Sanitize(s), maxBugID)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return refuse("bug id %q must not contain a tab, newline or other control character", matcher.Sanitize(s))
		}
	}
	return nil
}

// newBugID is validBugID plus two rules for an ID the add-on records from now on.
// It must not start with "-": such an ID cannot be passed back on a command line
// (the space form of --bug, alias add --bug and review update would read it as an
// option), and no tracker uses one. It must not start with the exact lower-case
// "alias:" or "bug:": those prefixes name a kind on input (D-15, `bug show
// bug:X`), so an ID carrying one could never be named on its own. Load keeps using
// validBugID, so a record already on disk with such an ID still loads and can be
// edited or removed; only new ones are refused.
func newBugID(s string) error {
	if err := validBugID(s); err != nil {
		return err
	}
	if strings.HasPrefix(s, "-") {
		return refuse("bug id %q must not start with \"-\" (it would be read as an option)", matcher.Sanitize(s))
	}
	if strings.HasPrefix(s, "alias:") || strings.HasPrefix(s, "bug:") {
		return refuse("bug id %q must not start with \"alias:\" or \"bug:\" (that prefix names a kind)", matcher.Sanitize(s))
	}
	return nil
}

// aliasArg is the alias in an argument that may be a whole search result line:
// the text from the first tab on is ignored, so `review update "$(review search
// fix)"` works. An alias can never contain a tab (D-27).
func aliasArg(s string) string {
	head, _, _ := strings.Cut(s, "\t")
	return head
}

// normServer is the form servers are compared in: lower-case scheme and host, no
// default port (:80 for http, :443 for https), no trailing slash. It is never
// stored; the record keeps what the user or the profile gave. A text that is not
// an absolute URL is compared lower-cased and trimmed of trailing slashes, so it
// still equals itself.
func normServer(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(strings.ToLower(s), "/")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	switch scheme {
	case "http":
		host = strings.TrimSuffix(host, ":80")
	case "https":
		host = strings.TrimSuffix(host, ":443")
	}
	out := scheme + "://"
	if u.User != nil {
		out += u.User.String() + "@"
	}
	out += host + strings.TrimRight(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

// checkServer refuses a server that is not an absolute http or https URL (a
// record whose server cannot be compared would let update post to the wrong one)
// and one that carries a user name or password.
func checkServer(s string) error {
	if err := checkValue("server", s); err != nil {
		return err
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return refuse("server %q must be an http or https URL such as https://rb.example.com", matcher.Sanitize(s))
	}
	if u.User != nil {
		// A record is printed by alias ls and kept in plain text: never a credential.
		return refuse("server must not carry a user name or password; rbt asks for credentials itself")
	}
	return nil
}

// validate checks every field of the request and returns it with its bugs
// de-duplicated.
func (q Request) validate() (Request, error) {
	if err := validAlias(q.Alias); err != nil {
		return q, err
	}
	if err := checkServer(q.Server); err != nil {
		return q, err
	}
	if q.ID <= 0 {
		return q, refuse("review request id must be a positive number")
	}
	switch q.ServerSource {
	case "", sourceProfile, sourceFlag, sourceDerived:
	default:
		return q, refuse("server_source %q must be profile, flag or derived", matcher.Sanitize(q.ServerSource))
	}
	for field, v := range map[string]string{"repo": q.Repo, "note": q.Note} {
		if err := checkValue(field, v); err != nil {
			return q, err
		}
	}
	q.Bugs = slices.Clone(q.Bugs)
	for _, b := range q.Bugs {
		if err := validBugID(b); err != nil {
			return q, err
		}
	}
	seen := map[string]bool{}
	kept := q.Bugs[:0]
	for _, b := range q.Bugs {
		if !seen[b] {
			seen[b] = true
			kept = append(kept, b)
		}
	}
	q.Bugs = kept
	return q, nil
}

// validate checks every field of the bug.
func (b Bug) validate() error {
	if err := validBugID(b.ID); err != nil {
		return err
	}
	if err := checkValue("title", b.Title); err != nil {
		return err
	}
	if err := checkValue("profile", b.Profile); err != nil {
		return err
	}
	return checkValue("note", b.Note)
}

// RecordStore is rbt.reviews.yaml. Path is <config dir>/rbt.reviews.yaml.
type RecordStore struct {
	Path string
	// Profile is the profile name written on bugs this store creates ("" writes none).
	Profile string
	// Warn, when set, is told of every name a save makes both an alias and a bug ID
	// (D-16); nil is silent.
	Warn func(string)
}

// recBug and recReq are one element of the bugs and requests sequences: its node,
// what it decoded to, and ok=false for an entry Load skipped (kept untouched).
type recBug struct {
	node *yamlio.Node
	b    Bug
	ok   bool
}

type recReq struct {
	node *yamlio.Node
	q    Request
	ok   bool
}

// recModel is a parsed rbt.reviews.yaml ready to be read or edited.
type recModel struct {
	root  *yamlio.Node
	bugs  []recBug
	reqs  []recReq
	warns []string
}

func recLineErr(n *yamlio.Node, format string, args ...any) error {
	return fmt.Errorf("%s line %d: %s", recordsFile, n.Line, fmt.Sprintf(format, args...))
}

func recLineWarn(n *yamlio.Node, format string, args ...any) string {
	return fmt.Sprintf("%s line %d: %s", recordsFile, n.Line, fmt.Sprintf(format, args...))
}

// seqOf returns the sequence under key, nil when the key is absent or null; any
// other shape is an error.
func seqOf(root *yamlio.Node, key string) (*yamlio.Node, error) {
	_, v, idx := yamlio.MapLookup(root, key)
	switch {
	case idx < 0, v.Kind == yamlio.ScalarNode && v.Tag == "!!null":
		return nil, nil
	case v.Kind == yamlio.SequenceNode:
		return v, nil
	}
	return nil, recLineErr(v, "%s must be a list", key)
}

// buildRecModel reads a root mapping. Entries that cannot be used are warned about
// and kept in the file.
func buildRecModel(root *yamlio.Node) (*recModel, error) {
	if root.Kind != yamlio.MappingNode {
		return nil, recLineErr(root, "the top level must be a mapping with schema, bugs and requests")
	}
	m := &recModel{root: root}
	if _, v, idx := yamlio.MapLookup(root, "schema"); idx < 0 {
		m.warns = append(m.warns, recordsFile+": schema is missing, reading it as 1")
	} else {
		ver, err := strconv.Atoi(v.Value)
		if v.Kind != yamlio.ScalarNode || err != nil {
			return nil, recLineErr(v, "schema must be an integer")
		}
		if ver > recordsSchema {
			return nil, recLineErr(v, "schema %d is newer than this add-on supports (%d); upgrade my-workspace-rbt", ver, recordsSchema)
		}
	}
	bugs, err := seqOf(root, "bugs")
	if err != nil {
		return nil, err
	}
	reqs, err := seqOf(root, "requests")
	if err != nil {
		return nil, err
	}
	if bugs != nil {
		m.readBugs(bugs)
	}
	if reqs != nil {
		m.readRequests(reqs)
	}
	return m, nil
}

// entryKeys walks the key/value pairs of one mapping entry; known keys go to set,
// whose result is a reason the value cannot be used. An unknown key is warned
// about and kept; a repeated key marks the entry unusable, because the node
// editor would find the first while Load kept the last.
func (m *recModel) entryKeys(item *yamlio.Node, what string, i int, known []string, set func(key string, v *yamlio.Node) string) (bad bool) {
	seen := map[string]bool{}
	for j := 0; j+1 < len(item.Content); j += 2 {
		k, v := item.Content[j], item.Content[j+1]
		if !slices.Contains(known, k.Value) {
			m.warns = append(m.warns, recLineWarn(k, "%s[%d].%s: unknown key, kept", what, i, k.Value))
			continue
		}
		if seen[k.Value] {
			m.warns = append(m.warns, recLineWarn(k, "%s[%d].%s: duplicate key, entry ignored", what, i, k.Value))
			bad = true
			continue
		}
		seen[k.Value] = true
		if msg := set(k.Value, v); msg != "" {
			m.warns = append(m.warns, recLineWarn(k, "%s[%d].%s: %s, entry ignored", what, i, k.Value, msg))
			bad = true
		}
	}
	return bad
}

func (m *recModel) readBugs(seq *yamlio.Node) {
	ids := map[string]bool{}
	for i, item := range seq.Content {
		e := recBug{node: item}
		if item.Kind != yamlio.MappingNode {
			m.warns = append(m.warns, recLineWarn(item, "bugs[%d]: not a mapping, ignored", i))
			m.bugs = append(m.bugs, e)
			continue
		}
		bad := m.entryKeys(item, "bugs", i, []string{"id", "title", "note", "profile"}, func(key string, v *yamlio.Node) string {
			text, ok := scalarOf(v)
			if !ok {
				return "not a plain value"
			}
			switch key {
			case "id":
				e.b.ID = text
			case "title":
				e.b.Title = text
			case "note":
				e.b.Note = text
			case "profile":
				e.b.Profile = text
			}
			return ""
		})
		if !bad {
			if err := e.b.validate(); err != nil {
				m.warns = append(m.warns, recLineWarn(item, "bugs[%d]: %v, entry ignored", i, err))
				bad = true
			} else if ids[e.b.ID] {
				m.warns = append(m.warns, recLineWarn(item, "bugs[%d]: bug %s appears twice, entry ignored", i, matcher.Sanitize(e.b.ID)))
				bad = true
			}
		}
		if e.ok = !bad; e.ok {
			ids[e.b.ID] = true
		}
		m.bugs = append(m.bugs, e)
	}
}

var requestKeys = []string{"alias", "server", "id", "server_source", "bugs", "repo", "note", "created"}

func (m *recModel) readRequests(seq *yamlio.Node) {
	aliases := map[string]bool{}
	byID := map[string]bool{}
	for i, item := range seq.Content {
		e := recReq{node: item}
		if item.Kind != yamlio.MappingNode {
			m.warns = append(m.warns, recLineWarn(item, "requests[%d]: not a mapping, ignored", i))
			m.reqs = append(m.reqs, e)
			continue
		}
		bad := m.entryKeys(item, "requests", i, requestKeys, func(key string, v *yamlio.Node) string {
			return e.q.setFromNode(key, v)
		})
		if !bad {
			q, err := e.q.validate()
			e.q = q
			idKey := normServer(q.Server) + " " + strconv.Itoa(q.ID)
			switch {
			case err != nil:
				m.warns = append(m.warns, recLineWarn(item, "requests[%d]: %v, entry ignored", i, err))
				bad = true
			case aliases[q.Alias]:
				m.warns = append(m.warns, recLineWarn(item, "requests[%d]: alias %s appears twice, entry ignored", i, q.Alias))
				bad = true
			case byID[idKey]:
				m.warns = append(m.warns, recLineWarn(item, "requests[%d]: review request %d on %s appears twice, entry ignored", i, q.ID, matcher.Sanitize(q.Server)))
				bad = true
			default:
				aliases[q.Alias], byID[idKey] = true, true
			}
		}
		e.ok = !bad
		m.reqs = append(m.reqs, e)
	}
}

// setFromNode stores the value of one key into q; the result is a reason when the
// value cannot be used.
func (q *Request) setFromNode(key string, v *yamlio.Node) string {
	if key == "bugs" {
		if v.Kind == yamlio.ScalarNode && v.Tag == "!!null" {
			return ""
		}
		if v.Kind != yamlio.SequenceNode {
			return "not a list"
		}
		for _, it := range v.Content {
			text, ok := scalarOf(it)
			if !ok || text == "" {
				return "an entry is not a plain value"
			}
			q.Bugs = append(q.Bugs, text)
		}
		return ""
	}
	text, ok := scalarOf(v)
	if !ok {
		return "not a plain value"
	}
	switch key {
	case "alias":
		q.Alias = text
	case "server":
		q.Server = text
	case "id":
		n, err := strconv.Atoi(text)
		if err != nil || n <= 0 {
			return "not a positive number"
		}
		q.ID = n
	case "server_source":
		q.ServerSource = text
	case "repo":
		q.Repo = text
	case "note":
		q.Note = text
	case "created":
		if text == "" {
			return ""
		}
		t, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return "not an RFC 3339 time"
		}
		q.Created = t.UTC()
	}
	return ""
}

// records is the decoded content of the usable entries.
func (m *recModel) records() Records {
	var r Records
	for _, e := range m.bugs {
		if e.ok {
			r.Bugs = append(r.Bugs, e.b)
		}
	}
	for _, e := range m.reqs {
		if e.ok {
			r.Requests = append(r.Requests, e.q)
		}
	}
	return r
}

// Load reads rbt.reviews.yaml. A missing file (or an empty Path) is no records and
// no error. warnings describe recoverable problems (a missing schema, unknown
// keys, entries left out); an error means the file cannot be used.
func (s *RecordStore) Load() (Records, []string, error) {
	if s.Path == "" {
		return Records{}, nil, nil
	}
	data, err := fsutil.ReadResolved(s.Path, StoreMax)
	if errors.Is(err, os.ErrNotExist) {
		return Records{}, nil, nil
	}
	if err != nil {
		return Records{}, nil, err
	}
	doc, _, err := parseDocFor(recordsFile, data)
	if err != nil {
		return Records{}, nil, err
	}
	if doc == nil {
		return Records{}, nil, nil
	}
	m, err := buildRecModel(doc.Content[0])
	if err != nil {
		return Records{}, nil, err
	}
	return m.records(), m.warns, nil
}

// mutate runs fn on the parsed model inside the lock and writes the result. The
// file is created with `schema: 1` when it is missing or holds only comments. fn
// reports whether it changed anything; no change returns the old bytes, so
// nothing is written.
func (s *RecordStore) mutate(fn func(m *recModel) (bool, error)) error {
	return fsutil.UpdateFile(s.Path, 0o600, StoreMax, func(old []byte) ([]byte, error) {
		doc, comment, err := parseDocFor(recordsFile, old)
		if err != nil {
			return nil, err
		}
		if doc == nil {
			doc = bootstrap(comment)
		}
		m, err := buildRecModel(doc.Content[0])
		if err != nil {
			return nil, err
		}
		changed, err := fn(m)
		if err != nil {
			return nil, err
		}
		if !changed {
			return old, nil
		}
		return yamlio.Encode(doc)
	})
}

// seqFor makes the sequence under key a block sequence in the root mapping,
// creating it (or replacing a null) when needed.
func (m *recModel) seqFor(key string) *yamlio.Node {
	if _, v, idx := yamlio.MapLookup(m.root, key); idx >= 0 {
		if v.Kind == yamlio.SequenceNode {
			v.Style &^= yamlio.FlowStyle
			return v
		}
		*v = yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
		return v
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	m.root.Content = append(m.root.Content, yamlio.NewScalar(key), seq)
	return seq
}

// findBug returns the index of the usable bug with this id, or -1.
func (m *recModel) findBug(id string) int {
	for i, e := range m.bugs {
		if e.ok && e.b.ID == id {
			return i
		}
	}
	return -1
}

// findReq returns the index of the usable request with this alias, or -1.
func (m *recModel) findReq(alias string) int {
	for i, e := range m.reqs {
		if e.ok && e.q.Alias == alias {
			return i
		}
	}
	return -1
}

// ensureBugs adds a bug entry for every id the model does not hold yet and returns
// the ids it created, in the order given. A non-empty profile is written on each
// created entry; an entry that exists already is never touched.
func (m *recModel) ensureBugs(ids []string, profile string) (created []string) {
	for _, id := range ids {
		if m.findBug(id) >= 0 || slices.Contains(created, id) {
			continue
		}
		seq := m.seqFor("bugs")
		node := yamlio.NewMapping("id", id)
		setOptional(node, "profile", profile)
		yamlio.SeqAppend(seq, node)
		m.bugs = append(m.bugs, recBug{node: node, b: Bug{ID: id, Profile: profile}, ok: true})
		created = append(created, id)
	}
	return created
}

// requestNode builds the entry of q.
func requestNode(q Request) *yamlio.Node {
	n := &yamlio.Node{Kind: yamlio.MappingNode, Tag: "!!map"}
	syncRequest(n, Request{}, q)
	return n
}

// setOptional writes a string key, or removes it when the value is empty, and
// reports a change.
func setOptional(n *yamlio.Node, key, value string) bool {
	if value == "" {
		return yamlio.MapDelete(n, key)
	}
	return yamlio.MapSetScalar(n, key, value)
}

// setStringList writes a list of strings under key (removed when empty) and
// reports a change. A list that already holds exactly these values is left alone.
func setStringList(n *yamlio.Node, key string, values []string) bool {
	_, v, idx := yamlio.MapLookup(n, key)
	if len(values) == 0 {
		return idx >= 0 && yamlio.MapDelete(n, key)
	}
	if idx >= 0 && v.Kind == yamlio.SequenceNode && len(v.Content) == len(values) {
		same := true
		for i, it := range v.Content {
			if it.Kind != yamlio.ScalarNode || it.Value != values[i] {
				same = false
			}
		}
		if same {
			return false
		}
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	for _, x := range values {
		seq.Content = append(seq.Content, yamlio.NewScalar(x))
	}
	if idx >= 0 {
		*v = *seq
		return true
	}
	n.Content = append(n.Content, yamlio.NewScalar(key), seq)
	return true
}

// syncRequest writes the fields of q that differ from old into its entry node, in
// the order the file is read in, and reports a change. A field that did not change
// is left alone, spelling and comments included.
func syncRequest(n *yamlio.Node, old, q Request) bool {
	changed := false
	if q.Alias != old.Alias {
		changed = yamlio.MapSetScalar(n, "alias", q.Alias) || changed
	}
	if q.Server != old.Server {
		changed = yamlio.MapSetScalar(n, "server", q.Server) || changed
	}
	if q.ID != old.ID {
		changed = yamlio.MapSetTagged(n, "id", strconv.Itoa(q.ID), "!!int") || changed
	}
	if q.ServerSource != old.ServerSource {
		changed = setOptional(n, "server_source", q.ServerSource) || changed
	}
	if !slices.Equal(q.Bugs, old.Bugs) {
		changed = setStringList(n, "bugs", q.Bugs) || changed
	}
	if q.Repo != old.Repo {
		changed = setOptional(n, "repo", q.Repo) || changed
	}
	if q.Note != old.Note {
		changed = setOptional(n, "note", q.Note) || changed
	}
	if !q.Created.Equal(old.Created) {
		if q.Created.IsZero() {
			changed = yamlio.MapDelete(n, "created") || changed
		} else {
			changed = yamlio.MapSetTagged(n, "created", q.Created.UTC().Format(time.RFC3339), "!!timestamp") || changed
		}
	}
	return changed
}

// errAliasUsed and errAlreadyRecorded are what errors.Is finds in the two refusals
// of clash, so a caller can tell them apart without reading their text.
var (
	errAliasUsed       = errors.New("review request alias is already used")
	errAlreadyRecorded = errors.New("review request is already recorded")
)

// clashRefusal is a refusal of clash: the same text and the same *refusal for
// errors.As (the commands exit 2 on it), plus the kind errors.Is can see.
type clashRefusal struct {
	*refusal
	kind error
}

func (e *clashRefusal) Unwrap() error        { return e.refusal }
func (e *clashRefusal) Is(target error) bool { return target == e.kind }

// clash refuses a request whose alias or (server, id) another usable request
// already holds; skip is the index of the request being changed (-1 for a new one).
// The error is errAliasUsed or errAlreadyRecorded to errors.Is.
func (m *recModel) clash(q Request, skip int) error {
	for i, e := range m.reqs {
		if !e.ok || i == skip {
			continue
		}
		if e.q.Alias == q.Alias {
			return &clashRefusal{refuse("review request alias %s is already used (review request %d on %s)", q.Alias, e.q.ID, matcher.Sanitize(e.q.Server)).(*refusal), errAliasUsed}
		}
		if e.q.ID == q.ID && normServer(e.q.Server) == normServer(q.Server) {
			return &clashRefusal{refuse("review request %d on %s is already recorded as alias %s", q.ID, matcher.Sanitize(q.Server), e.q.Alias).(*refusal), errAlreadyRecorded}
		}
	}
	return nil
}

// clashNotes collects the warnings of one edit (D-16): each name the edit made
// both an alias and a bug ID, once. They are printed only after the edit was
// written (RecordStore.warn), never for a save that failed.
type clashNotes struct {
	seen map[string]bool
	msgs []string
}

func (n *clashNotes) note(name, msg string) {
	if n.seen[name] {
		return
	}
	if n.seen == nil {
		n.seen = map[string]bool{}
	}
	n.seen[name] = true
	n.msgs = append(n.msgs, msg)
}

// alias notes a saved alias that is also a bug ID.
func (n *clashNotes) alias(m *recModel, alias string) {
	if m.findBug(alias) >= 0 {
		a := matcher.Sanitize(alias)
		n.note(alias, fmt.Sprintf("%s is also a bug ID; use %s%s to mean the alias", a, aliasPrefix, a))
	}
}

// bugs notes every saved bug ID that is also an alias.
func (n *clashNotes) bugs(m *recModel, ids []string) {
	for _, id := range ids {
		if m.findReq(id) >= 0 {
			b := matcher.Sanitize(id)
			n.note(id, fmt.Sprintf("%s is also an alias; use %s%s to mean the bug", b, bugPrefix, b))
		}
	}
}

// warn hands every collected warning to Warn (nothing when Warn is nil).
func (s *RecordStore) warn(n clashNotes) {
	if s.Warn == nil {
		return
	}
	for _, msg := range n.msgs {
		s.Warn(msg)
	}
}

// AddRequest records a review request. An alias already used (on any server) and a
// (server, id) already recorded are refused, servers compared after normalisation,
// and the file stays as it was. A bug the request names that does not exist yet is
// created in the same edit.
func (s *RecordStore) AddRequest(q Request) error {
	_, err := s.addRequest(q)
	return err
}

// addRequest is AddRequest that also returns the ids of the bugs it created.
func (s *RecordStore) addRequest(q Request) (created []string, err error) {
	q, err = q.validate()
	if err != nil {
		return nil, err
	}
	for _, b := range q.Bugs {
		if err := newBugID(b); err != nil {
			return nil, err
		}
	}
	var notes clashNotes
	err = s.mutate(func(m *recModel) (bool, error) {
		notes = clashNotes{}
		if err := m.clash(q, -1); err != nil {
			return false, err
		}
		created = m.ensureBugs(q.Bugs, s.Profile)
		node := requestNode(q)
		yamlio.SeqAppend(m.seqFor("requests"), node)
		m.reqs = append(m.reqs, recReq{node: node, q: q, ok: true})
		notes.alias(m, q.Alias)
		notes.bugs(m, created)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	s.warn(notes)
	return created, nil
}

// FindByAlias finds the request an argument names; text from the first tab on is
// ignored (aliasArg). A file that cannot be read finds nothing.
func (s *RecordStore) FindByAlias(arg string) (Request, bool) {
	recs, _, err := s.Load()
	if err != nil {
		return Request{}, false
	}
	return recs.byAlias(aliasArg(arg))
}

// FindByID finds the request recorded for review request id on server.
func (s *RecordStore) FindByID(server string, id int) (Request, bool) {
	recs, _, err := s.Load()
	if err != nil {
		return Request{}, false
	}
	return recs.byID(server, id)
}

// removeNode removes node from the sequence by identity.
func removeNode(seq, node *yamlio.Node) {
	for i, it := range seq.Content {
		if it == node {
			yamlio.SeqRemove(seq, i)
			return
		}
	}
}

// UpdateRequest applies mutate to the request called alias and writes back only the
// fields that changed. The new alias must be free and valid, and the (server, id)
// unique; a bug the request is newly filed under that does not exist is created in
// the same edit. It returns the updated request.
func (s *RecordStore) UpdateRequest(alias string, mutate func(*Request) error) (Request, error) {
	q, _, err := s.updateRequest(alias, mutate)
	return q, err
}

// updateRequest is UpdateRequest that also returns the ids of the bugs it created.
func (s *RecordStore) updateRequest(alias string, mutate func(*Request) error) (out Request, created []string, err error) {
	var notes clashNotes
	err = s.mutate(func(m *recModel) (bool, error) {
		notes = clashNotes{}
		i := m.findReq(alias)
		if i < 0 {
			return false, refuse("no review request alias %s", matcher.Sanitize(alias))
		}
		orig := m.reqs[i].q
		q := orig
		q.Bugs = slices.Clone(orig.Bugs)
		if err := mutate(&q); err != nil {
			return false, err
		}
		q, err := q.validate()
		if err != nil {
			return false, err
		}
		if err := m.clash(q, i); err != nil {
			return false, err
		}
		var added []string
		for _, b := range q.Bugs {
			if !slices.Contains(orig.Bugs, b) {
				if err := newBugID(b); err != nil {
					return false, err
				}
				added = append(added, b)
			}
		}
		created = m.ensureBugs(added, s.Profile)
		changed := syncRequest(m.reqs[i].node, orig, q)
		m.reqs[i].q = q
		out = q
		if q.Alias != orig.Alias {
			notes.alias(m, q.Alias)
		}
		notes.bugs(m, created)
		return changed || len(created) > 0, nil
	})
	if err != nil {
		return out, nil, err
	}
	s.warn(notes)
	return out, created, nil
}

// RemoveRequest removes the request called alias. The bugs it was filed under stay.
func (s *RecordStore) RemoveRequest(alias string) error {
	return s.mutate(func(m *recModel) (bool, error) {
		i := m.findReq(alias)
		if i < 0 {
			return false, refuse("no review request alias %s", matcher.Sanitize(alias))
		}
		removeNode(m.seqFor("requests"), m.reqs[i].node)
		return true, nil
	})
}

// bugNode builds the entry of b: id, then the title and note when there are any,
// then the profile that created it.
func bugNode(b Bug) *yamlio.Node {
	n := yamlio.NewMapping("id", b.ID)
	setOptional(n, "title", b.Title)
	setOptional(n, "note", b.Note)
	setOptional(n, "profile", b.Profile)
	return n
}

// AddBug records a new bug. An id that already exists is a refusal.
func (s *RecordStore) AddBug(b Bug) error { return s.addBugUnder(b, nil) }

// addBugUnder records the new bug b and files every request named in aliases under
// it, all in one locked edit (D-06): either everything is written or nothing is.
// The bug passes validate and newBugID; an id that already exists and an alias no
// usable request has are refusals. An alias named twice counts once, and a request
// that already names the id (a hand-edited file) is left as it is. A bug id that is
// also an alias warns after the write (D-16).
func (s *RecordStore) addBugUnder(b Bug, aliases []string) error {
	if err := b.validate(); err != nil {
		return err
	}
	if err := newBugID(b.ID); err != nil {
		return err
	}
	var notes clashNotes
	err := s.mutate(func(m *recModel) (bool, error) {
		notes = clashNotes{}
		if m.findBug(b.ID) >= 0 {
			return false, refuse("bug %s already exists", matcher.Sanitize(b.ID))
		}
		var under []int
		for _, alias := range aliases {
			i := m.findReq(alias)
			if i < 0 {
				return false, refuse("no review request alias %s", matcher.Sanitize(alias))
			}
			if !slices.Contains(under, i) {
				under = append(under, i)
			}
		}
		node := bugNode(b)
		yamlio.SeqAppend(m.seqFor("bugs"), node)
		m.bugs = append(m.bugs, recBug{node: node, b: b, ok: true})
		for _, i := range under {
			orig := m.reqs[i].q
			if slices.Contains(orig.Bugs, b.ID) {
				continue
			}
			q := orig
			q.Bugs = append(slices.Clone(orig.Bugs), b.ID)
			syncRequest(m.reqs[i].node, orig, q)
			m.reqs[i].q = q
		}
		notes.bugs(m, []string{b.ID})
		return true, nil
	})
	if err == nil {
		s.warn(notes)
	}
	return err
}

// UpdateBug applies mutate to the bug called id and writes back only the fields
// that changed. The id cannot change.
func (s *RecordStore) UpdateBug(id string, mutate func(*Bug) error) error {
	return s.mutate(func(m *recModel) (bool, error) {
		i := m.findBug(id)
		if i < 0 {
			return false, refuse("no bug %s", matcher.Sanitize(id))
		}
		orig := m.bugs[i].b
		b := orig
		if err := mutate(&b); err != nil {
			return false, err
		}
		b.ID = orig.ID
		if err := b.validate(); err != nil {
			return false, err
		}
		changed := false
		if b.Title != orig.Title {
			changed = setOptional(m.bugs[i].node, "title", b.Title) || changed
		}
		if b.Note != orig.Note {
			changed = setOptional(m.bugs[i].node, "note", b.Note) || changed
		}
		if b.Profile != orig.Profile {
			changed = setOptional(m.bugs[i].node, "profile", b.Profile) || changed
		}
		m.bugs[i].b = b
		return changed, nil
	})
}

// RemoveBug removes the bug called id from the file and from every request filed
// under it. The requests stay; one with no bug left is unfiled.
func (s *RecordStore) RemoveBug(id string) error {
	_, err := s.removeBug(id)
	return err
}

// removeBug is RemoveBug that also returns how many requests it left unfiled. A bug
// that only requests name (a hand-edited file) is removed from them all the same.
func (s *RecordStore) removeBug(id string) (unfiled int, err error) {
	err = s.mutate(func(m *recModel) (bool, error) {
		bi := m.findBug(id)
		referenced := false
		for _, e := range m.reqs {
			if e.ok && slices.Contains(e.q.Bugs, id) {
				referenced = true
			}
		}
		if bi < 0 && !referenced {
			return false, refuse("no bug %s", matcher.Sanitize(id))
		}
		if bi >= 0 {
			removeNode(m.seqFor("bugs"), m.bugs[bi].node)
			m.bugs[bi].ok = false
		}
		for j, e := range m.reqs {
			if !e.ok || !slices.Contains(e.q.Bugs, id) {
				continue
			}
			rest := slices.DeleteFunc(slices.Clone(e.q.Bugs), func(b string) bool { return b == id })
			setStringList(e.node, "bugs", rest)
			m.reqs[j].q.Bugs = rest
			if len(rest) == 0 {
				unfiled++
			}
		}
		return true, nil
	})
	if err != nil {
		unfiled = 0
	}
	return unfiled, err
}
