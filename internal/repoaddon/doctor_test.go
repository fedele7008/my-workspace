package repoaddon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// doctorCtx runs Doctor for a repo.yaml with the given content in an isolated
// HOME, with MW_STATE_DIR under it.
func doctorCtx(t *testing.T, content string) (ctx addonsdk.Context, home string) {
	t.Helper()
	s, file := newStore(t, content)
	t.Setenv("HOME", s.Home)
	return addonsdk.Context{Addon: "repo", AddonConfig: file, StateDir: filepath.Join(s.Home, "state"), Settings: json.RawMessage("{}")}, s.Home
}

func doctorChecks(t *testing.T, ctx addonsdk.Context) []protocol.DoctorCheck {
	t.Helper()
	got, err := Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func hasCheck(cs []protocol.DoctorCheck, status, msgSub string) (protocol.DoctorCheck, bool) {
	for _, c := range cs {
		if c.Status == status && strings.Contains(c.Message, msgSub) {
			return c, true
		}
	}
	return protocol.DoctorCheck{}, false
}

const doctorProfiles = `schema: 1
profiles:
  - alias: here
    parent: ~/work
    dir: here
    project: prod
    version: "1.0"
    remote: git@example.com:team/here.git
    ref: main
  - alias: gone
    parent: ~/work
    dir: gone
    project: gone
    version: "1.0"
    remote: git@example.com:team/gone.git
    ref: main
`

// TestRepoDoctor (DOC-02, D-21, D-22): the repo add-on's own health checks.
func TestRepoDoctor(t *testing.T) {
	t.Run("a missing directory is a warning with the command to restore or forget it", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		if err := os.MkdirAll(filepath.Join(home, "work", "here"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "gone: ~/work/gone is missing")
		if !ok {
			t.Fatalf("checks = %+v", got)
		}
		if want := "repo clone git@example.com:team/gone.git main --parent ~/work --dir gone (or, if you renamed or moved it: repo edit gone --path <new-folder>; or forget it: repo rm gone)"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		if _, ok := hasCheck(got, "warn", "here"); ok {
			t.Errorf("the present directory is reported: %+v", got)
		}
		if _, ok := hasCheck(got, "ok", "all directories present"); ok {
			t.Errorf("all-present line printed next to a problem: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(home, "work", "gone")); err == nil {
			t.Error("Doctor created the missing directory")
		}
	})

	t.Run("a profile that cannot be cloned again can only be forgotten", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: noremote\n    parent: ~/work\n    dir: noremote\n    project: a\n"+
			"  - alias: pinned\n    parent: ~/work\n    dir: pinned\n    project: b\n    remote: git@example.com:t/b.git\n    ref: abc1234\n    ref_type: commit\n"+
			"  - alias: noref\n    parent: ~/work\n    dir: noref\n    project: c\n    remote: git@example.com:t/c.git\n")
		got := doctorChecks(t, ctx)
		for _, n := range []string{"noremote", "pinned", "noref"} {
			want := "repo edit " + n + " --path <new-folder> if you renamed or moved it (or forget it: repo rm " + n + ")"
			if n == "noremote" {
				// D-03: nothing to clone from, so the only way back is the old copy.
				want = "copy the folder back from your old machine, or if you renamed or moved it: repo edit noremote --path <new-folder> (or forget it: repo rm noremote)"
			}
			c, ok := hasCheck(got, "warn", n+": ~/work/"+n+" is missing")
			if !ok || c.Fix != want {
				t.Errorf("%s: %+v (found %v), want fix %q", n, c, ok, want)
			}
		}
	})

	t.Run("a password in a remote is reported redacted and never printed", func(t *testing.T) {
		ctx, home := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: cred\n    parent: ~/work\n    dir: cred\n    project: a\n    remote: "+credentialRemote+"\n    ref: main\n")
		if err := os.MkdirAll(filepath.Join(home, "work", "cred"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "cred: the remote contains a password (")
		if !ok {
			t.Fatalf("checks = %+v", got)
		}
		if want := "repo edit cred --remote <an ssh URL>, or use a git credential helper"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		for _, c := range got {
			if strings.Contains(c.Message, "s3cr3tpass") || strings.Contains(c.Fix, "s3cr3tpass") {
				t.Errorf("the password is in the answer: %+v", c)
			}
		}
		if !strings.Contains(c.Message, "bob:***@example.com") {
			t.Errorf("message = %q, want the redacted remote", c.Message)
		}
	})

	t.Run("a missing checkout whose remote has a password restores from the redacted remote", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: cred\n    parent: ~/work\n    dir: cred\n    project: a\n    remote: "+credentialRemote+"\n    ref: main\n")
		got := doctorChecks(t, ctx)
		for _, c := range got {
			if strings.Contains(c.Message+c.Fix, "s3cr3tpass") {
				t.Errorf("the password is in the answer: %+v", c)
			}
		}
		if _, ok := hasCheck(got, "warn", "cred: ~/work/cred is missing"); !ok {
			t.Errorf("checks = %+v", got)
		}
	})

	t.Run("all directories present", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		for _, d := range []string{"here", "gone"} {
			if err := os.MkdirAll(filepath.Join(home, "work", d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		got := doctorChecks(t, ctx)
		if len(got) != 1 || got[0].Status != "ok" || got[0].Message != "2 profiles, all directories present" {
			t.Errorf("checks = %+v", got)
		}
	})

	t.Run("no profiles", func(t *testing.T) {
		for _, content := range []string{"", "schema: 1\nprofiles: []\n"} {
			ctx, _ := doctorCtx(t, content)
			got := doctorChecks(t, ctx)
			if len(got) != 1 || got[0].Status != "ok" || got[0].Message != "no repo profiles" {
				t.Errorf("repo.yaml %q: checks = %+v", content, got)
			}
		}
	})

	t.Run("an unparseable repo.yaml is one error with its line and nothing else", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n  - alias: x\n   dir: [unclosed\n")
		got := doctorChecks(t, ctx)
		if len(got) != 1 || got[0].Status != "error" || !strings.HasPrefix(got[0].Message, "repo.yaml") || !strings.Contains(got[0].Message, "line ") {
			t.Fatalf("checks = %+v, want one error with a line", got)
		}
		if got[0].Message != strings.TrimSpace(got[0].Message) || strings.HasPrefix(got[0].Message, "repo.yaml: repo.yaml") {
			t.Errorf("message = %q repeats the file name", got[0].Message)
		}
		if !strings.HasPrefix(got[0].Fix, "edit ") || !strings.HasSuffix(got[0].Fix, "repo.yaml") {
			t.Errorf("fix = %q, want `edit <path to repo.yaml>`", got[0].Fix)
		}
	})

	t.Run("a newer schema is an error", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 9\nprofiles: []\n")
		got := doctorChecks(t, ctx)
		if len(got) != 1 || got[0].Status != "error" || !strings.Contains(got[0].Message, "schema 9") {
			t.Errorf("checks = %+v", got)
		}
	})

	t.Run("load warnings are warnings with an edit fix", func(t *testing.T) {
		ctx, home := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: odd\n    parent: ~/work\n    dir: odd\n    colour: red\n")
		if err := os.MkdirAll(filepath.Join(home, "work", "odd"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "unknown key")
		if !ok || c.Fix != "edit "+ctx.AddonConfig {
			t.Errorf("checks = %+v, want an unknown-key warning with fix edit <path>", got)
		}
	})

	t.Run("an unreadable recent.json is a warning that only costs the jump order", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		for _, d := range []string{"here", "gone"} {
			if err := os.MkdirAll(filepath.Join(home, "work", d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		rp := filepath.Join(ctx.StateDir, "repo", "recent.json")
		if err := os.MkdirAll(filepath.Dir(rp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rp, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "recent.json: ")
		if !ok || c.Fix != "remove "+rp+"; it only holds the jump order" {
			t.Errorf("checks = %+v", got)
		}
		if _, ok := hasCheck(got, "ok", "all directories present"); !ok {
			t.Errorf("the profiles line is missing: %+v", got)
		}
		if b, err := os.ReadFile(rp); err != nil || string(b) != "{not json" {
			t.Errorf("recent.json was touched: %q, %v", b, err)
		}
	})

	t.Run("doctor changes nothing it reads", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		before := fileText(t, ctx.AddonConfig)
		doctorChecks(t, ctx)
		if after := fileText(t, ctx.AddonConfig); after != before {
			t.Errorf("repo.yaml changed:\n%s", after)
		}
		if _, err := os.Stat(filepath.Join(home, "work")); err == nil {
			t.Error("Doctor created ~/work")
		}
	})

	t.Run("text from repo.yaml is sanitised", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n  - alias: esc\n    parent: ~/work\n    dir: \"x\\e[31my\"\n    project: a\n")
		for _, c := range doctorChecks(t, ctx) {
			if strings.ContainsRune(c.Message+c.Fix, '\x1b') {
				t.Errorf("escape byte in %+v", c)
			}
		}
	})

	t.Run("refusals", func(t *testing.T) {
		if _, err := Doctor(addonsdk.Context{}); err == nil {
			t.Error("no MW_ADDON_CONFIG: want an error")
		}
		ctx, _ := doctorCtx(t, doctorProfiles)
		t.Setenv("HOME", "relative/home")
		got, err := Doctor(ctx)
		if err != nil || len(got) != 1 || got[0].Status != "error" || got[0].Fix == "" {
			t.Errorf("relative HOME: %+v, %v", got, err)
		}
	})
}

// driftYAML is a repo.yaml with one branch profile per name, all cloned from the
// same remote at main.
func driftYAML(names ...string) string {
	var b strings.Builder
	b.WriteString("schema: 1\nprofiles:\n")
	for _, n := range names {
		b.WriteString("  - alias: " + n + "\n    parent: ~/work\n    dir: " + n + "\n    project: prod\n" +
			"    remote: git@example.com:team/prod.git\n    ref: main\n    ref_type: branch\n")
	}
	return b.String()
}

// withGitDirs makes ~/work/<name>/.git for each name (a bare marker: git never
// runs in these tests, factsFn is stubbed).
func withGitDirs(t *testing.T, home string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(home, "work", n, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// stubFacts replaces factsFn (and, for the test, the doctor limits) and restores
// them afterwards.
func stubFacts(t *testing.T, fn func(ctx context.Context, dir string, p Profile) gitFacts) {
	t.Helper()
	oldFn, oldDeadline := factsFn, doctorDeadline
	factsFn = fn
	t.Cleanup(func() { factsFn, doctorDeadline = oldFn, oldDeadline })
}

// quietFacts is a checkout that matches a main-branch profile.
func quietFacts() gitFacts {
	return mkFacts(withRemote("origin", "git@example.com:team/prod.git"), withHead("main"), withRefs("refs/remotes/origin/main"))
}

// goneFacts is a checkout whose remote-tracking main disappeared.
func goneFacts() gitFacts {
	return mkFacts(withRemote("origin", "git@example.com:team/prod.git"), withHead("main"))
}

// TestRepoDoctorDriftDeadline (T-03.1-16): one stuck checkout costs one aggregated
// warning, not the section, and never more than the deadline.
func TestRepoDoctorDriftDeadline(t *testing.T) {
	run := func(t *testing.T, stuck func(ctx context.Context)) {
		ctx, home := doctorCtx(t, driftYAML("a", "b", "c"))
		withGitDirs(t, home, "a", "b", "c")
		stubFacts(t, func(c context.Context, dir string, p Profile) gitFacts {
			if p.Name() == "b" {
				stuck(c)
				return gitFacts{Err: errors.New("late answer")}
			}
			return goneFacts()
		})
		doctorDeadline = 100 * time.Millisecond
		start := time.Now()
		got := doctorChecks(t, ctx)
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Errorf("Doctor took %s with a 100ms deadline", d)
		}
		var msgs []string
		for _, c := range got {
			msgs = append(msgs, c.Status+" "+c.Message)
		}
		// Profile order: a's line, c's line, then the aggregate.
		ia, ic, iu := -1, -1, -1
		for i, c := range got {
			switch {
			case strings.HasPrefix(c.Message, "a: main is not on origin"):
				ia = i
			case strings.HasPrefix(c.Message, "c: main is not on origin"):
				ic = i
			case c.Message == "git checks did not finish in time for 1 profiles: b":
				iu = i
				if c.Status != "warn" || c.Fix == "" {
					t.Errorf("aggregate = %+v", c)
				}
			}
		}
		if ia < 0 || ic < 0 || iu < 0 || !(ia < ic && ic < iu) {
			t.Errorf("positions a=%d c=%d aggregate=%d in %q", ia, ic, iu, msgs)
		}
		if _, ok := hasCheck(got, "warn", "b: "); ok {
			t.Errorf("the unfinished profile has a line of its own: %q", msgs)
		}
	}
	t.Run("a stub that honours the context", func(t *testing.T) {
		run(t, func(c context.Context) { <-c.Done() })
	})
	t.Run("a stub that ignores the context", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		run(t, func(context.Context) { <-release })
	})
	t.Run("more than five unfinished names are cut", func(t *testing.T) {
		names := []string{"a", "b", "c", "d", "e", "f", "g"}
		ctx, home := doctorCtx(t, driftYAML(names...))
		withGitDirs(t, home, names...)
		stubFacts(t, func(c context.Context, dir string, p Profile) gitFacts { <-c.Done(); return gitFacts{} })
		doctorDeadline = 50 * time.Millisecond
		got := doctorChecks(t, ctx)
		if _, ok := hasCheck(got, "warn", "git checks did not finish in time for 7 profiles: a, b, c, d, e, …"); !ok {
			t.Errorf("checks = %+v", got)
		}
	})
}

// TestRepoDoctorDriftWorkers: at most doctorWorkers checkouts are looked at at
// once, and the answer keeps profile order.
func TestRepoDoctorDriftWorkers(t *testing.T) {
	var names []string
	for i := 0; i < 20; i++ {
		names = append(names, fmt.Sprintf("p%02d", i))
	}
	ctx, home := doctorCtx(t, driftYAML(names...))
	withGitDirs(t, home, names...)
	var running, peak atomic.Int32
	stubFacts(t, func(c context.Context, dir string, p Profile) gitFacts {
		n := running.Add(1)
		defer running.Add(-1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		return goneFacts()
	})
	got := doctorChecks(t, ctx)
	if p := peak.Load(); p > doctorWorkers || p < 2 {
		t.Errorf("peak concurrency = %d, want 2..%d", p, doctorWorkers)
	}
	var order []string
	for _, c := range got {
		if strings.Contains(c.Message, ": main is not on origin") {
			order = append(order, strings.SplitN(c.Message, ":", 2)[0])
		}
	}
	if strings.Join(order, ",") != strings.Join(names, ",") {
		t.Errorf("lines in order %v, want %v", order, names)
	}
}

// TestRepoDoctorDriftSelection: only a present directory with a .git gets facts.
func TestRepoDoctorDriftSelection(t *testing.T) {
	ctx, home := doctorCtx(t, driftYAML("withgit", "nogit", "gone"))
	withGitDirs(t, home, "withgit")
	if err := os.MkdirAll(filepath.Join(home, "work", "nogit"), 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	stubFacts(t, func(c context.Context, dir string, p Profile) gitFacts {
		mu.Lock()
		seen = append(seen, p.Name())
		mu.Unlock()
		return quietFacts()
	})
	doctorChecks(t, ctx)
	if strings.Join(seen, ",") != "withgit" {
		t.Errorf("factsFn ran for %v, want only withgit", seen)
	}

	// A worktree's .git is a file and counts.
	if err := os.WriteFile(filepath.Join(home, "work", "nogit", ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seen = nil
	doctorChecks(t, ctx)
	sort.Strings(seen)
	if strings.Join(seen, ",") != "nogit,withgit" {
		t.Errorf("with a .git file factsFn ran for %v", seen)
	}
}

// TestRepoDoctorDriftCounted: a drift warning is a problem, a neutral line is not.
func TestRepoDoctorDriftCounted(t *testing.T) {
	ctx, home := doctorCtx(t, driftYAML("a"))
	withGitDirs(t, home, "a")
	stubFacts(t, func(context.Context, string, Profile) gitFacts { return goneFacts() })
	got := doctorChecks(t, ctx)
	if _, ok := hasCheck(got, "warn", "a: main is not on origin"); !ok {
		t.Fatalf("checks = %+v", got)
	}
	if _, ok := hasCheck(got, "ok", "all directories present"); ok {
		t.Errorf("all-present line printed next to drift: %+v", got)
	}
	assertDriftInvariants(t, got)

	// Only the neutral HEAD line: still all present.
	stubFacts(t, func(context.Context, string, Profile) gitFacts {
		return mkFacts(withRemote("origin", "git@example.com:team/prod.git"), withHead("feature-x"), withRefs("refs/remotes/origin/main"))
	})
	got = doctorChecks(t, ctx)
	if _, ok := hasCheck(got, "ok", "a: on feature-x (local branch; profile ref main)"); !ok {
		t.Errorf("neutral line missing: %+v", got)
	}
	if _, ok := hasCheck(got, "ok", "1 profiles, all directories present"); !ok {
		t.Errorf("all-present line missing next to a neutral line: %+v", got)
	}
	for _, c := range got {
		if c.Status != "ok" {
			t.Errorf("a work branch produced %+v", c)
		}
	}
}

// TestRepoDoctorDriftFailedGather: a checkout git cannot read is one warning for
// that profile, the rest still print.
func TestRepoDoctorDriftFailedGather(t *testing.T) {
	ctx, home := doctorCtx(t, driftYAML("a", "b"))
	withGitDirs(t, home, "a", "b")
	stubFacts(t, func(c context.Context, dir string, p Profile) gitFacts {
		if p.Name() == "a" {
			return gitFacts{Err: errors.New("fatal: not a git repository")}
		}
		return goneFacts()
	})
	got := doctorChecks(t, ctx)
	c, ok := hasCheck(got, "warn", "a: git checks failed: fatal: not a git repository")
	if !ok || c.Fix != "check the checkout with: git -C ~/work/a status" {
		t.Errorf("a: %+v (%v)", c, ok)
	}
	if _, ok := hasCheck(got, "warn", "b: main is not on origin"); !ok {
		t.Errorf("b missing: %+v", got)
	}
}

// stubOnline replaces onlineFn and the online deadline and restores them.
func stubOnline(t *testing.T, fn func(ctx context.Context, url, ref string) (string, error)) {
	t.Helper()
	oldFn, oldDeadline := onlineFn, onlineDeadline
	onlineFn = fn
	t.Cleanup(func() { onlineFn, onlineDeadline = oldFn, oldDeadline })
}

// TestRepoDoctorOnline (D-15, D-19, T-03.1-22): --online asks every eligible
// profile's remote, whatever its folder; plain doctor asks none; a stuck remote
// costs one aggregated line.
func TestRepoDoctorOnline(t *testing.T) {
	const yaml = `schema: 1
profiles:
  - {alias: a, parent: ~/work, dir: a, project: prod, remote: "git@example.com:team/prod.git", ref: main, ref_type: branch}
  - {alias: nor, parent: ~/work, dir: nor, project: prod, ref: main, ref_type: branch}
  - {alias: com, parent: ~/work, dir: com, project: prod, remote: "git@example.com:team/prod.git", ref: abc123def456, ref_type: commit}
  - {alias: dash, parent: ~/work, dir: dash, project: prod, remote: "git@example.com:team/prod.git", ref: "-x", ref_type: branch}
`
	var mu sync.Mutex
	var asked []string
	record := func(ref string) { mu.Lock(); asked = append(asked, ref); mu.Unlock() }

	t.Run("plain doctor never asks", func(t *testing.T) {
		ctx, home := doctorCtx(t, yaml)
		withGitDirs(t, home, "a", "nor", "com", "dash")
		stubFacts(t, func(context.Context, string, Profile) gitFacts { return quietFacts() })
		stubOnline(t, func(_ context.Context, _, ref string) (string, error) { record(ref); return "", ErrUnknownRef })
		asked = nil
		doctorChecks(t, ctx)
		if len(asked) != 0 {
			t.Errorf("onlineFn ran for %v without --online", asked)
		}
	})
	t.Run("online asks eligible profiles only", func(t *testing.T) {
		ctx, home := doctorCtx(t, yaml)
		withGitDirs(t, home, "a", "nor", "com", "dash")
		ctx.DoctorOnline = true
		stubFacts(t, func(context.Context, string, Profile) gitFacts { return quietFacts() })
		stubOnline(t, func(_ context.Context, _, ref string) (string, error) { record(ref); return "", ErrUnknownRef })
		asked = nil
		got := doctorChecks(t, ctx)
		if !slices.Equal(asked, []string{"main"}) {
			t.Errorf("onlineFn ran for %q, want only main (a)", asked)
		}
		c, ok := hasCheck(got, "warn", "a: main is no longer on git@example.com:team/prod.git")
		if !ok || c.Fix == "" {
			t.Errorf("checks = %+v", got)
		}
		for _, other := range []string{"nor", "com", "dash"} {
			if _, ok := hasCheck(got, "warn", other+": -x is no longer on"); ok {
				t.Errorf("profile %q was reported online: %+v", other, got)
			}
		}
		n := 0
		for _, c := range got {
			if strings.Contains(c.Message, "no longer on") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d online lines, want 1: %+v", n, got)
		}
	})
	t.Run("deadline gives one aggregated line", func(t *testing.T) {
		ctx, home := doctorCtx(t, driftYAML("a", "b"))
		withGitDirs(t, home, "a", "b")
		ctx.DoctorOnline = true
		stubFacts(t, func(context.Context, string, Profile) gitFacts { return goneFacts() })
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		stubOnline(t, func(_ context.Context, _, _ string) (string, error) { <-release; return "branch", nil })
		onlineDeadline = 100 * time.Millisecond
		start := time.Now()
		got := doctorChecks(t, ctx)
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Errorf("Doctor took %s with a 100ms online deadline", d)
		}
		c, ok := hasCheck(got, "warn", "online checks did not finish in time for 2 profiles: a, b")
		if !ok || c.Fix != "run my-workspace doctor --online again" {
			t.Errorf("checks = %+v", got)
		}
		// The offline ref check is kept for the profiles not answered.
		if _, ok := hasCheck(got, "warn", "a: main is not on origin"); !ok {
			t.Errorf("offline check lost: %+v", got)
		}
	})
	t.Run("missing_folder", func(t *testing.T) {
		ctx, home := doctorCtx(t, driftYAML("gone", "nogit"))
		if err := os.MkdirAll(filepath.Join(home, "work", "nogit"), 0o755); err != nil {
			t.Fatal(err)
		}
		var facts int32
		stubFacts(t, func(context.Context, string, Profile) gitFacts { atomic.AddInt32(&facts, 1); return quietFacts() })
		var calls int32
		stubOnline(t, func(context.Context, string, string) (string, error) {
			atomic.AddInt32(&calls, 1)
			return "", ErrUnknownRef
		})

		offline := doctorChecks(t, ctx)
		if atomic.LoadInt32(&calls) != 0 {
			t.Fatalf("offline doctor asked %d remotes", calls)
		}

		ctx.DoctorOnline = true
		got := doctorChecks(t, ctx)
		if n := atomic.LoadInt32(&calls); n != 2 {
			t.Errorf("onlineFn ran %d times, want 2 (one per profile)", n)
		}
		if n := atomic.LoadInt32(&facts); n != 0 {
			t.Errorf("factsFn ran %d times, want 0", n)
		}
		missing, ok := hasCheck(got, "warn", "gone: ~/work/gone is missing")
		if !ok {
			t.Fatalf("missing line lost: %+v", got)
		}
		wantOffline, ok := hasCheck(offline, "warn", "gone: ~/work/gone is missing")
		if !ok || missing != wantOffline {
			t.Errorf("missing line changed: online %+v, offline %+v", missing, wantOffline)
		}
		for _, n := range []string{"gone", "nogit"} {
			if _, ok := hasCheck(got, "warn", n+": main is no longer on"); !ok {
				t.Errorf("no online line for %s: %+v", n, got)
			}
		}
		// Order: the missing line comes before its online line.
		im, io := -1, -1
		for i, c := range got {
			switch {
			case strings.HasPrefix(c.Message, "gone: ~/work/gone is missing"):
				im = i
			case strings.HasPrefix(c.Message, "gone: main is no longer on"):
				io = i
			}
		}
		if im < 0 || io < im {
			t.Errorf("order: missing=%d online=%d", im, io)
		}
		// Without --online the output is the offline output.
		ctx.DoctorOnline = false
		if again := doctorChecks(t, ctx); !slices.Equal(again, offline) {
			t.Errorf("offline output changed: %+v vs %+v", again, offline)
		}
		if n := atomic.LoadInt32(&calls); n != 2 {
			t.Errorf("a later offline run called onlineFn (%d total)", n)
		}
	})
}

// TestRepoDoctorNames (FB-14, D-04): every fix the doctor prints says the name the
// user gave the repo command; without a name from the core the text is the
// default one, byte for byte.
func TestRepoDoctorNames(t *testing.T) {
	const profiles = "schema: 1\nprofiles:\n" +
		"  - alias: gone\n    parent: ~/work\n    dir: gone\n    project: gone\n    remote: git@example.com:team/gone.git\n    ref: main\n" +
		"  - alias: noremote\n    parent: ~/work\n    dir: noremote\n    project: a\n" +
		"  - alias: pinned\n    parent: ~/work\n    dir: pinned\n    project: b\n    remote: git@example.com:t/b.git\n    ref: abc1234\n    ref_type: commit\n" +
		"  - alias: cred\n    parent: ~/work\n    dir: cred\n    project: c\n    remote: " + credentialRemote + "\n    ref: main\n"
	fixes := func(t *testing.T, names string) string {
		t.Helper()
		ctx, home := doctorCtx(t, profiles)
		if err := os.MkdirAll(filepath.Join(home, "work", "cred"), 0o755); err != nil {
			t.Fatal(err)
		}
		if names != "" {
			t.Setenv("MW_COMMAND_NAMES", names)
			named := addonsdk.FromEnv()
			named.Addon, named.AddonConfig, named.StateDir, named.Settings = ctx.Addon, ctx.AddonConfig, ctx.StateDir, ctx.Settings
			ctx = named
		}
		var out []string
		for _, c := range doctorChecks(t, ctx) {
			if c.Fix != "" {
				out = append(out, c.Fix)
			}
		}
		return strings.Join(out, "\n")
	}

	renamed := fixes(t, `{"repo":"rp","jump":"go2"}`)
	for _, want := range []string{
		"rp clone git@example.com:team/gone.git main --parent ~/work --dir gone (or, if you renamed or moved it: rp edit gone --path <new-folder>; or forget it: rp rm gone)",
		"copy the folder back from your old machine, or if you renamed or moved it: rp edit noremote --path <new-folder> (or forget it: rp rm noremote)",
		"rp edit pinned --path <new-folder> if you renamed or moved it (or forget it: rp rm pinned)",
		"rp edit cred --remote <an ssh URL>, or use a git credential helper",
	} {
		if !strings.Contains(renamed, want) {
			t.Errorf("renamed fixes lack %q:\n%s", want, renamed)
		}
	}
	if strings.Contains(renamed, "repo ") {
		t.Errorf("a default command word is left in the renamed fixes:\n%s", renamed)
	}

	def := fixes(t, "")
	for _, want := range []string{
		"repo clone git@example.com:team/gone.git main --parent ~/work --dir gone (or, if you renamed or moved it: repo edit gone --path <new-folder>; or forget it: repo rm gone)",
		"copy the folder back from your old machine, or if you renamed or moved it: repo edit noremote --path <new-folder> (or forget it: repo rm noremote)",
		"repo edit pinned --path <new-folder> if you renamed or moved it (or forget it: repo rm pinned)",
		"repo edit cred --remote <an ssh URL>, or use a git credential helper",
	} {
		if !strings.Contains(def, want) {
			t.Errorf("default fixes lack %q:\n%s", want, def)
		}
	}
}

// writeGitConfig writes a hand-made .git/config under dir (no git is run) with
// the given content, creating the directories.
func writeGitConfig(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeHead writes dir/.git/HEAD (dir must already hold .git).
func writeHead(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func remoteConfig(url string) string {
	return "[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = " + url + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
}

// TestRepoDoctorRenamedGuess: a missing checkout whose sibling clone has the same
// remote is named as the fix; every ambiguous or unsafe case guesses nothing.
// No git runs: the clones are hand-written .git/config files.
func TestRepoDoctorRenamedGuess(t *testing.T) {
	const profile = "schema: 1\nprofiles:\n" +
		"  - alias: gone\n    parent: ~/work\n    dir: gone\n    project: gone\n    remote: git@example.com:team/gone.git\n    ref: main\n"
	const remote = "git@example.com:team/gone.git"
	fix := func(t *testing.T, ctx addonsdk.Context) string {
		t.Helper()
		c, ok := hasCheck(doctorChecks(t, ctx), "warn", "gone: ~/work/gone is missing")
		if !ok {
			t.Fatal("no missing-directory check")
		}
		return c.Fix
	}
	guessed := "repo edit gone --path ~/work/gone-renamed (it looks renamed: ~/work/gone-renamed is a clone of the same remote; or forget it: repo rm gone)"
	clonable := "repo clone git@example.com:team/gone.git main --parent ~/work --dir gone (or, if you renamed or moved it: repo edit gone --path <new-folder>; or forget it: repo rm gone)"

	t.Run("a single sibling clone with the same remote is the fix", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		// A trailing .git and a different case of nothing else must not matter.
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"), remoteConfig("git@example.com:team/gone"))
		writeHead(t, filepath.Join(home, "work", "gone-renamed"), "ref: refs/heads/main\n")
		writeGitConfig(t, filepath.Join(home, "work", "other"), remoteConfig("git@example.com:team/other.git"))
		if got := fix(t, ctx); got != guessed {
			t.Errorf("fix = %q, want %q", got, guessed)
		}
	})

	t.Run("a clone whose ref cannot be compared is only a might-be", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"), remoteConfig(remote)) // no HEAD
		want := "repo edit gone --path ~/work/gone-renamed (it might be renamed: ~/work/gone-renamed is a clone of the same remote, but its checked-out ref could not be checked against the profile's; or forget it: repo rm gone)"
		if got := fix(t, ctx); got != want {
			t.Errorf("fix = %q, want %q", got, want)
		}
		writeHead(t, filepath.Join(home, "work", "gone-renamed"), "0123456789abcdef0123456789abcdef01234567\n") // detached
		if got := fix(t, ctx); got != want {
			t.Errorf("detached HEAD: fix = %q, want %q", got, want)
		}
	})

	t.Run("a clone of another version is not the rename (WR-03)", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		other := filepath.Join(home, "work", "gone-7.3")
		writeGitConfig(t, other, remoteConfig(remote))
		writeHead(t, other, "ref: refs/heads/release/7.3\n")
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
		// With the clone of the right branch beside it, that one is the guess.
		right := filepath.Join(home, "work", "gone-renamed")
		writeGitConfig(t, right, remoteConfig(remote))
		writeHead(t, right, "ref: refs/heads/main\n")
		if got := fix(t, ctx); got != guessed {
			t.Errorf("fix = %q, want %q", got, guessed)
		}
	})

	t.Run("a tag and a commit profile compare HEAD with the tag or commit", func(t *testing.T) {
		const sha = "0123456789abcdef0123456789abcdef01234567"
		tagged := "schema: 1\nprofiles:\n  - alias: gone\n    parent: ~/work\n    dir: gone\n    project: gone\n    remote: " + remote + "\n    ref: v1.0\n    ref_type: tag\n"
		ctx, home := doctorCtx(t, tagged)
		dir := filepath.Join(home, "work", "gone-renamed")
		writeGitConfig(t, dir, remoteConfig(remote))
		writeHead(t, dir, sha+"\n")
		if err := os.MkdirAll(filepath.Join(dir, ".git", "refs", "tags"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "refs", "tags", "v1.0"), []byte(sha+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := fix(t, ctx); got != guessed {
			t.Errorf("tag at HEAD: fix = %q, want %q", got, guessed)
		}
		writeHead(t, dir, "ref: refs/heads/main\n")
		if got := fix(t, ctx); strings.Contains(got, "--path ~/work/gone-renamed") {
			t.Errorf("a clone on a branch was offered for a tag profile: %q", got)
		}
	})

	t.Run("a folder two missing profiles would get is nobody's guess", func(t *testing.T) {
		two := profile + "  - alias: gone2\n    parent: ~/work\n    dir: gone2\n    project: gone\n    remote: " + remote + "\n    ref: main\n"
		ctx, home := doctorCtx(t, two)
		dir := filepath.Join(home, "work", "gone-renamed")
		writeGitConfig(t, dir, remoteConfig(remote))
		writeHead(t, dir, "ref: refs/heads/main\n")
		for _, c := range doctorChecks(t, ctx) {
			if strings.Contains(c.Fix, "--path ~/work/gone-renamed") {
				t.Errorf("both missing profiles were pointed at one clone: %q", c.Fix)
			}
		}
	})

	t.Run("a quoted url and a second remote section are read", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"),
			"# comment\n[remote \"upstream\"]\n\turl = git@example.com:other/x.git\n[remote \"fork\"]\n\turl = \""+remote+"/\"\n")
		writeHead(t, filepath.Join(home, "work", "gone-renamed"), "ref: refs/heads/main\n")
		if got := fix(t, ctx); got != guessed {
			t.Errorf("fix = %q, want %q", got, guessed)
		}
	})

	t.Run("a url outside a remote section is not a remote", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"), "[url \"x\"]\n\turl = "+remote+"\n")
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
	})

	t.Run("two matching clones are ambiguous", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		writeGitConfig(t, filepath.Join(home, "work", "gone-a"), remoteConfig(remote))
		writeGitConfig(t, filepath.Join(home, "work", "gone-b"), remoteConfig(remote))
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
	})

	t.Run("a clone another profile owns is not offered", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile+
			"  - alias: owner\n    parent: ~/work\n    dir: gone-renamed\n    project: gone\n    remote: "+remote+"\n    ref: main\n")
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"), remoteConfig(remote))
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
	})

	t.Run("a .git file is not a clone to offer", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		dir := filepath.Join(home, "work", "gone-renamed")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
	})

	t.Run("an oversized config is not read", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"),
			strings.Repeat("# padding\n", 7000)+remoteConfig(remote))
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
	})

	t.Run("more than 64 clones to look at gives up", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		for i := 0; i < guessMaxCandidates+1; i++ {
			writeGitConfig(t, filepath.Join(home, "work", fmt.Sprintf("c%03d", i)), remoteConfig("git@example.com:team/c.git"))
		}
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"), remoteConfig(remote))
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
	})

	t.Run("a profile without a remote guesses nothing", func(t *testing.T) {
		ctx, home := doctorCtx(t, "schema: 1\nprofiles:\n  - alias: gone\n    parent: ~/work\n    dir: gone\n    project: gone\n")
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"), remoteConfig(remote))
		want := "copy the folder back from your old machine, or if you renamed or moved it: repo edit gone --path <new-folder> (or forget it: repo rm gone)"
		if got := fix(t, ctx); got != want {
			t.Errorf("fix = %q, want %q", got, want)
		}
	})

	t.Run("an unreadable parent guesses nothing", func(t *testing.T) {
		ctx, _ := doctorCtx(t, profile) // ~/work does not exist
		if got := fix(t, ctx); got != clonable {
			t.Errorf("fix = %q, want %q", got, clonable)
		}
	})

	t.Run("the user's command name is used and no default word is left", func(t *testing.T) {
		ctx, home := doctorCtx(t, profile)
		writeGitConfig(t, filepath.Join(home, "work", "gone-renamed"), remoteConfig(remote))
		writeHead(t, filepath.Join(home, "work", "gone-renamed"), "ref: refs/heads/main\n")
		t.Setenv("MW_COMMAND_NAMES", `{"repo":"rp"}`)
		named := addonsdk.FromEnv()
		named.Addon, named.AddonConfig, named.StateDir, named.Settings = ctx.Addon, ctx.AddonConfig, ctx.StateDir, ctx.Settings
		got := fix(t, named)
		want := "rp edit gone --path ~/work/gone-renamed (it looks renamed: ~/work/gone-renamed is a clone of the same remote; or forget it: rp rm gone)"
		if got != want {
			t.Errorf("fix = %q, want %q", got, want)
		}
		if strings.Contains(got, "repo ") {
			t.Errorf("a default command word is left: %q", got)
		}
	})
}

