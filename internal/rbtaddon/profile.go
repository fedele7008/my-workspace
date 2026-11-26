package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
)

// This file is rbt.yaml, the add-on's own state: the rbt profiles, which one is
// the default, and the links from repos to profiles (links.go). A
// profile is a set of rbt command-line options. The add-on never reads, writes or
// generates rbt's own configuration; a profile acts only through options placed on
// the command line (RBT-04).

// StoreMax caps the rbt.yaml bytes read before parsing.
const StoreMax = 1 << 20

// schemaVersion is the rbt.yaml schema this add-on reads and writes.
const schemaVersion = 1

// maxValue caps one stored value; a profile is a handful of short options.
const maxValue = 2048

// Profile is one named set of rbt options. A field left empty (or false) is not
// injected. There is no username or password field: those are never stored as a
// named option (they would sit on the command line); an "extra" option can still
// carry one, and adding such an extra warns.
type Profile struct {
	Name           string
	Server         string
	Repository     string
	RepositoryType string
	RepositoryURL  string
	TargetGroups   string
	TargetPeople   string
	SubmitAs       string
	Branch         string
	TrackingBranch string
	Parent         string
	Markdown       bool
	Publish        bool
	Open           bool
	DisableProxy   bool
	// APIToken is a secret. It is meant for --api-token, sent only to an rbt that
	// accepts that option (D-27), so the generic option loop never injects it
	// (fieldFlag.gated). Show it only through maskToken and never log it (D-28).
	APIToken string
	// BugFromBranch and BugURL are wrapper-only: kept in rbt.yaml, never given to
	// rbt, unset by default (D-14, D-15, D-16).
	BugFromBranch string
	BugURL        string
	// BugDetect turns bug detection for new posts on or off: "" (unset) and "on"
	// mean on, "off" means off; any spelling parseOnOff knows is accepted
	// (detectOn). Wrapper-only (D-22).
	BugDetect string
	// BugPatterns are the profile's own bug patterns. When set they supersede
	// BugFromBranch (effectivePatterns). Wrapper-only (D-22, D-23).
	BugPatterns []BugPattern
	// Extra holds further `--option=value` tokens, injected for every verb whose
	// rbt 0.6 table lists the option.
	Extra []string
}

// fieldFlag ties a profile field, by its rbt.yaml key, to the rbt long option it
// becomes. A boolean field is injected as the bare flag, and only when true.
type fieldFlag struct {
	key, flag string
	boolean   bool
	// own marks a field of the wrapper itself: it is stored and shown like the
	// others but never becomes an rbt option, so it does not count as an option
	// the profile injects.
	own bool
	// gated marks an rbt option that is injected only after checking that the
	// installed rbt accepts it (api_token, D-27), never by the generic option
	// loop. It counts as an option the profile injects.
	gated bool
}

// profileFields is the order the keys are written to rbt.yaml and the order the
// options are injected.
var profileFields = []fieldFlag{
	{key: "server", flag: "--server"},
	{key: "repository", flag: "--repository"},
	{key: "repository_type", flag: "--repository-type"},
	{key: "repository_url", flag: "--repository-url"},
	{key: "target_groups", flag: "--target-groups"},
	{key: "target_people", flag: "--target-people"},
	{key: "submit_as", flag: "--submit-as"},
	{key: "branch", flag: "--branch"},
	{key: "tracking_branch", flag: "--tracking-branch"},
	{key: "parent", flag: "--parent"},
	{key: "markdown", flag: "--markdown", boolean: true},
	{key: "publish", flag: "--publish", boolean: true},
	{key: "open", flag: "--open", boolean: true},
	{key: "disable_proxy", flag: "--disable-proxy", boolean: true},
	{key: "api_token", flag: "--api-token", gated: true},
	{key: "bug_from_branch", flag: "--bug-from-branch", own: true},
	{key: "bug_url", flag: "--bug-url", own: true},
	{key: "bug_detect", flag: "--bug-detect", own: true},
}

// bug_patterns is a list, not one value, so it is not in profileFields: it is
// read by readBugPatterns, written by setBugPatterns after bug_detect and before
// extra, and never given to rbt.

