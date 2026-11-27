package rbtaddon

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"my-workspace/internal/matcher"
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

// The built-in default (D-22): a JIRA-style key. builtinBugFold is its
// case-insensitive twin for the branch name (D-33); commit messages use the
// upper-case form only, so prose such as utf-8 stays quiet. The key must stand
// alone: hits checks that the characters on either side of a match are not ASCII
// letters or digits (A-WR-02). RE2's \b would not do: "_" is a word character to
// it, so JIRA-123_fix and john_JIRA-123 would match nothing. The check is done
// outside the expression so a delimiter is never consumed, and two IDs that share
// one (JIRA-1_JIRA-2) are both found.
var (
	builtinBugRE   = regexp.MustCompile(`[A-Z][A-Z0-9]+-[0-9]+`)
	builtinBugFold = regexp.MustCompile(`(?i)[A-Z][A-Z0-9]+-[0-9]+`)
)

// alnumAt reports whether text has an ASCII letter or digit at byte i; outside
// the text it is false.
func alnumAt(text string, i int) bool {
	if i < 0 || i >= len(text) {
		return false
	}
	c := text[i]
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// builtinBugIgnore holds the keys (the part before the hyphen, upper case) that
// look like a tracker key but name an encoding, a hash, a standard, a protocol, a
// platform or a kind of branch: UTF-8, SHA-256, ISO-8601, MD-5, CRC-32, RFC-2616,
// PEP-8, X86-64, release-2026, fix-1234...
var builtinBugIgnore = []string{
	"UTF", "UCS", "SHA", "SHA1", "SHA2", "SHA3", "ISO", "IEC", "IEEE", "ECMA",
	"MD", "AES", "RSA", "DSA", "ECDSA", "CRC", "RFC", "CVE", "CWE", "PEP",
	"TLS", "SSL", "HTTP", "IPV", "TCP", "UDP", "ASCII", "BASE", "LATIN",
	"WIN", "WINDOWS", "COVID", "X86", "AMD", "ARM", "GPT", "MPEG", "USB",
	"UTC", "GMT",
	// Branch vocabulary (A-WR-03): the branch name is matched case-insensitively
	// (D-33), so release-2026 or fix-1234 would read as a tracker key and be
	// pre-ticked.
	"RELEASE", "FIX", "HOTFIX", "BUGFIX", "FEATURE", "FEAT", "CHORE", "WIP",
}

// builtinVersionKey is a key that is a version prefix rather than a tracker key:
// v2-3 or py3-8 in a branch name (A-WR-03).
var builtinVersionKey = regexp.MustCompile(`^(?:V|PY)[0-9]+$`)

// ignoredBuiltinKey reports whether key (upper case) is on the built-in ignore
// list or is version-like.
func ignoredBuiltinKey(key string) bool {
	return slices.Contains(builtinBugIgnore, key) || builtinVersionKey.MatchString(key)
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
			if alnumAt(text, idx[0]-1) || alnumAt(text, idx[1]) {
				continue
			}
			id = strings.ToUpper(group(0))
			key, _, _ := strings.Cut(id, "-")
			if ignoredBuiltinKey(key) {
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

// The git scan (D-21) reads the branch name and the commit messages of the branch.
// It runs only local, read-only git commands, never one that reaches a remote, and
// every bound below is fixed: a branch with a huge history or huge messages costs
// at most a few git calls of 2 seconds and 1 MiB each.
const (
	gitTimeout       = 2 * time.Second // per git call
	maxGitOutput     = 1 << 20         // stdout kept from one git call, in bytes
	maxScanCommits   = 50              // commits read (git log --max-count)
	maxCommitMessage = 4 << 10         // subject and body of one commit together, in bytes
	maxSourceSubject = 60              // subject shown in a source label, in characters
)

// commitText is one scanned commit: the short hash, the subject and the body, raw
// as git printed them (sanitise before display).
type commitText struct{ Short, Subject, Body string }

// gitScan is what scanGitForBugs read. Branch is "" on a detached HEAD or outside
// a repository. Base is the candidate the commit range starts from, "" when none
// resolved: then only the branch name was read and Commits is empty.
type gitScan struct {
	Branch  string
	Commits []commitText
	Base    string
}

// capBuffer keeps the first max bytes written to it and drops the rest, while
// reporting every write as done, so git never blocks on a full pipe.
type capBuffer struct {
	buf []byte
	max int
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - len(c.buf); room > 0 {
		c.buf = append(c.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// runGit runs git with args in the working directory and returns its stdout, at
// most maxGitOutput bytes of it. It never prompts (GIT_TERMINAL_PROMPT=0, stdin is
// the null device because Stdin is nil), takes no optional locks and gives up
// after gitTimeout. Tests replace it to watch the argv.
var runGit = func(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out := &capBuffer{max: maxGitOutput}
	cmd.Stdout = out
	cmd.WaitDelay = gitTimeout
	err := cmd.Run()
	return out.buf, err
}

// gitLine runs git and returns its stdout trimmed, or "" on any error.
func gitLine(ctx context.Context, args ...string) string {
	out, err := runGit(ctx, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// scanGitForBugs reads the branch name and the commits from the merge-base with
// the first base that resolves up to HEAD, newest first, at most maxScanCommits.
// Base candidates, in order: trackingBranch (the profile's tracking branch; a
// value starting with "-" is never passed to git, as it could be read as an
// option, and --end-of-options needs git 2.24), the branch's upstream,
// origin/HEAD, origin/main, origin/master, main, master. When none resolves only
// the branch name is read: the scan never walks the whole history.
//
// An upstream that leaves nothing to read is usually the branch's own remote copy
// (after `git push -u origin feature`, merge-base..HEAD holds only the unpushed
// commits), so it is not taken as the base (A-WR-01): the scan reads from the
// merge-base with the remote default branch (origin/HEAD) instead, and without
// one the last maxScanCommits commits of HEAD (Base "HEAD"). Every step is
// bounded and none can fail the post.
func scanGitForBugs(trackingBranch string) gitScan {
	ctx := context.Background()
	s := gitScan{Branch: gitLine(ctx, "symbolic-ref", "--short", "-q", "HEAD")}
	base, mergeBase, upstream := scanBase(ctx, trackingBranch)
	if base == "" {
		return s
	}
	s.Base = base
	s.Commits = scanLog(ctx, mergeBase+"..HEAD")
	if !upstream || len(s.Commits) > 0 {
		return s
	}
	if mb, ok := mergeBaseWith(ctx, "origin/HEAD"); ok {
		s.Base, s.Commits = "origin/HEAD", scanLog(ctx, mb+"..HEAD")
		return s
	}
	s.Base, s.Commits = "HEAD", scanLog(ctx, "HEAD")
	return s
}

// scanGitBranch reads the branch name only, for a post whose line chooses its own
// diff (A-WR-08): no base is resolved and no commit is read.
func scanGitBranch() gitScan {
	return gitScan{Branch: gitLine(context.Background(), "symbolic-ref", "--short", "-q", "HEAD")}
}

// scanLog reads at most maxScanCommits commits of rev (a range or a start
// commit), newest first; nothing on any error.
func scanLog(ctx context.Context, rev string) []commitText {
	// --no-show-signature: a repository's log.showSignature would run gpg.
	out, _ := runGit(ctx, "log", "--no-show-signature", "--max-count="+strconv.Itoa(maxScanCommits), "--format=%h%x1f%s%x1f%b%x1e", rev)
	return parseCommits(out)
}

// mergeBaseWith is the merge-base of HEAD and c, when c resolves to a commit that
// shares history with HEAD. A c starting with "-" is never passed to git.
func mergeBaseWith(ctx context.Context, c string) (string, bool) {
	if c == "" || strings.HasPrefix(c, "-") {
		return "", false
	}
	if _, err := runGit(ctx, "rev-parse", "--verify", "--quiet", c+"^{commit}"); err != nil {
		return "", false
	}
	mb := gitLine(ctx, "merge-base", "HEAD", c)
	return mb, mb != ""
}

// scanBase returns the first base candidate that resolves to a commit sharing
// history with HEAD, and that merge-base; upstream is true when the candidate is
// the branch's upstream. The upstream is asked for only when the tracking branch
// did not resolve.
func scanBase(ctx context.Context, trackingBranch string) (base, mergeBase string, upstream bool) {
	type candidate struct {
		name     func() string
		upstream bool
	}
	candidates := []candidate{
		{name: func() string { return trackingBranch }},
		{name: func() string {
			return gitLine(ctx, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
		}, upstream: true},
	}
	for _, name := range []string{"origin/HEAD", "origin/main", "origin/master", "main", "master"} {
		candidates = append(candidates, candidate{name: func() string { return name }})
	}
	for _, next := range candidates {
		c := next.name()
		if mb, ok := mergeBaseWith(ctx, c); ok {
			return c, mb, next.upstream
		}
	}
	return "", "", false
}

// parseCommits splits `git log --format=%h%x1f%s%x1f%b%x1e` output. Only whole
// records count: text after the last record separator (a newline, or a record cut
// off by the output cap or the timeout) is dropped. Each message is cut to
// maxCommitMessage bytes, the subject first.
func parseCommits(out []byte) []commitText {
	recs := strings.Split(string(out), "\x1e")
	recs = recs[:len(recs)-1]
	var cs []commitText
	for _, rec := range recs {
		f := strings.SplitN(strings.TrimLeft(rec, "\n"), "\x1f", 3)
		if len(f) != 3 || f[0] == "" {
			continue
		}
		subject := cutBytes(strings.TrimSpace(f[1]), maxCommitMessage)
		body := cutBytes(strings.TrimSpace(f[2]), maxCommitMessage-len(subject))
		cs = append(cs, commitText{Short: strings.TrimSpace(f[0]), Subject: subject, Body: body})
		if len(cs) == maxScanCommits {
			break
		}
	}
	return cs
}

// cutBytes cuts s to at most n bytes without splitting a UTF-8 sequence.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// cutRunes cuts s to at most n characters.
func cutRunes(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// detected is one bug ID found by detectBugs. Source says where, for the pre-post
// checklist and --dry-run: `branch <name>` or `commit <short>: <subject>`,
// sanitised, the subject cut to 60 characters. FromBranch is true for an ID first
// seen in the branch name; ByProfile is true for a hit of the profile's own
// patterns (the built-in default gives false), so a ByProfile FromBranch ID is the
// one sent without asking (D-24).
type detected struct {
	ID, Source            string
	FromBranch, ByProfile bool
}

// detectBugs finds the bug IDs in a scan: the profile's patterns when ps is not
// empty, else the built-in default (D-22). The branch name is matched first, then
// each commit (subject and body) in scan order; IDs are de-duplicated by exact
// string in order of first appearance, and the hits of several patterns in one
// text are merged by position. An entry of ps that does not compile (a
// hand-edited file; doctor reports it) is skipped, as are entries past
// maxBugPatterns; the built-in default is never used in their place.
func detectBugs(ps []BugPattern, scan gitScan) []detected {
	byProfile := len(ps) > 0
	ms := []bugMatcher{builtinBugMatcher()}
	if byProfile {
		ms = nil
		for _, p := range ps[:min(len(ps), maxBugPatterns)] {
			if one, err := compileBugPatterns([]BugPattern{p}); err == nil {
				ms = append(ms, one...)
			}
		}
	}
	var out []detected
	seen := map[string]bool{}
	add := func(text string, onBranch bool, source func() string) {
		var hits []bugHit
		for _, m := range ms {
			hits = append(hits, m.hits(text, onBranch)...)
		}
		slices.SortStableFunc(hits, func(a, b bugHit) int { return cmp.Compare(a.at, b.at) })
		for _, h := range hits {
			if seen[h.id] {
				continue
			}
			seen[h.id] = true
			out = append(out, detected{ID: h.id, Source: source(), FromBranch: onBranch, ByProfile: byProfile})
		}
	}
	if scan.Branch != "" {
		add(scan.Branch, true, func() string { return "branch " + matcher.Sanitize(scan.Branch) })
	}
	for _, c := range scan.Commits {
		add(c.Subject+"\n"+c.Body, false, func() string {
			return "commit " + matcher.Sanitize(c.Short) + ": " + cutRunes(matcher.Sanitize(c.Subject), maxSourceSubject)
		})
	}
	return out
}

// lastCommitSubject is the subject of HEAD, for the profile form's sample check;
// "" on any error (no repository, no commit, git missing).
func lastCommitSubject() string {
	return cutBytes(gitLine(context.Background(), "log", "--no-show-signature", "-1", "--format=%s"), maxCommitMessage)
}
