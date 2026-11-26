package rbtaddon

import (
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// This file holds the per-profile bug helpers. They are opt-in: both profile
// fields are unset by default, they live only in rbt.yaml, and neither is ever
// passed to rbt (D-14, D-15, D-16). The checks run when a profile is saved, from
// flags or from the form. Loading never applies them (a hand-edited bad value must
// not make the profile vanish), so doctor and the runtime each deal with a bad
// stored value themselves.

// maxBugPattern caps a bug_from_branch pattern, in bytes.
const maxBugPattern = 256

// checkBugFromBranch refuses a bug_from_branch value that is not one short regular
// expression. "" is fine (the field is unset). Go's regexp is RE2, which matches in
// time linear in the input, so a hostile branch name cannot make the match run
// away and no timeout is needed.
func checkBugFromBranch(s string) error {
	if s == "" {
		return nil
	}
	if err := checkValue("bug-from-branch", s); err != nil {
		return err
	}
	if len(s) > maxBugPattern {
		return refuse("bug-from-branch is longer than %d bytes", maxBugPattern)
	}
	if _, err := regexp.Compile(s); err != nil {
		return refuse("bug-from-branch is not a valid regular expression: %v", err)
	}
	return nil
}

// bugURLPlace is where the bug ID goes in a bug_url template.
const bugURLPlace = "{id}"

// checkBugURL refuses a bug_url value that is not an http or https link with a
// host and a {id} for the bug ID. "" is fine (the field is unset). The link is
// later handed to the system opener, so no other scheme is let through.
func checkBugURL(s string) error {
	if s == "" {
		return nil
	}
	if err := checkValue("bug-url", s); err != nil {
		return err
	}
	u, err := url.Parse(s)
	scheme := ""
	if err == nil {
		scheme = strings.ToLower(u.Scheme)
	}
	if err != nil || (scheme != "http" && scheme != "https") {
		return refuse("bug-url must start with http:// or https://")
	}
	if u.Host == "" {
		return refuse("bug-url must name a host, as in https://jira.example/browse/{id}")
	}
	if !strings.Contains(s, bugURLPlace) {
		return refuse("bug-url must contain %s, the place the bug ID goes", bugURLPlace)
	}
	return nil
}

// checkBugFields checks each bug field of p whose value differs from orig's, and
// each new `--bugs-closed=` extra: a bug ID it carries must not start with "-"
// (newBugID), as the add-on would refuse to record it. A stored value that is not
// being changed is left alone: it may have been edited by hand, and an unrelated
// save must not fail on it. Add passes an empty orig.
func checkBugFields(p, orig Profile) error {
	for _, x := range p.Extra {
		value, ok := strings.CutPrefix(x, "--bugs-closed=")
		if !ok || slices.Contains(orig.Extra, x) {
			continue
		}
		for _, id := range splitBugIDs(value) {
			if strings.HasPrefix(id, "-") {
				return refuse("extra option --bugs-closed: %v", newBugID(id))
			}
		}
	}
	if p.BugFromBranch != orig.BugFromBranch {
		if err := checkBugFromBranch(p.BugFromBranch); err != nil {
			return err
		}
	}
	if p.BugURL != orig.BugURL {
		if err := checkBugURL(p.BugURL); err != nil {
			return err
		}
	}
	return nil
}

// branchBug finds a bug ID in a branch name. It takes the first capture group when
// the pattern has one, else the whole match. The result counts only when it is a
// valid new bug ID (newBugID, so never one starting with "-") that rbt would not
// split in two (no comma or space).
// An empty pattern finds nothing and is not an error; a pattern that does not
// compile is.
func branchBug(pattern, branch string) (id string, ok bool, err error) {
	if pattern == "" {
		return "", false, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", false, err
	}
	m := re.FindStringSubmatch(branch)
	if m == nil {
		return "", false, nil
	}
	got := m[0]
	if re.NumSubexp() > 0 {
		got = m[1]
	}
	if got == "" || newBugID(got) != nil {
		return "", false, nil
	}
	if parts := splitBugIDs(got); len(parts) != 1 || parts[0] != got {
		return "", false, nil
	}
	return got, true, nil
}

// expandBugURL puts the bug ID into every {id} of the template. The ID is escaped
// strictly (url.QueryEscape, with a space as %20 and not +), so an ID cannot add a
// query parameter, a fragment or a path segment of its own.
func expandBugURL(tmpl, id string) string {
	return strings.ReplaceAll(tmpl, bugURLPlace, strings.ReplaceAll(url.QueryEscape(id), "+", "%20"))
}

// bugLinker returns the function that gives a bug its tracker link, or nil when
// there is nothing to link: rbt.yaml cannot be read or no profile has a bug_url.
// Returning nil before anything else means a user who never set a template pays
// for one file read and nothing more; the active profile is not even resolved
// (D-16). Per bug (D-15): the profile stored on the bug decides when it still
// exists (a profile without a template means no link, with no fall-through);
// otherwise the active profile does, looked up lazily and at most once. A template
// that fails checkBugURL (a hand-edited file; doctor warns about it) gives no link.
func (a *App) bugLinker() func(Bug) string {
	file, _, err := a.profileStore().Load()
	if err != nil {
		return nil
	}
	have := false
	for _, p := range file.Profiles {
		if p.BugURL != "" {
			have = true
			break
		}
	}
	if !have {
		return nil
	}
	var (
		looked   bool
		fallback string
	)
	activeTemplate := func() string {
		if !looked {
			looked = true
			// selectProfile reports its warnings on stderr; a listing must not
			// repeat them for a link nobody asked for.
			quiet := *a
			quiet.Stderr = io.Discard
			if sel, err := quiet.selectProfile(ownFlags{}); err == nil && sel.Profile != nil {
				fallback = sel.Profile.BugURL
			}
		}
		return fallback
	}
	return func(b Bug) string {
		var tmpl string
		if p, ok := file.find(b.Profile); ok {
			tmpl = p.BugURL
		} else {
			tmpl = activeTemplate()
		}
		if tmpl == "" || checkBugURL(tmpl) != nil {
			return ""
		}
		return expandBugURL(tmpl, b.ID)
	}
}