// TestRepoDoctorMissingRoot: two or more missing profiles under one folder that is
// itself gone are one check naming relocate; a single one, or a folder that
// exists, adds nothing.
func TestRepoDoctorMissingRoot(t *testing.T) {
	entry := func(alias, parent string) string {
		return "  - alias: " + alias + "\n    parent: " + parent + "\n    dir: " + alias + "\n    project: " + alias + "\n    remote: git@example.com:t/" + alias + ".git\n    ref: main\n"
	}
	grouped := func(cs []protocol.DoctorCheck) (protocol.DoctorCheck, bool) {
		return hasCheck(cs, "warn", " live in ")
	}

	t.Run("two profiles under a missing folder", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+entry("a", "~/work")+entry("b", "~/work/team"))
		c, ok := grouped(doctorChecks(t, ctx))
		if !ok {
			t.Fatal("no grouped check")
		}
		if want := "2 profiles live in ~/work, which is missing"; c.Message != want {
			t.Errorf("message = %q, want %q", c.Message, want)
		}
		if want := "if you renamed or moved it: repo relocate ~/work <new-folder>"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
	})

	t.Run("the user's command name is used", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+entry("a", "~/work")+entry("b", "~/work"))
		t.Setenv("MW_COMMAND_NAMES", `{"repo":"rp"}`)
		named := addonsdk.FromEnv()
		named.Addon, named.AddonConfig, named.StateDir, named.Settings = ctx.Addon, ctx.AddonConfig, ctx.StateDir, ctx.Settings
		ctx = named
		c, ok := grouped(doctorChecks(t, ctx))
		if !ok || c.Fix != "if you renamed or moved it: rp relocate ~/work <new-folder>" {
			t.Errorf("check = %+v (found %v)", c, ok)
		}
	})

	t.Run("a single missing profile adds nothing", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+entry("a", "~/work"))
		if c, ok := grouped(doctorChecks(t, ctx)); ok {
			t.Errorf("unexpected check %+v", c)
		}
	})

	t.Run("missing profiles under a parent that exists add nothing", func(t *testing.T) {
		ctx, home := doctorCtx(t, "schema: 1\nprofiles:\n"+entry("a", "~/work")+entry("b", "~/work"))
		if err := os.MkdirAll(filepath.Join(home, "work"), 0o755); err != nil {
			t.Fatal(err)
		}
		if c, ok := grouped(doctorChecks(t, ctx)); ok {
			t.Errorf("unexpected check %+v", c)
		}
	})

	t.Run("home itself is never the missing folder", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+entry("a", "~/x/y")+entry("b", "~/z"))
		c, ok := grouped(doctorChecks(t, ctx))
		if ok {
			t.Errorf("unexpected check %+v", c)
		}
	})
}

