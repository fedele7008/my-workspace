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

// recordsSchema is the rbt.reviews.yaml schema this add-on reads and writes.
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
type Bug struct{ ID, Title, Note string }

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

// checkServer refuses a server that is not an absolute http or https URL: a
// record whose server cannot be compared would let update post to the wrong one.
func checkServer(s string) error {
	if err := checkValue("server", s); err != nil {
		return err
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return refuse("server %q must be an http or https URL such as https://rb.example.com", matcher.Sanitize(s))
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
	return checkValue("note", b.Note)
}

// RecordStore is rbt.reviews.yaml. Path is <config dir>/rbt.reviews.yaml.
type RecordStore struct{ Path string }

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
		bad := m.entryKeys(item, "bugs", i, []string{"id", "title", "note"}, func(key string, v *yamlio.Node) string {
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
// the ids it created, in the order given.
func (m *recModel) ensureBugs(ids []string) (created []string) {
	for _, id := range ids {
		if m.findBug(id) >= 0 || slices.Contains(created, id) {
			continue
		}
		seq := m.seqFor("bugs")
		node := yamlio.NewMapping("id", id)
		yamlio.SeqAppend(seq, node)
		m.bugs = append(m.bugs, recBug{node: node, b: Bug{ID: id}, ok: true})
		created = append(created, id)
	}
	return created
}

// requestNode builds the entry of q.
func requestNode(q Request) *yamlio.Node {
	n := yamlio.NewMapping("alias", q.Alias, "server", q.Server)
	syncRequest(n, q)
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

// syncRequest writes every field of q into its entry node in the order the file
// is read in, and reports a change. A field that already holds the value is left
// alone, spelling and comments included.
func syncRequest(n *yamlio.Node, q Request) bool {
	changed := yamlio.MapSetScalar(n, "alias", q.Alias)
	changed = yamlio.MapSetScalar(n, "server", q.Server) || changed
	changed = yamlio.MapSetTagged(n, "id", strconv.Itoa(q.ID), "!!int") || changed
	changed = setOptional(n, "server_source", q.ServerSource) || changed
	changed = setStringList(n, "bugs", q.Bugs) || changed
	changed = setOptional(n, "repo", q.Repo) || changed
	changed = setOptional(n, "note", q.Note) || changed
	if q.Created.IsZero() {
		changed = yamlio.MapDelete(n, "created") || changed
	} else {
		changed = yamlio.MapSetTagged(n, "created", q.Created.UTC().Format(time.RFC3339), "!!timestamp") || changed
	}
	return changed
}

// clash refuses a request whose alias or (server, id) another usable request
// already holds; skip is the index of the request being changed (-1 for a new one).
func (m *recModel) clash(q Request, skip int) error {
	for i, e := range m.reqs {
		if !e.ok || i == skip {
			continue
		}
		if e.q.Alias == q.Alias {
			return refuse("review request alias %s is already used (review request %d on %s)", q.Alias, e.q.ID, matcher.Sanitize(e.q.Server))
		}
		if e.q.ID == q.ID && normServer(e.q.Server) == normServer(q.Server) {
			return refuse("review request %d on %s is already recorded as alias %s", q.ID, matcher.Sanitize(q.Server), e.q.Alias)
		}
	}
	return nil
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
	err = s.mutate(func(m *recModel) (bool, error) {
		if err := m.clash(q, -1); err != nil {
			return false, err
		}
		created = m.ensureBugs(q.Bugs)
		node := requestNode(q)
		yamlio.SeqAppend(m.seqFor("requests"), node)
		m.reqs = append(m.reqs, recReq{node: node, q: q, ok: true})
		return true, nil
	})
	if err != nil {
		created = nil
	}
	return created, err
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

// errTodo marks an operation the next commit implements.
var errTodo = errors.New("not implemented")

// UpdateRequest applies mutate to the request with this alias.
func (s *RecordStore) UpdateRequest(alias string, mutate func(*Request) error) (Request, error) {
	q, _, err := s.updateRequest(alias, mutate)
	return q, err
}

func (s *RecordStore) updateRequest(alias string, mutate func(*Request) error) (Request, []string, error) {
	return Request{}, nil, errTodo
}

// RemoveRequest removes the request with this alias.
func (s *RecordStore) RemoveRequest(alias string) error { return errTodo }

// AddBug records a new bug.
func (s *RecordStore) AddBug(b Bug) error { return errTodo }

// UpdateBug applies mutate to the bug with this id.
func (s *RecordStore) UpdateBug(id string, mutate func(*Bug) error) error { return errTodo }

// RemoveBug removes the bug with this id from the file and from every request.
func (s *RecordStore) RemoveBug(id string) error {
	_, err := s.removeBug(id)
	return err
}

func (s *RecordStore) removeBug(id string) (unfiled int, err error) { return 0, errTodo }
