package rbtaddon

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file is the bug detection for new posts (D-21..D-23, D-33): it finds bug
// IDs in the branch name and in the commit messages of the branch. It reads only
// the local repository through git, never the network. Patterns are Go regexps,
// which are RE2: matching takes time linear in the input, so a hostile branch name
// or commit message cannot make a match run away. Every ID it returns is a valid
// new bug ID (newBugID) that rbt would not split in two, so it can go straight
// into --bugs-closed.

// BugPattern is one bug_patterns entry. Match is the regular expression. ID is the
// template that builds the bug ID from the match: {0} is the whole match and {1},
// {2}, ... are its capture groups; any other brace is literal. ID "" is a plain
// pattern, whose ID is the first capture group, or the whole match when the
// pattern has no group.
type BugPattern struct{ Match, ID string }

// maxBugPatterns caps a bug_patterns list.
const maxBugPatterns = 16

// bugMatcher is one compiled pattern. builtin marks the built-in default, which is
// matched case-insensitively on the branch name (D-33) and skips its ignore list.
type bugMatcher struct {
	re      *regexp.Regexp
	tmpl    string
	builtin bool
}

// templateGroup is a {N} in an ID template.
var templateGroup = regexp.MustCompile(`\{([0-9]+)\}`)

// compileBugPatterns checks and compiles a bug_patterns list. It refuses a list of
// more than maxBugPatterns entries, an empty match, a match longer than
// maxBugPattern bytes, a match that does not compile and a template that names a
// group the match does not have. Each refusal names its entry, counting from 1.
func compileBugPatterns(ps []BugPattern) ([]bugMatcher, error) {
	if len(ps) > maxBugPatterns {
		return nil, refuse("at most %d bug patterns are allowed, got %d", maxBugPatterns, len(ps))
	}
	ms := make([]bugMatcher, 0, len(ps))
	for i, p := range ps {
		n := i + 1
		if p.Match == "" {
			return nil, refuse("bug pattern %d: the match is empty", n)
		}
		if len(p.Match) > maxBugPattern {
			return nil, refuse("bug pattern %d: the match is longer than %d bytes", n, maxBugPattern)
		}
		re, err := regexp.Compile(p.Match)
		if err != nil {
			return nil, refuse("bug pattern %d is not a valid regular expression: %v", n, err)
		}
		for _, g := range templateGroup.FindAllStringSubmatch(p.ID, -1) {
			if k, err := strconv.Atoi(g[1]); err != nil || k > re.NumSubexp() {
				return nil, refuse("bug pattern %d: id %q uses %s but the match has %d group(s)", n, p.ID, g[0], re.NumSubexp())
			}
		}
		ms = append(ms, bugMatcher{re: re, tmpl: p.ID})
	}
	return ms, nil
}

// The built-in default (D-22): a JIRA-style key at word boundaries. builtinBugFold
// is its case-insensitive twin for the branch name (D-33); commit messages use the
// upper-case form only, so prose such as utf-8 stays quiet.
var (
	builtinBugRE   = regexp.MustCompile(`\b[A-Z][A-Z0-9]+-[0-9]+\b`)
	builtinBugFold = regexp.MustCompile(`(?i)\b[A-Z][A-Z0-9]+-[0-9]+\b`)
)

// builtinBugIgnore holds the keys (the part before the hyphen, upper case) that
// look like a tracker key but name an encoding, a hash, a standard, a protocol or
// a platform: UTF-8, SHA-256, ISO-8601, MD-5, CRC-32, RFC-2616, PEP-8, X86-64...
var builtinBugIgnore = []string{
	"UTF", "UCS", "SHA", "SHA1", "SHA2", "SHA3", "ISO", "IEC", "IEEE", "ECMA",
	"MD", "AES", "RSA", "DSA", "ECDSA", "CRC", "RFC", "CVE", "CWE", "PEP",
	"TLS", "SSL", "HTTP", "IPV", "TCP", "UDP", "ASCII", "BASE", "LATIN",
	"WIN", "WINDOWS", "COVID", "X86", "AMD", "ARM", "GPT", "MPEG", "USB",
	"UTC", "GMT",
}

// builtinBugMatcher is the pattern used when a profile sets none.
func builtinBugMatcher() bugMatcher {
	return bugMatcher{re: builtinBugRE, builtin: true}
}

// bugHit is one extracted ID and the byte offset of its match.
type bugHit struct {
	at int
	id string
}

// extract returns every bug ID m finds in text, in order of appearance (all
// non-overlapping matches). onBranch says text is a branch name, which the
// built-in default matches case-insensitively.
func (m bugMatcher) extract(text string, onBranch bool) []string {
	var ids []string
	for _, h := range m.hits(text, onBranch) {
		ids = append(ids, h.id)
	}
	return ids
}

// hits is extract with the offset of each match, so detectBugs can merge the hits
// of several patterns in order of appearance.
func (m bugMatcher) hits(text string, onBranch bool) []bugHit {
	re := m.re
	if m.builtin && onBranch {
		re = builtinBugFold
	}
	if re == nil {
		return nil
	}
	var out []bugHit
	for _, idx := range re.FindAllStringSubmatchIndex(text, -1) {
		group := func(k int) string {
			if 2*k+1 >= len(idx) || idx[2*k] < 0 {
				return ""
			}
			return text[idx[2*k]:idx[2*k+1]]
		}
		var id string
		switch {
		case m.builtin:
			id = strings.ToUpper(group(0))
			key, _, _ := strings.Cut(id, "-")
			if slices.Contains(builtinBugIgnore, key) {
				continue
			}
		case m.tmpl != "":
			id = templateGroup.ReplaceAllStringFunc(m.tmpl, func(g string) string {
				k, err := strconv.Atoi(g[1 : len(g)-1])
				if err != nil {
					return g
				}
				return group(k)
			})
		case re.NumSubexp() > 0:
			id = group(1)
		default:
			id = group(0)
		}
		if usableBugID(id) {
			out = append(out, bugHit{at: idx[0], id: id})
		}
	}
	return out
}

// usableBugID reports whether a detected ID may be sent: a valid new bug ID
// (newBugID: no leading "-", no kind prefix, at most 64 characters, no control
// characters) that rbt would not split in two (no comma or space).
func usableBugID(id string) bool {
	if id == "" || newBugID(id) != nil {
		return false
	}
	parts := splitBugIDs(id)
	return len(parts) == 1 && parts[0] == id
}

// RED stub for Task 2: the git scan and the labelled result.

type commitText struct{ Short, Subject, Body string }

type gitScan struct {
	Branch  string
	Commits []commitText
	Base    string
}

var runGit = func(ctx context.Context, args ...string) ([]byte, error) { return nil, errors.New("stub") }

func scanGitForBugs(trackingBranch string) gitScan { return gitScan{} }

type detected struct {
	ID, Source            string
	FromBranch, ByProfile bool
}

func detectBugs(ps []BugPattern, scan gitScan) []detected { return nil }

func lastCommitSubject() string { return "" }