// strField is the string field behind a non-boolean key (nil for any other key).
func (p *Profile) strField(key string) *string {
	switch key {
	case "server":
		return &p.Server
	case "repository":
		return &p.Repository
	case "repository_type":
		return &p.RepositoryType
	case "repository_url":
		return &p.RepositoryURL
	case "target_groups":
		return &p.TargetGroups
	case "target_people":
		return &p.TargetPeople
	case "submit_as":
		return &p.SubmitAs
	case "branch":
		return &p.Branch
	case "tracking_branch":
		return &p.TrackingBranch
	case "parent":
		return &p.Parent
	case "api_token":
		return &p.APIToken
	case "bug_from_branch":
		return &p.BugFromBranch
	case "bug_url":
		return &p.BugURL
	case "bug_detect":
		return &p.BugDetect
	}
	return nil
}

// boolField is the boolean field behind a key (nil for any other key).
func (p *Profile) boolField(key string) *bool {
	switch key {
	case "markdown":
		return &p.Markdown
	case "publish":
		return &p.Publish
	case "open":
		return &p.Open
	case "disable_proxy":
		return &p.DisableProxy
	}
	return nil
}

// isSet reports whether the field is set: a non-empty string or a true boolean.
func (p Profile) isSet(f fieldFlag) bool {
	if f.boolean {
		return *p.boolField(f.key)
	}
	return *p.strField(f.key) != ""
}

// maskToken is how an api_token is shown anywhere (ls, show, --dry-run, doctor,
// messages): "****" for any token, whatever its length, and "" for none. It is
// the one helper every output site uses (D-28).
func maskToken(s string) string {
	if s == "" {
		return ""
	}
	return "****"
}

// parseOnOff reads a bug_detect spelling: on, true and yes mean on; off, false
// and no mean off; any case. ok is false for anything else, "" included.
func parseOnOff(s string) (on, ok bool) {
	switch strings.ToLower(s) {
	case "on", "true", "yes":
		return true, true
	case "off", "false", "no":
		return false, true
	}
	return false, false
}

// detectOn reports whether bug detection runs for this profile: only an off
// spelling turns it off; unset is on (D-22).
func (p Profile) detectOn() bool {
	on, ok := parseOnOff(p.BugDetect)
	return on || !ok
}

// effectivePatterns are the bug patterns the profile sets: bug_patterns when it
// has any, else the old bug_from_branch as one plain pattern, else none (and the
// built-in default applies, D-22).
func (p Profile) effectivePatterns() []BugPattern {
	switch {
	case len(p.BugPatterns) > 0:
		return p.BugPatterns
	case p.BugFromBranch != "":
		return []BugPattern{{Match: p.BugFromBranch}}
	}
	return nil
}

// hasOptions reports whether the profile would inject anything at all. A gated
// option (api_token) counts: it is an rbt option where rbt accepts it.
func (p Profile) hasOptions() bool {
	for _, f := range profileFields {
		if !f.own && p.isSet(f) {
			return true
		}
	}
	return len(p.Extra) > 0
}

// File is the decoded rbt.yaml: the default profile's name, the usable profiles
// in file order, and the links.
type File struct {
	Default  string
	Profiles []Profile
	Links    []Link
}

