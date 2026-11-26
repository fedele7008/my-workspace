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
	// (detectOn). Load reads an on spelling as "" (on is the default, and a filled
	// rbt.yaml writes `bug_detect: on` for unset) and an off spelling as "off".
	// Wrapper-only (D-22).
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

// fieldComments is the one-line comment written after each key of a profile
// entry and after the top-level default (D-30), so a user reading rbt.yaml sees
// what every key is for. Every profileFields key, bug_patterns and extra has one;
// name has none.
var fieldComments = map[string]string{
	"server":          "Review Board server URL",
	"repository":      "repository name on the server",
	"repository_type": "repository type, e.g. git",
	"repository_url":  "repository URL for diffs outside a checkout",
	"target_groups":   "default reviewer groups",
	"target_people":   "default reviewers",
	"submit_as":       "user name to post as",
	"branch":          "branch the change lands on",
	"tracking_branch": "remote branch to diff against",
	"parent":          "parent branch to diff against",
	"markdown":        "text fields are Markdown: true/false",
	"publish":         "publish right away: true/false",
	"open":            "open the review in a browser: true/false",
	"disable_proxy":   "bypass the HTTP proxy: true/false",
	"api_token":       "sent only if rbt accepts --api-token",
	"bug_from_branch": "old bug regex; bug_patterns wins",
	"bug_url":         "tracker link, {id} = bug ID",
	"bug_detect":      "find bug IDs on new posts: on/off",
	"bug_patterns":    "regexes; first group = bug ID",
	"extra":           "more rbt options, e.g. --depends-on=12",
	"default":         "profile used when no link applies",
}

