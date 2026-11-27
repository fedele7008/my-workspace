package rbtaddon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"my-workspace/internal/matcher"
	"my-workspace/internal/shellarg"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is `my-workspace doctor` for the rbt add-on (D-02, D-14, D-30): one
// run says whether the wrapper, its files and its links are in order. It only
// looks. Real rbt is started twice (`--version` and `help`, Python start-up is the
// slow part), here and nowhere else: never at init and never on a wrapped call.

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Lifecycle = append(m.Lifecycle, protocol.LifecycleDoctor)
		h.Doctor = Doctor
	})
}

// rbtProbeTimeout bounds each call of real rbt that doctor makes. The calls run at
// the same time, so a slow rbt costs one timeout, not two.
var rbtProbeTimeout = 3 * time.Second

// rbtProbeMax caps what is read from one stream of an rbt probe.
const rbtProbeMax = 64 << 10

// capBuf keeps the first max bytes written to it and drops the rest, without ever
// blocking the writer.
type capBuf struct {
	b   []byte
	max int
}

func (c *capBuf) Write(p []byte) (int, error) {
	if room := c.max - len(c.b); room > 0 {
		c.b = append(c.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// runRbt runs real rbt at path with args, with the wrapper marker set (so a PATH
// shim that calls the shell wrapper cannot recurse), no input, and at most timeout.
// It returns what rbt printed on each stream (capped) and an error that says only
// how the call ended: `timed out after 3s`, `exit status N`, or why it did not
// start. Nothing rbt printed is ever part of the error. A variable so tests replace
// it.
var runRbt = func(path string, timeout time.Duration, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), envWrapActive+"=1")
	so, se := &capBuf{max: rbtProbeMax}, &capBuf{max: rbtProbeMax}
	cmd.Stdout, cmd.Stderr = so, se
	// A grandchild that keeps the pipes open must not hold the call past the kill.
	cmd.WaitDelay = 500 * time.Millisecond
	err = cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		switch {
		case ctx.Err() != nil:
			err = fmt.Errorf("timed out after %s", timeout)
		case errors.As(err, &ee) && ee.ExitCode() >= 0:
			err = fmt.Errorf("exit status %d", ee.ExitCode())
		case errors.As(err, &ee):
			err = errors.New("ended by a signal")
		default:
			err = fmt.Errorf("cannot run rbt: %s", matcher.Sanitize(err.Error()))
		}
	}
	return string(so.b), string(se.b), err
}

// versionRE finds the RBTools version token in rbt's --version answer. Only this
// token is ever printed, so whatever else the program wrote stays out of the report.
var versionRE = regexp.MustCompile(`RBTools\s+([0-9][0-9A-Za-z.+_-]{0,30})`)

// helpVerbRE is one command line of `rbt help`: a lower-case word alone on an
// indented line.
var helpVerbRE = regexp.MustCompile(`^\s+([a-z][a-z0-9-]{0,40})\s*$`)

// maxHelpVerbs bounds how many verbs one help text may contribute.
const maxHelpVerbs = 200

// parseRbtHelpVerbs lists, sorted and without repeats, the verbs `rbt help` shows:
// the indented words under "The most commonly used commands are:" and "Other
// commands:". Anything else in the text is ignored.
func parseRbtHelpVerbs(text string) []string {
	var verbs []string
	in := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasSuffix(trimmed, "commands are:") || trimmed == "Other commands:" {
			in = true
			continue
		}
		if !in {
			continue
		}
		m := helpVerbRE.FindStringSubmatch(line)
		if m == nil {
			in = false
			continue
		}
		if !slices.Contains(verbs, m[1]) && len(verbs) < maxHelpVerbs {
			verbs = append(verbs, m[1])
		}
	}
	sort.Strings(verbs)
	return verbs
}