// find returns the profile with this name.
func (f File) find(name string) (Profile, bool) {
	for _, p := range f.Profiles {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

var profileNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// validProfileName reports whether name is an acceptable profile name: lower-case
// letters, digits, dot, underscore and hyphen, starting with a letter or digit, at
// most 32 characters. Case twins cannot exist.
func validProfileName(name string) bool { return profileNameRE.MatchString(name) }

// refusal is an error caused by what the user asked for (a bad name, a bad value,
// a name that already exists): the commands exit 2 on it, and 1 on anything else.
type refusal struct{ msg string }

func (e *refusal) Error() string { return e.msg }

func refuse(format string, args ...any) error { return &refusal{fmt.Sprintf(format, args...)} }

// errNoSuchProfile is the sentinel of every "that profile does not exist".
var errNoSuchProfile = errors.New("no such rbt profile")

// missingProfile is errNoSuchProfile with its own text.
type missingProfile struct{ msg string }

func (e *missingProfile) Error() string        { return e.msg }
func (e *missingProfile) Is(target error) bool { return target == errNoSuchProfile }

// checkValue refuses a stored value that is not one safe command-line word:
// invalid UTF-8, NUL, newline or any other control character, or an absurd length.
// The value becomes part of one argv token, never of a shell string, so this is
// about what a person can read back, not about quoting.
func checkValue(field, s string) error {
	if !utf8.ValidString(s) {
		return refuse("%s is not valid UTF-8 text", field)
	}
	if len(s) > maxValue {
		return refuse("%s is longer than %d bytes", field, maxValue)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return refuse("%s must not contain NUL, newline or other control characters", field)
		}
	}
	return nil
}

// checkExtra refuses an extra option the rbt 0.6 tables do not know. An extra is
// one `--option` or `--option=value` token; the option must be a long option of at
// least one verb (any 0.6 release). A value-taking option needs its `=value` (a
// following token would be taken from the user's own words), a flag takes none.
func checkExtra(s string) error {
	if err := checkValue("extra option", s); err != nil {
		return err
	}
	if !strings.HasPrefix(s, "--") || s == "--" {
		return refuse("extra option %q must be a long option such as --depends-on=12", matcher.Sanitize(s))
	}
	name, _, hasValue := strings.Cut(s, "=")
	var spec optSpec
	found := false
	for _, verb := range rbtVerbs {
		if o, ok := optionByLong(verb, name); ok {
			spec, found = o, true
			break
		}
	}
	if !found {
		if secretLooking(name) {
			// D-28: a token has its own field; the caller adds the command that sets it.
			return refuse("extra option %s is not an rbt 0.6 option; %s", matcher.Sanitize(name), apiTokenPointer)
		}
		return refuse("extra option %s is not an rbt 0.6 option", matcher.Sanitize(name))
	}
	switch {
	case spec.Takes == takesValue && !hasValue:
		return refuse("extra option %s needs a value: write %s=VALUE", matcher.Sanitize(name), matcher.Sanitize(name))
	case spec.Takes == takesNone && hasValue:
		return refuse("extra option %s takes no value: write it without =", matcher.Sanitize(name))
	}
	return nil
}

// apiTokenPointer ends every message about a secret-looking extra option: an API
// token belongs in the profile's api_token field, which is masked everywhere and
// sent only to an rbt that accepts --api-token (D-28). The command layer adds the
// exact command that sets it (tokenPointerHint).
const apiTokenPointer = "put an API token in api_token instead"

// secretLooking reports whether the extra option's name suggests a secret; adding
// such an extra warns, because rbt.yaml keeps it in plain text and --dry-run
// prints it.
func secretLooking(extra string) bool {
	name, _, _ := strings.Cut(strings.ToLower(extra), "=")
	for _, w := range strings.Fields("password token secret cookie") {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

// checkPatternText refuses a bug pattern whose match or id is not one line of
// text (checkValue). n counts from 1. Whether the match compiles is not checked
// here: loading never compiles (checkBugPatterns does, at save time).
func checkPatternText(n int, bp BugPattern) error {
	if err := checkValue(fmt.Sprintf("bug pattern %d", n), bp.Match); err != nil {
		return err
	}
	return checkValue(fmt.Sprintf("bug pattern %d id", n), bp.ID)
}

// validate checks every field of p.
func (p Profile) validate() error {
	if !validProfileName(p.Name) {
		return refuse("profile name %q must be 1 to 32 characters: lower-case letters, digits, . _ -, starting with a letter or digit", matcher.Sanitize(p.Name))
	}
	for _, f := range profileFields {
		if f.boolean {
			continue
		}
		if err := checkValue(strings.ReplaceAll(f.key, "_", "-"), *p.strField(f.key)); err != nil {
			return err
		}
	}
	for i, bp := range p.BugPatterns {
		if err := checkPatternText(i+1, bp); err != nil {
			return err
		}
	}
	if err := checkBugDetect(p.BugDetect); err != nil {
		return err
	}
	for _, x := range p.Extra {
		if err := checkExtra(x); err != nil {
			return err
		}
	}
	return nil
}

// ProfileStore is rbt.yaml. Path is MW_ADDON_CONFIG (<config>/rbt.yaml). Every
// write is a locked read-modify-write through fsutil.UpdateFile that edits the
// YAML node tree and never re-marshals a Go struct, so a hand-edited file keeps
// what the tool did not touch: comments, the spelling of untouched scalars and
// unknown keys (CONF-04). An edit that changes nothing leaves the bytes alone. A
// file that does not parse, or whose schema is newer than 1, is never rewritten:
// the command fails with the line and the file stays byte-identical.
type ProfileStore struct{ Path string }

// entry is one element of the profiles sequence.
type entry struct {
	node *yamlio.Node
	p    Profile
	ok   bool // false: skipped by Load (kept in the file untouched)
}

// model is a parsed rbt.yaml ready to be read or edited.
type model struct {
	root    *yamlio.Node
	seq     *yamlio.Node // the profiles sequence; nil when absent
	entries []entry
	file    File
	warns   []string
}

var yamlLineRE = regexp.MustCompile(`line (\d+): (.*)`)

// parseError turns a YAML library error into `rbt.yaml line N: msg`.
func parseError(err error) error { return parseErrorFor("rbt.yaml", err) }

// parseErrorFor is parseError for the file called label (rbt.reviews.yaml shares
// the parsing code).
func parseErrorFor(label string, err error) error {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	if m := yamlLineRE.FindStringSubmatch(msg); m != nil {
		return fmt.Errorf("%s line %s: %s", label, m[1], strings.SplitN(m[2], "\n", 2)[0])
	}
	return fmt.Errorf("%s: %s", label, strings.SplitN(msg, "\n", 2)[0])
}

func lineErr(n *yamlio.Node, format string, args ...any) error {
	return fmt.Errorf("rbt.yaml line %d: %s", n.Line, fmt.Sprintf(format, args...))
}

func lineWarn(n *yamlio.Node, format string, args ...any) string {
	return fmt.Sprintf("rbt.yaml line %d: %s", n.Line, fmt.Sprintf(format, args...))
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

func isNullDocument(n *yamlio.Node) bool {
	return n.Kind == yamlio.DocumentNode && len(n.Content) == 1 &&
		n.Content[0].Kind == yamlio.ScalarNode && n.Content[0].Tag == "!!null"
}

// parseDoc reads the bytes into a document. doc is nil for an empty or
// comment-only file, with the comment text carried for the bootstrap.
func parseDoc(data []byte) (doc *yamlio.Node, comment string, err error) {
	return parseDocFor("rbt.yaml", data)
}

// parseDocFor is parseDoc for the file called label.
func parseDocFor(label string, data []byte) (doc *yamlio.Node, comment string, err error) {
	n, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return nil, "", parseErrorFor(label, err)
	}
	if n.Kind == 0 || len(n.Content) == 0 || isNullDocument(n) {
		var comments []string
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(strings.TrimRight(line, " \t\r"))
			if strings.HasPrefix(line, "#") {
				comments = append(comments, line)
			}
		}
		return nil, strings.Join(comments, "\n"), nil
	}
	return n, "", nil
}

// bootstrap is the document of an empty file: `schema: 1`, and the comment of a
// comment-only file as its head comment.
func bootstrap(comment string) *yamlio.Node {
	root := yamlio.NewMapping("schema", "1")
	root.Content[1] = &yamlio.Node{Kind: yamlio.ScalarNode, Tag: "!!int", Value: "1"}
	doc := yamlio.NewDocument(root)
	if comment != "" {
		doc.HeadComment = comment
	}
	return doc
}

// buildModel reads a root mapping: the schema, the default, the profiles and the
// links. Entries that cannot be used are warned about and kept.
func buildModel(root *yamlio.Node) (*model, error) {
	if root.Kind != yamlio.MappingNode {
		return nil, lineErr(root, "the top level must be a mapping with schema and profiles")
	}
	m := &model{root: root}
	if _, v, idx := yamlio.MapLookup(root, "schema"); idx < 0 {
		m.warns = append(m.warns, "rbt.yaml: schema is missing, reading it as 1")
	} else {
		ver, err := strconv.Atoi(v.Value)
		if v.Kind != yamlio.ScalarNode || err != nil {
			return nil, lineErr(v, "schema must be an integer")
		}
		if ver > schemaVersion {
			return nil, lineErr(v, "schema %d is newer than this add-on supports (%d); upgrade my-workspace-rbt", ver, schemaVersion)
		}
	}
	if _, v, idx := yamlio.MapLookup(root, "default"); idx >= 0 {
		text, ok := scalarOf(v)
		if !ok {
			return nil, lineErr(v, "default must be a profile name")
		}
		m.file.Default = text
	}
	if _, v, idx := yamlio.MapLookup(root, "profiles"); idx >= 0 {
		switch {
		case v.Kind == yamlio.SequenceNode:
			m.seq = v
		case v.Kind == yamlio.ScalarNode && v.Tag == "!!null":
			// "profiles:" with nothing after it: an empty list, replaced on write.
		default:
			return nil, lineErr(v, "profiles must be a list")
		}
	}
	m.readEntries()
	m.readLinks()
	return m, nil
}

// knownKey reports whether key is one an entry may hold.
func knownKey(key string) bool {
	if key == "name" || key == "extra" || key == "bug_patterns" {
		return true
	}
	for _, f := range profileFields {
		if f.key == key {
			return true
		}
	}
	return false
}

// readEntries decodes the profiles sequence into m.entries and m.file.Profiles.
func (m *model) readEntries() {
	if m.seq == nil {
		return
	}
	names := map[string]bool{}
	for i, item := range m.seq.Content {
		e := entry{node: item}
		if item.Kind != yamlio.MappingNode {
			m.warns = append(m.warns, lineWarn(item, "profiles[%d]: not a mapping, ignored", i))
			m.entries = append(m.entries, e)
			continue
		}
		bad := false
		seen := map[string]bool{}
		for j := 0; j+1 < len(item.Content); j += 2 {
			k, v := item.Content[j], item.Content[j+1]
			if !knownKey(k.Value) {
				m.warns = append(m.warns, lineWarn(k, "profiles[%d].%s: unknown key, kept", i, k.Value))
				continue
			}
			// Load keeps the last of two equal keys but the node editor finds the
			// first, so an edit would report success and change nothing: refuse the
			// entry, as config.yaml refuses duplicate keys.
			if seen[k.Value] {
				m.warns = append(m.warns, lineWarn(k, "profiles[%d].%s: duplicate key, entry ignored", i, k.Value))
				bad = true
				continue
			}
			seen[k.Value] = true
			key := k.Value
			warn := func(n *yamlio.Node, path, msg string) {
				m.warns = append(m.warns, lineWarn(n, "profiles[%d].%s%s: %s", i, key, path, msg))
			}
			if msg := e.p.setFromNode(k.Value, v, warn); msg != "" {
				m.warns = append(m.warns, lineWarn(k, "profiles[%d].%s: %s, entry ignored", i, k.Value, msg))
				bad = true
			}
		}
		if !bad && !validProfileName(e.p.Name) {
			m.warns = append(m.warns, lineWarn(item, "profiles[%d]: name %q is not a valid profile name, entry ignored", i, matcher.Sanitize(e.p.Name)))
			bad = true
		}
		if !bad && names[e.p.Name] {
			m.warns = append(m.warns, lineWarn(item, "profiles[%d]: name %s appears twice, entry ignored", i, e.p.Name))
			bad = true
		}
		if !bad {
			if err := e.p.validate(); err != nil {
				m.warns = append(m.warns, lineWarn(item, "profiles[%d]: %v, entry ignored", i, err))
				bad = true
			}
		}
		e.ok = !bad
		if e.ok {
			names[e.p.Name] = true
			m.file.Profiles = append(m.file.Profiles, e.p)
		}
		m.entries = append(m.entries, e)
	}
}

// setFromNode stores the value of one key into p; the result is a reason when the
// value cannot be used, which leaves the whole entry out. warn reports a problem
// that leaves out only the value (or one list entry) and keeps the profile: a bad
// api_token, bug_detect or bug_patterns entry (path is "" or "[N]" for a list
// entry). A warning never quotes the token.
func (p *Profile) setFromNode(key string, v *yamlio.Node, warn func(n *yamlio.Node, path, msg string)) string {
	switch {
	case key == "api_token":
		text, ok := scalarOf(v)
		if !ok {
			warn(v, "", "not a plain value, left out")
			return ""
		}
		if err := checkValue("the token", text); err != nil {
			warn(v, "", err.Error()+", left out")
			return ""
		}
		p.APIToken = text
	case key == "bug_detect":
		// The node text, never a decoded boolean: YAML 1.1 readers turn a bare
		// on or off into true or false (research Pitfall 10).
		text, ok := scalarOf(v)
		if ok && text == "" {
			return ""
		}
		on, known := parseOnOff(text)
		switch {
		case !ok || !known:
			warn(v, "", "not on or off, read as on")
		case on:
			p.BugDetect = "on"
		default:
			p.BugDetect = "off"
		}
	case key == "bug_patterns":
		p.BugPatterns = readBugPatterns(v, warn)
	case key == "name":
		text, ok := scalarOf(v)
		if !ok {
			return "not a plain value"
		}
		p.Name = text
	case key == "extra":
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
			p.Extra = append(p.Extra, text)
		}
	case p.boolField(key) != nil:
		text, ok := scalarOf(v)
		if !ok {
			return "not a plain value"
		}
		switch strings.ToLower(text) {
		case "true":
			*p.boolField(key) = true
		case "false", "":
		default:
			return "not true or false"
		}
	default:
		text, ok := scalarOf(v)
		if !ok {
			return "not a plain value"
		}
		*p.strField(key) = text
	}
	return ""
}

// readBugPatterns decodes a bug_patterns list strictly, entry by entry: an entry
// is a string (a plain pattern) or a mapping with exactly the keys match and id,
// both strings, match not empty. Any other entry, an entry holding a control
// character, and a value that is not a list are warned about and left out; the
// rest are kept. Patterns are not compiled here (checkBugPatterns does, at save
// time; detectBugs skips an entry that does not compile).
func readBugPatterns(v *yamlio.Node, warn func(n *yamlio.Node, path, msg string)) []BugPattern {
	if v.Kind == yamlio.ScalarNode && v.Tag == "!!null" {
		return nil
	}
	if v.Kind != yamlio.SequenceNode {
		warn(v, "", "not a list, left out")
		return nil
	}
	var out []BugPattern
	for j, it := range v.Content {
		path := fmt.Sprintf("[%d]", j)
		bp, why := decodeBugPattern(it)
		if why == "" {
			if err := checkPatternText(j+1, bp); err != nil {
				why = err.Error()
			}
		}
		if why != "" {
			warn(it, path, why+", skipped")
			continue
		}
		out = append(out, bp)
	}
	return out
}

// isText reports whether n is a string scalar.
func isText(n *yamlio.Node) bool { return n.Kind == yamlio.ScalarNode && n.Tag == "!!str" }

// decodeBugPattern reads one bug_patterns entry; why says what is wrong with it.
func decodeBugPattern(n *yamlio.Node) (bp BugPattern, why string) {
	switch n.Kind {
	case yamlio.ScalarNode:
		if !isText(n) {
			return bp, "not a string"
		}
		bp.Match = n.Value
	case yamlio.MappingNode:
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, val := n.Content[i], n.Content[i+1]
			if k.Value != "match" && k.Value != "id" {
				return bp, fmt.Sprintf("key %s is not match or id", matcher.Sanitize(k.Value))
			}
			if seen[k.Value] {
				return bp, fmt.Sprintf("key %s appears twice", k.Value)
			}
			seen[k.Value] = true
			if !isText(val) {
				return bp, k.Value + " is not a string"
			}
			if k.Value == "match" {
				bp.Match = val.Value
			} else {
				bp.ID = val.Value
			}
		}
	default:
		return bp, "not a pattern or a match/id mapping"
	}
	if bp.Match == "" {
		return bp, "the match is empty"
	}
	return bp, ""
}