// entryKeys are the keys of a profile entry after name, in the order the tool
// writes them: profileFields, then bug_patterns and extra.
func entryKeys() []string {
	keys := make([]string, 0, len(profileFields)+2)
	for _, f := range profileFields {
		keys = append(keys, f.key)
	}
	return append(keys, "bug_patterns", "extra")
}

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
		// An on spelling is the default, so it loads as unset: a filled
		// `bug_detect: on` means exactly what no key means (D-30).
		on, known := parseOnOff(text)
		switch {
		case !ok || !known:
			warn(v, "", "not on or off, read as on")
		case !on:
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
// bytes, so nothing is written. A change also fills the whole file (fillFile):
// every usable entry gets every key, blank when unset, each with its comment, and
// the default key is there, so every save shows every key (D-30, D-31). The links
// code edits through it.
func (s *ProfileStore) edit(fn func(root *yamlio.Node) (bool, error)) error {
	return s.editDoc(func(root *yamlio.Node, _ bool) (bool, error) { return fn(root) })
}

// editDoc is edit with fresh telling fn that the file was missing, empty or
// comment-only (root is then the bootstrap).
func (s *ProfileStore) editDoc(fn func(root *yamlio.Node, fresh bool) (bool, error)) error {
	return fsutil.UpdateFile(s.Path, 0o600, StoreMax, func(old []byte) ([]byte, error) {
		doc, comment, err := parseDoc(old)
		if err != nil {
			return nil, err
		}
		fresh := doc == nil
		if fresh {
			doc = bootstrap(comment)
		}
		root := doc.Content[0]
		if root.Kind != yamlio.MappingNode {
			return nil, lineErr(root, "the top level must be a mapping with schema and profiles")
		}
		changed, err := fn(root, fresh)
		if err != nil {
			return nil, err
		}
		if !changed {
			return old, nil
		}
		if _, err := fillFile(root); err != nil {
			return nil, err
		}
		return yamlio.Encode(doc)
	})
}

// Fill adds, in one locked write, every missing key and comment to each usable
// entry and the default key with its comment (fillFile), and reports whether it
// changed the file (D-32); `my-workspace config edit rbt` runs it through
// `__fill` before the editor opens. It never changes a value; entries Load skips,
// unknown keys and the user's comments are left as they are. Nothing to add means
// no write, so a second Fill leaves the bytes and the mtime alone. A missing file
// is no change and creates nothing (no directory, no lock file); an empty or
// comment-only file is no change either. A file that does not parse, or whose
// schema is newer, is the error and stays untouched.
func (s *ProfileStore) Fill() (bool, error) {
	if s.Path == "" {
		return false, nil
	}
	if _, err := fsutil.ReadResolved(s.Path, StoreMax); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	filled := false
	err := s.editDoc(func(root *yamlio.Node, fresh bool) (bool, error) {
		if fresh {
			return false, nil
		}
		changed, err := fillFile(root)
		filled = changed
		return changed, err
	})
	if err != nil {
		return false, err
	}
	return filled, nil
}

// fillFile fills every usable entry (fillEntry) and the default key (fillDefault)
// of the root mapping and reports whether it added anything. A flow profiles list
// whose entries became block entries becomes a block list (comments do not fit in
// a flow collection). Only a save calls it, so a plain read never writes.
func fillFile(root *yamlio.Node) (bool, error) {
	m, err := buildModel(root)
	if err != nil {
		return false, err
	}
	changed := fillDefault(root)
	for _, e := range m.entries {
		if e.ok && fillEntry(e.node) {
			changed = true
		}
	}
	if m.seq != nil && m.seq.Style&yamlio.FlowStyle != 0 {
		for _, item := range m.seq.Content {
			if item.Kind == yamlio.MappingNode && item.Style&yamlio.FlowStyle == 0 {
				m.seq.Style &^= yamlio.FlowStyle
				break
			}
		}
	}
	return changed, nil
}

// fillDefault adds `default: ""` with its comment right after the schema line
// when the root has no default, and comments a default that has no comment. It
// reports whether it added anything.
func fillDefault(root *yamlio.Node) bool {
	if k, v, idx := yamlio.MapLookup(root, "default"); idx >= 0 {
		return commentKey(k, v)
	}
	setDefaultNode(root, "")
	k, v, _ := yamlio.MapLookup(root, "default")
	commentKey(k, v)
	return true
}

// commentOnKey reports where the decoder keeps the line comment of `key: v`: on
// the key node when v is null or a block list or mapping, on the value node
// otherwise. A comment anywhere else is written on the wrong line.
func commentOnKey(v *yamlio.Node) bool {
	switch v.Kind {
	case yamlio.ScalarNode:
		return v.Tag == "!!null"
	case yamlio.SequenceNode, yamlio.MappingNode:
		return v.Style&yamlio.FlowStyle == 0 && len(v.Content) > 0
	}
	return false
}

// commentKey gives the key k (value v) its fieldComments comment unless it has a
// line comment already, and reports whether it added one. A comment on the key
// or on the value counts as the user's own.
func commentKey(k, v *yamlio.Node) bool {
	text := fieldComments[k.Value]
	if text == "" || k.LineComment != "" || v.LineComment != "" || v.Kind == yamlio.AliasNode {
		return false
	}
	if commentOnKey(v) {
		k.LineComment = "# " + text
	} else {
		v.LineComment = "# " + text
	}
	return true
}

// settleComment moves the line comment of key in the mapping n to the node the
// decoder keeps it on after the value changed shape (a null became a value, a
// flow list a block list or back), so the comment stays on its own line.
func settleComment(n *yamlio.Node, key string) {
	k, v, idx := yamlio.MapLookup(n, key)
	if idx < 0 || v.Kind == yamlio.AliasNode {
		return
	}
	switch {
	case commentOnKey(v) && k.LineComment == "" && v.LineComment != "":
		k.LineComment, v.LineComment = v.LineComment, ""
	case !commentOnKey(v) && v.LineComment == "" && k.LineComment != "":
		v.LineComment, k.LineComment = k.LineComment, ""
	}
}

// blankNode is the value written for an unset key: "" for a string, false for a
// boolean, on for bug_detect (on is its default) and an empty list for
// bug_patterns and extra. Each loads exactly like an absent key (D-30).
func blankNode(key string) *yamlio.Node {
	switch key {
	case "bug_patterns", "extra":
		return &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq", Style: yamlio.FlowStyle}
	case "bug_detect":
		return yamlio.NewScalar("on")
	}
	if (&Profile{}).boolField(key) != nil {
		return &yamlio.Node{Kind: yamlio.ScalarNode, Tag: "!!bool", Value: "false"}
	}
	return yamlio.NewScalar("")
}

// fillEntry inserts every absent entry key into the entry mapping node, blank
// (blankNode), right after the nearest preceding known key that is present (after
// name when none is), and gives every entry key without a line comment its
// fieldComments comment. It never changes a value, an unknown key or a comment
// that is there, and reports whether it added anything. A flow entry it changes
// becomes a block entry (comments do not fit in a flow mapping; the meaning is
// the same).
func fillEntry(n *yamlio.Node) bool {
	if n == nil || n.Kind != yamlio.MappingNode {
		return false
	}
	changed := false
	after := -1 // index in n.Content of the value of the nearest preceding present key
	if _, _, idx := yamlio.MapLookup(n, "name"); idx >= 0 {
		after = idx + 1
	}
	for _, key := range entryKeys() {
		if k, v, idx := yamlio.MapLookup(n, key); idx >= 0 {
			after = idx + 1
			changed = commentKey(k, v) || changed
			continue
		}
		at := after + 1
		kn, vn := yamlio.NewScalar(key), blankNode(key)
		commentKey(kn, vn)
		if at == 0 && len(n.Content) > 0 {
			// A comment above the entry's first key stays above the entry.
			first := n.Content[0]
			kn.HeadComment, first.HeadComment = first.HeadComment, ""
		}
		n.Content = append(n.Content, nil, nil)
		copy(n.Content[at+2:], n.Content[at:])
		n.Content[at], n.Content[at+1] = kn, vn
		after = at + 1
		changed = true
	}
	if changed {
		n.Style &^= yamlio.FlowStyle
	}
	return changed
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

// profileNode builds the entry of p: its name, then every field in
// profileFields order, then bug_patterns and the extras, an unset one blank
// (blankNode), each with its fieldComments comment (D-30).
func profileNode(p Profile) *yamlio.Node {
	n := yamlio.NewMapping("name", p.Name)
	for _, f := range profileFields {
		setField(n, p, f)
	}
	setBugPatterns(n, p.BugPatterns)
	setExtra(n, p.Extra)
	fillEntry(n)
	return n
}

// setField writes the field of p into the entry node and reports a change: a set
// field is written, an unset one is written blank (blankNode), never removed, so
// the key stays visible (D-31). The key's line comment stays with it.
func setField(n *yamlio.Node, p Profile, f fieldFlag) bool {
	var changed bool
	switch {
	case f.boolean:
		changed = yamlio.MapSetTagged(n, f.key, strconv.FormatBool(*p.boolField(f.key)), "!!bool")
	case *p.strField(f.key) != "":
		changed = setText(n, f.key, *p.strField(f.key))
	case f.key == "bug_detect":
		changed = setText(n, f.key, "on")
	default:
		changed = setText(n, f.key, "")
	}
	settleComment(n, f.key)
	return changed
}

// setText is yamlio.MapSetScalar that drops the quotes of a blank it replaces: a
// filled `""` that gets a value is written like a new value (`server: x`, not
// `server: "x"`), while a quoted value the user wrote keeps its quotes.
func setText(n *yamlio.Node, key, value string) bool {
	if _, v, idx := yamlio.MapLookup(n, key); idx >= 0 && v.Kind == yamlio.ScalarNode && v.Value == "" && value != "" {
		v.Style = 0 // a blank has no other style worth keeping
	}
	return yamlio.MapSetScalar(n, key, value)
}

// setList replaces the value of key in the entry node with seq (an absent key is
// appended), keeping the key's line comment on the right node.
func setList(n *yamlio.Node, key string, seq *yamlio.Node) {
	if _, v, idx := yamlio.MapLookup(n, key); idx >= 0 {
		comment := v.LineComment
		*v = *seq
		v.LineComment = comment
		settleComment(n, key)
		return
	}
	n.Content = append(n.Content, yamlio.NewScalar(key), seq)
}

// emptyList reports whether v already holds no list entries: an empty list, or a
// null, which loads the same.
func emptyList(v *yamlio.Node) bool {
	return v.Kind == yamlio.SequenceNode && len(v.Content) == 0 ||
		v.Kind == yamlio.ScalarNode && v.Tag == "!!null"
}

// setExtra writes the extras list into the entry node and reports a change: no
// extras is an empty list `[]`, never a removed key (D-31). The list is left
// alone when it already holds exactly these values.
func setExtra(n *yamlio.Node, extra []string) bool {
	_, v, idx := yamlio.MapLookup(n, "extra")
	if len(extra) == 0 {
		if idx >= 0 && emptyList(v) {
			return false
		}
		setList(n, "extra", blankNode("extra"))
		return true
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
	setList(n, "extra", seq)
	return true
}

// setBugPatterns writes the bug_patterns list into the entry node as a block
// list (a string for a plain pattern, a match/id mapping for one with a
// template), or an empty list `[]` for none (never a removed key, D-31), and
// reports a change. The caller writes only a changed list.
func setBugPatterns(n *yamlio.Node, ps []BugPattern) bool {
	if len(ps) == 0 {
		if _, v, idx := yamlio.MapLookup(n, "bug_patterns"); idx >= 0 && emptyList(v) {
			return false
		}
		setList(n, "bug_patterns", blankNode("bug_patterns"))
		return true
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	for _, bp := range ps {
		if bp.ID == "" {
			seq.Content = append(seq.Content, yamlio.NewScalar(bp.Match))
		} else {
			seq.Content = append(seq.Content, yamlio.NewMapping("match", bp.Match, "id", bp.ID))
		}
	}
	setList(n, "bug_patterns", seq)
	return true
}

// sameField reports whether the field f holds the same value in p and q.
func sameField(p, q Profile, f fieldFlag) bool {
	if f.boolean {
		return *p.boolField(f.key) == *q.boolField(f.key)
	}
	return *p.strField(f.key) == *q.strField(f.key)
}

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
		// Only the fields that changed are written, so an unrelated save keeps the
		// hand-written text of the others (a bad api_token Load left out, a
		// bug_detect spelled true). Nothing changed is no write at all.
		var dirty []fieldFlag
		for _, f := range profileFields {
			if !sameField(p, orig, f) {
				dirty = append(dirty, f)
			}
		}
		patterns, extra := !slices.Equal(p.BugPatterns, orig.BugPatterns), !slices.Equal(p.Extra, orig.Extra)
		if len(dirty) == 0 && !patterns && !extra {
			return false, nil
		}
		node := m.entries[i].node
		// Fill first, so a field set for the first time lands at its place.
		changed := fillEntry(node)
		for _, f := range dirty {
			changed = setField(node, p, f) || changed
		}
		if patterns {
			changed = setBugPatterns(node, p.BugPatterns) || changed
		}
		if extra {
			changed = setExtra(node, p.Extra) || changed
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
		changed := setText(root, "default", name)
		settleComment(root, "default")
		return changed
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

// ClearDefault blanks the default: the key stays, as `default: ""` (D-31). No
// default is no change.
func (s *ProfileStore) ClearDefault() error {
	return s.edit(func(root *yamlio.Node) (bool, error) {
		_, v, idx := yamlio.MapLookup(root, "default")
		if idx < 0 {
			return false, nil
		}
		if text, ok := scalarOf(v); ok && text == "" {
			return false, nil
		}
		return setDefaultNode(root, ""), nil
	})
}
