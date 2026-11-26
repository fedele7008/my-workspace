package rbtaddon

import (
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// This file holds the per-profile bug helpers. The bug fields live only in
// rbt.yaml and none is ever passed to rbt (D-14, D-15, D-16). bug_patterns
// supersede bug_from_branch, which is still read as one plain pattern when
// bug_patterns is empty (effectivePatterns); bug_detect is on by default (D-22).
// The checks run when a profile is saved, from flags or from the form, and only
// on a value that changed. Loading never applies them and never compiles a
// pattern (a hand-edited bad value must not make the profile vanish), so doctor
// and the runtime each deal with a bad stored value themselves.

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

// checkBugPatterns refuses a bug_patterns list that cannot be saved: an entry
// whose match or id is not one line of text (checkValue), more than
// maxBugPatterns entries, and whatever compileBugPatterns refuses (an empty or
// too long match, a match that does not compile, a template naming a group the
// match lacks). Each refusal names its entry, counting from 1. nil is fine.
func checkBugPatterns(ps []BugPattern) error {
	if len(ps) > maxBugPatterns {
		return refuse("bug pattern %d: at most %d bug patterns are allowed", maxBugPatterns+1, maxBugPatterns)
	}
	for i, bp := range ps {
		if err := checkPatternText(i+1, bp); err != nil {
			return err
		}
	}
	_, err := compileBugPatterns(ps)
	return err
}

// checkBugDetect refuses a bug_detect value that is not on or off (any spelling
// parseOnOff knows). "" is fine: unset means on.
func checkBugDetect(s string) error {
	if s == "" {
		return nil
	}
	if _, ok := parseOnOff(s); !ok {
		return refuse("bug_detect must be on or off")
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
	if !slices.Equal(p.BugPatterns, orig.BugPatterns) {
		if err := checkBugPatterns(p.BugPatterns); err != nil {
			return err
		}
	}
	if p.BugDetect != orig.BugDetect {
		if err := checkBugDetect(p.BugDetect); err != nil {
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