// readLinks decodes the links section leniently: a link is a mapping with repo
// and profile; anything else is warned about and left in the file.
func (m *model) readLinks() {
	_, v, idx := yamlio.MapLookup(m.root, "links")
	if idx < 0 || (v.Kind == yamlio.ScalarNode && v.Tag == "!!null") {
		return
	}
	if v.Kind != yamlio.SequenceNode {
		m.warns = append(m.warns, lineWarn(v, "links must be a list, ignored"))
		return
	}
	for i, item := range v.Content {
		l, why := decodeLink(item)
		if why != "" {
			m.warns = append(m.warns, lineWarn(item, "links[%d]: %s, ignored", i, why))
			continue
		}
		m.file.Links = append(m.file.Links, l)
	}
}

// ensureSeq makes m.seq a block sequence under the profiles key.
func (m *model) ensureSeq() {
	if m.seq != nil {
		m.seq.Style &^= yamlio.FlowStyle
		return
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	if _, v, idx := yamlio.MapLookup(m.root, "profiles"); idx >= 0 {
		*v = *seq
		m.seq = v
		return
	}
	m.root.Content = append(m.root.Content, yamlio.NewScalar("profiles"), seq)
	m.seq = seq
}

// Load reads rbt.yaml. A missing file (or an empty Path) is no profiles and no
// error. warnings describe recoverable problems (a missing schema, unknown keys,
// entries left out); an error means the file cannot be used.
func (s *ProfileStore) Load() (File, []string, error) {
	if s.Path == "" {
		return File{}, nil, nil
	}
	data, err := fsutil.ReadResolved(s.Path, StoreMax)
	if errors.Is(err, os.ErrNotExist) {
		return File{}, nil, nil
	}
	if err != nil {
		return File{}, nil, err
	}
	doc, _, err := parseDoc(data)
	if err != nil {
		return File{}, nil, err
	}
	if doc == nil {
		return File{}, nil, nil
	}
	m, err := buildModel(doc.Content[0])
	if err != nil {
		return File{}, nil, err
	}
	return m.file, m.warns, nil
}

// edit runs fn on the root mapping of rbt.yaml inside the lock and writes the
// result. The file is created with `schema: 1` when it is missing or holds only
// comments. fn reports whether it changed anything; no change returns the old
// bytes, so nothing is written. The links code of a later plan edits through it.
func (s *ProfileStore) edit(fn func(root *yamlio.Node) (bool, error)) error {
	return fsutil.UpdateFile(s.Path, 0o600, StoreMax, func(old []byte) ([]byte, error) {
		doc, comment, err := parseDoc(old)
		if err != nil {
			return nil, err
		}
		if doc == nil {
			doc = bootstrap(comment)
		}
		root := doc.Content[0]
		if root.Kind != yamlio.MappingNode {
			return nil, lineErr(root, "the top level must be a mapping with schema and profiles")
		}
		changed, err := fn(root)
		if err != nil {
			return nil, err
		}
		if !changed {
			return old, nil
		}
		return yamlio.Encode(doc)
	})
}

// mutate is edit with the parsed model: fn sees the decoded profiles and the
// nodes behind them, and reports whether it changed anything.
func (s *ProfileStore) mutate(fn func(m *model) (bool, error)) error {
	return s.edit(func(root *yamlio.Node) (bool, error) {
		m, err := buildModel(root)
		if err != nil {
			return false, err
		}
		return fn(m)
	})
}

// profileNode builds the entry of p: its name, then every set field in
// profileFields order, then the extras.
func profileNode(p Profile) *yamlio.Node {
	n := yamlio.NewMapping("name", p.Name)
	for _, f := range profileFields {
		setField(n, p, f)
	}
	setBugPatterns(n, p.BugPatterns)
	setExtra(n, p.Extra)
	return n
}

// setField writes the field of p into the entry node and reports a change: a set
// field is written, an unset one removed.
func setField(n *yamlio.Node, p Profile, f fieldFlag) bool {
	switch {
	case f.boolean && *p.boolField(f.key):
		return yamlio.MapSetTagged(n, f.key, "true", "!!bool")
	case f.boolean:
		return yamlio.MapDelete(n, f.key)
	case *p.strField(f.key) != "":
		return yamlio.MapSetScalar(n, f.key, *p.strField(f.key))
	}
	return yamlio.MapDelete(n, f.key)
}

// setExtra writes the extras list into the entry node and reports a change. The
// list is left alone when it already holds exactly these values.
func setExtra(n *yamlio.Node, extra []string) bool {
	_, v, idx := yamlio.MapLookup(n, "extra")
	if len(extra) == 0 {
		return idx >= 0 && yamlio.MapDelete(n, "extra")
	}
	if idx >= 0 && v.Kind == yamlio.SequenceNode && len(v.Content) == len(extra) {
		same := true
		for i, it := range v.Content {
			if it.Kind != yamlio.ScalarNode || it.Value != extra[i] {
				same = false
			}
		}
		if same {
			return false
		}
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	for _, x := range extra {
		seq.Content = append(seq.Content, yamlio.NewScalar(x))
	}
	if idx >= 0 {
		*v = *seq
		return true
	}
	n.Content = append(n.Content, yamlio.NewScalar("extra"), seq)
	return true
}

// setBugPatterns writes the bug_patterns list into the entry node as a block
// list (a string for a plain pattern, a match/id mapping for one with a
// template), or removes the key for none, and reports a change. The caller writes
// only a changed list.
func setBugPatterns(n *yamlio.Node, ps []BugPattern) bool {
	_, v, idx := yamlio.MapLookup(n, "bug_patterns")
	if len(ps) == 0 {
		return idx >= 0 && yamlio.MapDelete(n, "bug_patterns")
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	for _, bp := range ps {
		if bp.ID == "" {
			seq.Content = append(seq.Content, yamlio.NewScalar(bp.Match))
		} else {
			seq.Content = append(seq.Content, yamlio.NewMapping("match", bp.Match, "id", bp.ID))
		}
	}
	if idx >= 0 {
		*v = *seq
		return true
	}
	n.Content = append(n.Content, yamlio.NewScalar("bug_patterns"), seq)
	return true
}

// keptAsRead lists the fields whose loaded value can differ from the file:
// Load leaves out a bad api_token and reads a bug_detect spelling as on or off.
// Update rewrites them only when they changed, so an unrelated save keeps the
// hand-written text.
func keptAsRead(key string) bool { return key == "api_token" || key == "bug_detect" }

// keepPrivate makes rbt.yaml readable by its owner only once it holds a token: a
// file the store created is 0600 already, a hand-made one may not be (D-28).
func (s *ProfileStore) keepPrivate() error {
	fi, err := os.Stat(s.Path)
	if err != nil || fi.Mode().Perm()&0o077 == 0 {
		return nil
	}
	if err := os.Chmod(s.Path, fi.Mode().Perm()&^0o077); err != nil {
		return fmt.Errorf("rbt.yaml holds an api_token but could not be made private: %w", err)
	}
	return nil
}

// find returns the index of the usable entry with this name, or -1.
func (m *model) find(name string) int {
	for i, e := range m.entries {
		if e.ok && e.p.Name == name {
			return i
		}
	}
	return -1
}

// Add appends the profile. A name that already exists is a refusal and the file
// stays as it was.
func (s *ProfileStore) Add(p Profile) error {
	if err := p.validate(); err != nil {
		return err
	}
	if err := checkBugFields(p, Profile{}); err != nil {
		return err
	}
	err := s.mutate(func(m *model) (bool, error) {
		if m.find(p.Name) >= 0 {
			return false, refuse("rbt profile %s already exists", p.Name)
		}
		m.ensureSeq()
		yamlio.SeqAppend(m.seq, profileNode(p))
		return true, nil
	})
	if err == nil && p.APIToken != "" {
		err = s.keepPrivate()
	}
	return err
}

// Update applies mutate to the profile called name and writes back only the
// fields that changed. The name cannot change. It returns the updated profile.
func (s *ProfileStore) Update(name string, mutate func(*Profile) error) (Profile, error) {
	var out Profile
	err := s.mutate(func(m *model) (bool, error) {
		i := m.find(name)
		if i < 0 {
			return false, &missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(name))}
		}
		orig := m.entries[i].p
		p := orig
		p.Extra = slices.Clone(orig.Extra)
		p.BugPatterns = slices.Clone(orig.BugPatterns)
		if err := mutate(&p); err != nil {
			return false, err
		}
		p.Name = orig.Name
		if err := p.validate(); err != nil {
			return false, err
		}
		if err := checkBugFields(p, orig); err != nil {
			return false, err
		}
		out = p
		changed := false
		for _, f := range profileFields {
			if keptAsRead(f.key) && *p.strField(f.key) == *orig.strField(f.key) {
				continue
			}
			changed = setField(m.entries[i].node, p, f) || changed
		}
		if !slices.Equal(p.BugPatterns, orig.BugPatterns) {
			changed = setBugPatterns(m.entries[i].node, p.BugPatterns) || changed
		}
		if !slices.Equal(p.Extra, orig.Extra) {
			changed = setExtra(m.entries[i].node, p.Extra) || changed
		}
		return changed, nil
	})
	if err == nil && out.APIToken != "" {
		err = s.keepPrivate()
	}
	return out, err
}

// Remove deletes the profile called name and returns it. A default naming it is
// left to the caller.
func (s *ProfileStore) Remove(name string) (Profile, error) {
	var out Profile
	err := s.mutate(func(m *model) (bool, error) {
		i := m.find(name)
		if i < 0 {
			return false, &missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(name))}
		}
		out = m.entries[i].p
		yamlio.SeqRemove(m.seq, i)
		return true, nil
	})
	return out, err
}

