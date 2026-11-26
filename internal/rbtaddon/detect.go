package rbtaddon

import "regexp"

// RED stub: the bug detection engine is written in the GREEN step.

// BugPattern is one bug_patterns entry. ID "" is a plain pattern.
type BugPattern struct{ Match, ID string }

// maxBugPatterns caps a bug_patterns list.
const maxBugPatterns = 16

type bugMatcher struct {
	re      *regexp.Regexp
	tmpl    string
	builtin bool
}

func compileBugPatterns(ps []BugPattern) ([]bugMatcher, error) { return nil, nil }

func builtinBugMatcher() bugMatcher { return bugMatcher{builtin: true} }

func (m bugMatcher) extract(text string, onBranch bool) []string { return nil }
