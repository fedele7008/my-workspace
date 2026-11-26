package rbtaddon

import (
	"net/url"
	"regexp"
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

// checkBugFields checks each bug field of p whose value differs from orig's. A
// stored value that is not being changed is left alone: it may have been edited by
// hand, and an unrelated save must not fail on it. Add passes an empty orig.
func checkBugFields(p, orig Profile) error {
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
// valid bug ID (validBugID) that rbt would not split in two (no comma or space).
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
	if got == "" || validBugID(got) != nil {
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
// there is nothing to link.
func (a *App) bugLinker() func(Bug) string { return nil }