// wrapperVerbNames are every name the wrapper answers itself instead of passing
// to rbt: each verb of `review`, aliases included.
func wrapperVerbNames() []string {
	var out []string
	for _, sc := range subcommands {
		for _, n := range sc.names {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out
}

// words is s with each of its words quoted for a shell, so a hint can be pasted.
func words(s string) string {
	fs := strings.Fields(s)
	for i, f := range fs {
		fs[i] = shellarg.Quote(f)
	}
	return strings.Join(fs, " ")
}

// countOf is "1 alias" or "3 aliases": the plural is given, since not every noun takes an s.
func countOf(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// optionName is the option of an extra token (`--password=x` is `--password`),
// cut at the first `=` or space so a value never follows it, and bounded.
func optionName(extra string) string {
	name := extra
	if i := strings.IndexAny(name, "= \t"); i >= 0 {
		name = name[:i]
	}
	name = matcher.Sanitize(name)
	if utf8.RuneCountInString(name) > 40 {
		name = string([]rune(name)[:40])
	}
	return name
}

// probeResults is what the concurrent probes of one doctor run found.
type probeResults struct {
	versionOut, versionErrOut string
	versionErr                error
	helpOut                   string
	helpErr                   error
	repos                     []protocol.RepoListEntry
	truncated                 bool
	listErr                   error
	resolveErr                error
	// tokenAsked is true when some profile has an api_token and rbt was asked
	// whether it accepts --api-token; tokenAccepted is its answer, and tokenErr
	// says the question could not be answered (B-IN-03).
	tokenAsked, tokenAccepted bool
	tokenErr                  error
}

// Doctor is the add-on's `__doctor` handler. Checks, in order: rbt on PATH with its
// RBTools version (an error with a fix when rbt is gone, D-30); each real rbt verb
// that a wrapper verb answers instead (D-02), with the way to reach rbt's own; the
// two files (a parse error names its line); the default profile; the links (a link
// to a missing profile, a link to a repo that is not registered, a repo two
// patterns match); whether the repo add-on can be asked (D-14); extra options whose
// name looks secret; and a stale per-terminal switch. Every fix uses the names the
// user chose for the commands. Offline checks run even when rbt is gone. It never
// changes anything.
func Doctor(ctx addonsdk.Context) ([]protocol.DoctorCheck, error) {
	if ctx.AddonConfig == "" {
		return nil, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	var out []protocol.DoctorCheck
	add := func(status, msg, fix string) {
		out = append(out, protocol.DoctorCheck{Status: status, Message: matcher.Sanitize(msg), Fix: matcher.Sanitize(fix)})
	}
	rv := words(ctx.CommandName("review"))
	orig := words(ctx.OriginalName("rbt"))
	rbtName := words(ctx.CommandName("rbt"))
	editFix := "my-workspace config edit rbt"

	// Everything that waits on a program or on the core runs at the same time, so
	// one doctor run costs the slowest of them and stays inside core.addon_timeout.
	rbtPath, lookErr := findRealRbt()
	// rbt.yaml is read first: whether rbt must be asked about --api-token depends
	// on a profile holding a token (D-27).
	file, warns, err := (&ProfileStore{Path: ctx.AddonConfig}).Load()
	profilesOK := err == nil
	var pr probeResults
	var wg sync.WaitGroup
	if lookErr == nil && profilesOK && slices.ContainsFunc(file.Profiles, func(p Profile) bool { return p.APIToken != "" }) {
		pr.tokenAsked = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			pr.tokenAccepted, pr.tokenErr = rbtAcceptsAPIToken("post")
		}()
	}
	if lookErr == nil {
		wg.Add(2)
		go func() {
			defer wg.Done()
			pr.versionOut, pr.versionErrOut, pr.versionErr = runRbt(rbtPath, rbtProbeTimeout, "--version")
		}()
		go func() {
			defer wg.Done()
			pr.helpOut, _, pr.helpErr = runRbt(rbtPath, rbtProbeTimeout, "help")
		}()
	}
	app := &App{Ctx: ctx}
	wg.Add(2)
	go func() {
		defer wg.Done()
		pr.repos, pr.truncated, pr.listErr = app.listRepos()
	}()
	go func() {
		defer wg.Done()
		home := os.Getenv("HOME")
		if !filepath.IsAbs(home) {
			home = "/"
		}
		var resp protocol.RepoResolveResponse
		if ctx.Core == "" {
			pr.resolveErr = addonsdk.ErrQueryUnavailable
			return
		}
		pr.resolveErr = ctx.Query(protocol.CapRepoResolve, protocol.RepoResolveRequest{Path: home}, &resp)
	}()
	wg.Wait()

	// 1. rbt on PATH, and its version.
	if lookErr != nil {
		add("error", "rbt is not on PATH; the rbt wrapper cannot run rbt", "install RBTools, or run: my-workspace addons disable rbt")
	} else {
		var token string
		if m := versionRE.FindStringSubmatch(pr.versionErrOut + "\n" + pr.versionOut); m != nil {
			token = m[1]
		}
		switch {
		case token != "":
			add("ok", fmt.Sprintf("rbt %s (RBTools %s)", rbtPath, token), "")
		case pr.versionErr != nil:
			add("warn", fmt.Sprintf("rbt %s did not report its version (%s)", rbtPath, pr.versionErr), "check that rbt runs: "+orig+" --version")
		default:
			add("warn", fmt.Sprintf("rbt %s did not report an RBTools version", rbtPath), "check that rbt runs: "+orig+" --version")
		}

		// 2. Real rbt verbs that a wrapper verb answers instead.
		if pr.helpErr != nil {
			add("warn", fmt.Sprintf("rbt commands not checked: %s", pr.helpErr), "check that rbt runs: "+orig+" help")
		} else {
			wrapper := wrapperVerbNames()
			shadowed := 0
			for _, verb := range parseRbtHelpVerbs(pr.helpOut) {
				if !slices.Contains(wrapper, verb) {
					continue
				}
				shadowed++
				add("warn", fmt.Sprintf("rbt %s is also a wrapper command: %s %s runs the wrapper's, %s %s runs rbt's", verb, rbtName, verb, orig, verb),
					fmt.Sprintf("to run rbt's %s: %s %s", verb, orig, verb))
			}
			if shadowed == 0 {
				add("ok", "no rbt command is shadowed", "")
			}
		}
	}

	// 3. The files.
	if err != nil {
		msg := err.Error()
		if !strings.HasPrefix(msg, "rbt.yaml") {
			msg = "rbt.yaml: " + msg
		}
		add("error", msg, editFix)
	} else {
		for _, w := range warns {
			add("warn", w, editFix)
		}
		// Bug fields that were edited by hand: loading keeps them, so say what is wrong
		// with each (D-14, D-15). A profile without bug fields adds nothing (D-16).
		for _, p := range file.Profiles {
			if err := checkBugFromBranch(p.BugFromBranch); err != nil {
				msg := fmt.Sprintf("rbt profile %s: %s", p.Name, bugKeyName(err.Error()))
				if strings.Contains(msg, "valid regular expression") {
					msg += "; new posts ignore it"
				}
				add("warn", msg, editFix)
			}
			if err := checkBugURL(p.BugURL); err != nil {
				add("warn", fmt.Sprintf("rbt profile %s: %s", p.Name, bugKeyName(err.Error())), editFix)
			}
			for _, msg := range bugPatternProblems(p) {
				add("warn", fmt.Sprintf("rbt profile %s: %s", p.Name, msg), editFix)
			}
		}
		if len(file.Profiles) == 0 && len(file.Links) == 0 {
			add("ok", "rbt.yaml: no profiles yet", "")
		} else {
			add("ok", fmt.Sprintf("rbt.yaml: %s, %s", countOf(len(file.Profiles), "profile", "profiles"), countOf(len(file.Links), "link", "links")), "")
		}
	}
	dir := ctx.ConfigDir
	if dir == "" {
		dir = filepath.Dir(ctx.AddonConfig)
	}
	recs, recWarns, err := (&RecordStore{Path: filepath.Join(dir, recordsFile)}).Load()
	if err != nil {
		msg := err.Error()
		if !strings.HasPrefix(msg, recordsFile) {
			msg = recordsFile + ": " + msg
		}
		add("error", msg, editFix)
	} else {
		for _, w := range recWarns {
			add("warn", w, editFix)
		}
		for _, c := range clashChecks(recs) {
			add(c.Status, c.Message, c.Fix)
		}
		if profilesOK {
			for _, c := range bugRecordChecks(recs, file, rv) {
				add(c.Status, c.Message, c.Fix)
			}
		}
		if len(recs.Requests) == 0 && len(recs.Bugs) == 0 {
			add("ok", recordsFile+": no records yet", "")
		} else {
			add("ok", fmt.Sprintf("%s: %s, %s", recordsFile, countOf(len(recs.Requests), "alias", "aliases"), countOf(len(recs.Bugs), "bug", "bugs")), "")
		}
	}

	if profilesOK {
		// 4. The default profile.
		if file.Default != "" {
			if _, ok := file.find(file.Default); !ok {
				add("warn", fmt.Sprintf("the default rbt profile %s does not exist", file.Default),
					fmt.Sprintf("%s profile use --auto --global (or create it: %s profile add %s --server <url>)", rv, rv, shellarg.Quote(file.Default)))
			}
		}
		// 5. The links.
		out = append(out, linkChecks(ctx, rv, file, pr)...)
		// 6. Extra options whose name looks like a secret; the value is never read
		// out. An API token belongs in api_token (D-28).
		for _, p := range file.Profiles {
			q := shellarg.Quote(p.Name)
			for _, x := range p.Extra {
				if secretLooking(x) {
					add("warn", fmt.Sprintf("rbt profile %s keeps %s in rbt.yaml in plain text; %s: %s profile edit %s --api-token=...", p.Name, optionName(x), apiTokenPointer, rv, q),
						fmt.Sprintf("remove it: %s profile edit %s --no-extra (then add the others back with --extra), and let rbt ask for it", rv, q))
				}
			}
		}
		// 6b. Whether a stored api_token can be used by this rbt (D-27). The token
		// itself is never part of a message (D-28).
		if pr.tokenAsked {
			for _, p := range file.Profiles {
				if p.APIToken == "" {
					continue
				}
				// The token is bound to the profile's server (A-CR-01): without one the
				// wrapper never sends it, whatever rbt accepts.
				if p.Server == "" {
					add("warn", fmt.Sprintf("rbt profile %s: api_token is not used: the profile has no server", p.Name),
						fmt.Sprintf("the token goes only to the profile's own server: %s profile edit %s --server URL", rv, shellarg.Quote(p.Name)))
					continue
				}
				if pr.tokenErr != nil {
					add("warn", fmt.Sprintf("rbt profile %s: api_token not checked: could not ask rbt whether it accepts --api-token (%s)", p.Name, pr.tokenErr),
						fmt.Sprintf("check that rbt runs: %s post --help; until then the token is not sent", orig))
					continue
				}
				if pr.tokenAccepted {
					add("ok", fmt.Sprintf("rbt profile %s: api_token is sent as --api-token; it travels on rbt's command line, where other processes can see it while rbt runs", p.Name), "")
					continue
				}
				add("warn", fmt.Sprintf("rbt profile %s: api_token is not used: this rbt does not accept --api-token (RBTools 0.6 has none)", p.Name),
					fmt.Sprintf("nothing to do: rbt logs in as before, and the token is sent once rbt accepts --api-token (see API token in the rbt add-on docs); to remove it: %s profile edit %s --api-token=-", rv, shellarg.Quote(p.Name)))
			}
		}
		// 6c. A token in an rbt.yaml others can read (D-28, B-WR-01). Every save
		// makes the file 0600; a hand-made or copied file may still be wider.
		if slices.ContainsFunc(file.Profiles, func(p Profile) bool { return p.APIToken != "" }) {
			if fi, err := os.Stat(ctx.AddonConfig); err == nil && fi.Mode().Perm()&0o077 != 0 {
				add("warn", fmt.Sprintf("rbt.yaml holds an api_token and others can read it (mode %o)", fi.Mode().Perm()),
					"make it private: chmod 600 "+shellarg.Quote(ctx.AddonConfig))
			}
		}
		// 7. A per-terminal switch that outlived its profile.
		if sw := os.Getenv(envTerminal); sw != "" {
			if _, ok := file.find(sw); !ok {
				add("warn", fmt.Sprintf("this terminal's rbt profile switch names profile %s, which does not exist", sw), rv+" profile use --auto")
			}
		}
	}
	return out, nil
}

// bugPatternProblems is what is wrong with a profile's stored bug patterns and
// bug_detect, which loading keeps without compiling (D-22, D-23): more entries
// than the cap, and each entry that does not compile or whose template uses a
// group its regex lacks, named `bug_patterns entry N` from 1. New posts skip such
// an entry (detectBugs). Nothing is returned for a profile without problems.
func bugPatternProblems(p Profile) []string {
	var out []string
	if len(p.BugPatterns) > maxBugPatterns {
		out = append(out, fmt.Sprintf("bug_patterns has %d entries; only the first %d are used", len(p.BugPatterns), maxBugPatterns))
	}
	for i, bp := range p.BugPatterns {
		if _, err := compileBugPatterns([]BugPattern{bp}); err != nil {
			msg := strings.Replace(err.Error(), "bug pattern 1", fmt.Sprintf("bug_patterns entry %d", i+1), 1)
			out = append(out, msg+"; new posts skip it")
		}
	}
	if err := checkBugDetect(p.BugDetect); err != nil {
		out = append(out, err.Error())
	}
	return out
}

// bugKeyName turns the flag spelling a check error uses into the rbt.yaml key the
// user edits.
func bugKeyName(msg string) string {
	msg = strings.ReplaceAll(msg, "bug-from-branch", "bug_from_branch")
	return strings.ReplaceAll(msg, "bug-url", "bug_url")
}

// bugRecordChecks is the bug part of the records check: a bug that names a profile
// rbt.yaml does not hold (its link then uses the active profile), and a recorded bug
// ID that holds a space or comma, which `review update` cannot send to rbt as one ID
// (D-12, D-15). Nothing is returned for records without either problem (D-16).
func bugRecordChecks(recs Records, file File, rv string) []protocol.DoctorCheck {
	var out []protocol.DoctorCheck
	add := func(status, msg, fix string) {
		out = append(out, protocol.DoctorCheck{Status: status, Message: msg, Fix: fix})
	}
	for _, b := range recs.Bugs {
		if b.Profile == "" {
			continue
		}
		if _, ok := file.find(b.Profile); !ok {
			add("warn", fmt.Sprintf("bug %s: profile %s is not in rbt.yaml; its link uses the active profile's bug_url", b.ID, b.Profile), "")
		}
	}
	// Every ID the records hold, in file order: the bug entries, then any ID only a
	// request names (a hand-edited file).
	var ids []string
	for _, b := range recs.Bugs {
		ids = append(ids, b.ID)
	}
	for _, q := range recs.Requests {
		for _, id := range q.Bugs {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	for _, id := range ids {
		if parts := splitBugIDs(id); len(parts) == 1 && parts[0] == id {
			continue
		}
		alias := "<alias>"
		for _, q := range recs.Requests {
			if slices.Contains(q.Bugs, id) {
				alias = shellarg.Quote(q.Alias)
				break
			}
		}
		add("warn", fmt.Sprintf("bug %s holds a space or comma, so review update cannot send it to rbt", id),
			fmt.Sprintf("%s alias edit %s --drop-bug %s --bug <new id>", rv, alias, shellarg.Quote(id)))
	}
	return out
}

// clashChecks lists every name that is both a review request alias and a bug ID
// (D-16), in the order of the requests: the save that made it so warned once, and
// doctor keeps saying so. A bug ID only a request names (a hand-edited file)
// counts too.
func clashChecks(recs Records) []protocol.DoctorCheck {
	ids := map[string]bool{}
	for _, b := range recs.Bugs {
		ids[b.ID] = true
	}
	for _, q := range recs.Requests {
		for _, id := range q.Bugs {
			ids[id] = true
		}
	}
	var out []protocol.DoctorCheck
	for _, q := range recs.Requests {
		if !ids[q.Alias] {
			continue
		}
		n := matcher.Sanitize(q.Alias)
		out = append(out, protocol.DoctorCheck{
			Status:  "warn",
			Message: fmt.Sprintf("%s is both a review request alias and a bug ID", n),
			Fix:     fmt.Sprintf("use %s%s or %s%s, or rename one", aliasPrefix, n, bugPrefix, n),
		})
	}
	return out
}

// linkChecks is the links part of Doctor: a link to a missing profile, whether the
// repo add-on can be asked, and, when it can, links to repos that are not
// registered and repos that two patterns match.
func linkChecks(ctx addonsdk.Context, rv string, file File, pr probeResults) []protocol.DoctorCheck {
	var out []protocol.DoctorCheck
	add := func(status, msg, fix string) {
		out = append(out, protocol.DoctorCheck{Status: status, Message: matcher.Sanitize(msg), Fix: matcher.Sanitize(fix)})
	}
	for _, l := range file.Links {
		if _, ok := file.find(l.Profile); !ok {
			add("warn", fmt.Sprintf("rbt profile link %s names profile %s, which does not exist", l.Repo, l.Profile),
				fmt.Sprintf("%s link %s <profile>, or remove the link: %s unlink %s", rv, shellarg.Quote(l.Repo), rv, shellarg.Quote(l.Repo)))
		}
	}

	unavailable := errors.Is(pr.listErr, addonsdk.ErrQueryUnavailable) || errors.Is(pr.resolveErr, addonsdk.ErrQueryUnavailable)
	switch {
	case unavailable && len(file.Links) > 0:
		add("warn", "the repo add-on is not enabled; rbt profile links will not apply", "my-workspace addons enable repo")
		return out
	case unavailable:
		add("ok", "the repo add-on is not enabled (there are no rbt profile links to apply)", "")
		return out
	}
	if pr.resolveErr != nil {
		add("warn", fmt.Sprintf("repo.resolve failed: %s", pr.resolveErr), "run my-workspace doctor again, or check the repo add-on with: my-workspace addons")
	} else {
		add("ok", "repo.resolve is available; rbt profile links can apply", "")
	}
	if pr.listErr != nil {
		add("warn", fmt.Sprintf("repo.list failed: %s; links were not checked against the registered repos", pr.listErr),
			"run my-workspace doctor again, or check the repo add-on with: my-workspace addons")
		return out
	}

	registered := make(map[string]bool, len(pr.repos))
	for _, e := range pr.repos {
		registered[entryKey(e)] = true
	}
	if pr.truncated {
		add("warn", "the repo list was cut short; dangling links were not checked", "check each link by hand: "+rv+" link")
	} else {
		for _, l := range file.Links {
			if isGlob(l.Repo) || registered[l.Repo] {
				continue
			}
			q := shellarg.Quote(l.Repo)
			add("warn", fmt.Sprintf("rbt profile link %s -> %s is dangling: no repo %s is registered", l.Repo, l.Profile, l.Repo),
				fmt.Sprintf("if the repo was renamed: %s link <new-name> %s, then %s unlink %s; or just: %s unlink %s",
					rv, shellarg.Quote(l.Profile), rv, q, rv, q))
		}
	}
	for _, e := range pr.repos {
		key := entryKey(e)
		exact, globs := matchLinks(file.Links, key)
		if exact != nil || len(globs) < 2 {
			continue
		}
		parts := make([]string, len(globs))
		for i, g := range globs {
			parts[i] = g.Repo + " -> " + g.Profile
		}
		add("warn", fmt.Sprintf("repo %s matches two rbt profile links: %s", key, strings.Join(parts, ", ")),
			fmt.Sprintf("add an exact link, which wins: %s link %s <profile>", rv, shellarg.Quote(key)))
	}
	return out
}