// SetDefault makes the profile called name the default. Setting what is already
// the default changes nothing, byte for byte.
func (s *ProfileStore) SetDefault(name string) error {
	return s.mutate(func(m *model) (bool, error) {
		if m.find(name) < 0 {
			return false, &missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(name))}
		}
		return setDefaultNode(m.root, name), nil
	})
}

// setDefaultNode writes the default key of the root mapping and reports a change.
// An existing key is set in place; a new one goes right after the schema line,
// where a reader looks for it. The profile is not checked: the caller has.
func setDefaultNode(root *yamlio.Node, name string) bool {
	if _, _, idx := yamlio.MapLookup(root, "default"); idx >= 0 {
		return yamlio.MapSetScalar(root, "default", name)
	}
	at := 0
	if _, _, si := yamlio.MapLookup(root, "schema"); si >= 0 {
		at = si + 2
	}
	root.Content = append(root.Content, nil, nil)
	copy(root.Content[at+2:], root.Content[at:])
	root.Content[at], root.Content[at+1] = yamlio.NewScalar("default"), yamlio.NewScalar(name)
	return true
}

// ClearDefault removes the default. No default is no change.
func (s *ProfileStore) ClearDefault() error {
	return s.edit(func(root *yamlio.Node) (bool, error) {
		return yamlio.MapDelete(root, "default"), nil
	})
}

// Fill is not written yet.
func (s *ProfileStore) Fill() (bool, error) { return false, nil }