// TestRepoDoctorFixesAreQuoted (WR-04): a folder or name with a space or a shell
// metacharacter is one quoted word in every fix line, so pasting the line cannot
// run part of the name.
func TestRepoDoctorFixesAreQuoted(t *testing.T) {
	const remote = "git@example.com:team/gone.git"
	ctx, home := doctorCtx(t, "schema: 1\nprofiles:\n"+
		"  - parent: ~/my work\n    dir: 'a;b $(x)'\n    project: gone\n    remote: "+remote+"\n    ref: main\n"+
		"  - alias: ren\n    parent: ~/work\n    dir: ren\n    project: ren\n    remote: git@example.com:team/ren.git\n    ref: main\n")
	renamed := filepath.Join(home, "work", "it's here")
	writeGitConfig(t, renamed, remoteConfig("git@example.com:team/ren.git"))
	writeHead(t, renamed, "ref: refs/heads/main\n")

	checks := doctorChecks(t, ctx)
	c, ok := hasCheck(checks, "warn", " is missing")
	if !ok {
		t.Fatal("no missing-directory check")
	}
	want := `repo clone git@example.com:team/gone.git main --parent ~/'my work' --dir 'a;b $(x)'`
	if got := c.Fix; len(got) < len(want) || got[:len(want)] != want {
		t.Errorf("fix = %q, want it to start with %q", got, want)
	}
	if !strings.Contains(c.Fix, `repo edit 'a;b $(x)' --path <new-folder>`) || !strings.Contains(c.Fix, `repo rm 'a;b $(x)'`) {
		t.Errorf("the name is not quoted in %q", c.Fix)
	}
	var got string
	for _, c := range checks {
		if strings.HasPrefix(c.Message, "ren: ") && strings.Contains(c.Fix, "--path") {
			got = c.Fix
		}
	}
	if want := `repo edit ren --path ~/'work/it'\''s here' (it looks renamed:`; !strings.HasPrefix(got, want) {
		t.Errorf("guess fix = %q, want prefix %q", got, want)
	}
}
