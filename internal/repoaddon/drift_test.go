package repoaddon

import (
	"errors"
	"os"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

// driftHome is the HOME of the pure drift tests; no file under it is read.
const driftHome = "/home/u"

// driftProfile is a branch profile with a remote; mutate adjusts it.
func driftProfile(mutate func(*Profile)) Profile {
	p := Profile{Alias: "p72", Parent: "~/work", Dir: "p72", Project: "prod", Version: "7.2",
		Remote: "git@example.com:team/prod.git", Ref: "release/7.2", RefType: "branch"}
	if mutate != nil {
		mutate(&p)
	}
	return p
}

// driftFacts builds facts from alternating remote name and URL, then the full
// names of the refs that exist.
type driftOpt func(*gitFacts)

func withRemote(name, url string) driftOpt {
	return func(f *gitFacts) {
		f.Remotes[name] = url
		f.RemoteOrder = append(f.RemoteOrder, name)
	}
}
func withHead(b string) driftOpt { return func(f *gitFacts) { f.Head = b } }
func detached() driftOpt         { return func(f *gitFacts) { f.Detached = true } }
func withRefs(r ...string) driftOpt {
	return func(f *gitFacts) {
		for _, n := range r {
			f.Refs[n] = true
		}
	}
}

func mkFacts(opts ...driftOpt) gitFacts {
	f := gitFacts{Remotes: map[string]string{}, Refs: map[string]bool{}}
	for _, o := range opts {
		o(&f)
	}
	return f
}

type wantCheck struct{ status, msg, fix string }

// TestDriftChecks (D-04, D-15..D-19): the whole decision table on hand-made facts;
// no git runs.
func TestDriftChecks(t *testing.T) {
	const origin = "git@example.com:team/prod.git"
	const online = " (ask the remote with: my-workspace doctor --online)"
	tests := []struct {
		name string
		p    Profile
		f    gitFacts
		want []wantCheck
	}{
		{"matching branch profile is quiet",
			driftProfile(nil), mkFacts(withRemote("origin", origin), withHead("release/7.2"), withRefs("refs/remotes/origin/release/7.2")),
			nil},
		{"a failed gather is one warning and nothing else",
			driftProfile(nil), gitFacts{Err: errors.New("fatal: not a git repository")},
			[]wantCheck{{"warn", "p72: git checks failed: fatal: not a git repository", "check the checkout with: git -C ~/work/p72 status"}}},
		{"branch gone from the remote (D-15)",
			driftProfile(nil), mkFacts(withRemote("origin", origin), withHead("release/7.2")),
			[]wantCheck{{"warn", "p72: release/7.2 is not on origin (no refs/remotes/origin/release/7.2; deleted upstream, or a local branch only?)",
				"repo edit p72 --ref <branch or tag>" + online}}},
		{"branch is now a tag (D-17)",
			driftProfile(func(p *Profile) { p.Ref = "v7.2.1" }), mkFacts(withRemote("origin", origin), withHead("v7.2.1"), withRefs("refs/tags/v7.2.1")),
			[]wantCheck{{"warn", "p72: v7.2.1 is now a tag, profile says branch", "repo edit p72 --ref-type tag"}}},
		{"tag profile with the tag present is quiet",
			driftProfile(func(p *Profile) { p.Ref = "v7.2.1"; p.RefType = "tag" }),
			mkFacts(withRemote("origin", origin), detached(), withRefs("refs/tags/v7.2.1")),
			nil},
		{"tag is now a branch (D-17)",
			driftProfile(func(p *Profile) { p.Ref = "rel"; p.RefType = "tag" }),
			mkFacts(withRemote("origin", origin), detached(), withRefs("refs/remotes/origin/rel")),
			[]wantCheck{{"warn", "p72: rel is now a branch, profile says tag", "repo edit p72 --ref-type branch"}}},
		{"tag missing from the checkout",
			driftProfile(func(p *Profile) { p.Ref = "v9"; p.RefType = "tag" }),
			mkFacts(withRemote("origin", origin), detached()),
			[]wantCheck{{"warn", "p72: tag v9 is not in the checkout", "repo edit p72 --ref <branch or tag>" + online}}},
		{"commit profile gets no ref line",
			driftProfile(func(p *Profile) { p.Ref = "0123456789ab"; p.RefType = "commit" }),
			mkFacts(withRemote("origin", origin), detached()),
			nil},
		{"commit profile on a branch gets the neutral line only",
			driftProfile(func(p *Profile) { p.Ref = "0123456789ab"; p.RefType = "commit" }),
			mkFacts(withRemote("origin", origin), withHead("hotfix")),
			[]wantCheck{{"ok", "p72: on hotfix (local branch; profile ref 0123456789ab)", ""}}},
		{"empty ref gets no ref line and no HEAD line",
			driftProfile(func(p *Profile) { p.Ref = ""; p.RefType = "" }),
			mkFacts(withRemote("origin", origin), withHead("main")),
			nil},

		{"no remote in the checkout, profile has one",
			driftProfile(nil), mkFacts(withHead("release/7.2")),
			[]wantCheck{{"warn", "p72: checkout has no remote, profile has " + origin, "git -C ~/work/p72 remote add origin " + origin}}},
		{"remote URL changed shows origin's URL (D-16)",
			driftProfile(nil), mkFacts(withRemote("origin", "https://example.com/other/prod.git"), withHead("release/7.2"), withRefs("refs/remotes/origin/release/7.2")),
			[]wantCheck{{"warn", "p72: remote URL changed: profile " + origin + ", checkout https://example.com/other/prod.git",
				"repo edit p72 --remote https://example.com/other/prod.git"}}},
		{"remote URL changed falls back to the first remote",
			driftProfile(nil), mkFacts(withRemote("mirror", "https://m/x.git"), withRemote("fork", "https://f/x.git"), withHead("release/7.2"), withRefs("refs/remotes/origin/release/7.2")),
			[]wantCheck{{"warn", "p72: remote URL changed: profile " + origin + ", checkout https://m/x.git", "repo edit p72 --remote https://m/x.git"}}},
		{"https against ssh counts as changed",
			driftProfile(func(p *Profile) { p.Remote = "https://example.com/team/prod.git" }),
			mkFacts(withRemote("origin", origin), withHead("release/7.2"), withRefs("refs/remotes/origin/release/7.2")),
			[]wantCheck{{"warn", "p72: remote URL changed: profile https://example.com/team/prod.git, checkout " + origin, "repo edit p72 --remote " + origin}}},
		{"same URL after normalisation is no change",
			driftProfile(func(p *Profile) { p.Remote = "https://h/a/b.git" }),
			mkFacts(withRemote("origin", "https://h/a/b/"), withHead("release/7.2"), withRefs("refs/remotes/origin/release/7.2")),
			nil},
		{"a matching remote called upstream is the one the ref check uses",
			driftProfile(nil),
			mkFacts(withRemote("origin", "git@example.com:me/fork.git"), withRemote("upstream", origin), withHead("release/7.2"), withRefs("refs/remotes/upstream/release/7.2")),
			nil},
		{"a ref missing on upstream is named against upstream",
			driftProfile(nil),
			mkFacts(withRemote("origin", "git@example.com:me/fork.git"), withRemote("upstream", origin), withHead("release/7.2"), withRefs("refs/remotes/origin/release/7.2")),
			[]wantCheck{{"warn", "p72: release/7.2 is not on upstream (no refs/remotes/upstream/release/7.2; deleted upstream, or a local branch only?)",
				"repo edit p72 --ref <branch or tag>" + online}}},
		{"a password in either URL is redacted in message and fix",
			driftProfile(func(p *Profile) { p.Remote = "https://bob:s3cr3tpass@example.com/team/prod.git" }),
			mkFacts(withRemote("origin", "https://tok3n@example.com/other.git"), withHead("release/7.2"), withRefs("refs/remotes/origin/release/7.2")),
			[]wantCheck{{"warn", "p72: remote URL changed: profile https://bob:***@example.com/team/prod.git, checkout https://***@example.com/other.git",
				"repo edit p72 --remote https://***@example.com/other.git"}}},
		{"no remote in the checkout, profile has a password remote",
			driftProfile(func(p *Profile) { p.Remote = "https://bob:s3cr3tpass@example.com/x.git" }), mkFacts(withHead("release/7.2")),
			[]wantCheck{{"warn", "p72: checkout has no remote, profile has https://bob:***@example.com/x.git",
				"git -C ~/work/p72 remote add origin https://bob:***@example.com/x.git"}}},

		{"no-remote profile whose checkout gained a remote (D-04)",
			driftProfile(func(p *Profile) { p.Remote = ""; p.Ref = "main" }), mkFacts(withRemote("origin", origin), withHead("main")),
			[]wantCheck{{"warn", "p72: checkout has remote " + origin + ", profile has none", "repo edit p72 --remote " + origin}}},
		{"no-remote profile picks origin before the other remotes",
			driftProfile(func(p *Profile) { p.Remote = ""; p.Ref = "main" }),
			mkFacts(withRemote("fork", "https://f/x.git"), withRemote("origin", origin), withHead("main")),
			[]wantCheck{{"warn", "p72: checkout has remote " + origin + ", profile has none", "repo edit p72 --remote " + origin}}},
		{"no-remote profile without a remote is quiet",
			driftProfile(func(p *Profile) { p.Remote = ""; p.Ref = "main" }), mkFacts(withHead("main")),
			nil},
		{"no-remote profile gets no ref or URL line",
			driftProfile(func(p *Profile) { p.Remote = ""; p.Ref = "gone-branch" }), mkFacts(withHead("main")),
			[]wantCheck{{"ok", "p72: on main (local branch; profile ref gone-branch)", ""}}},

		{"a local work branch is neutral (D-19)",
			driftProfile(nil), mkFacts(withRemote("origin", origin), withHead("feature-x"), withRefs("refs/remotes/origin/release/7.2")),
			[]wantCheck{{"ok", "p72: on feature-x (local branch; profile ref release/7.2)", ""}}},
		{"a remote-tracking work branch is neutral (D-19)",
			driftProfile(nil), mkFacts(withRemote("origin", origin), withHead("feature-x"), withRefs("refs/remotes/origin/release/7.2", "refs/remotes/origin/feature-x")),
			[]wantCheck{{"ok", "p72: on feature-x (remote-tracking: origin/feature-x; profile ref release/7.2)", ""}}},
		{"detached HEAD on a branch profile is neutral",
			driftProfile(nil), mkFacts(withRemote("origin", origin), detached(), withRefs("refs/remotes/origin/release/7.2")),
			[]wantCheck{{"ok", "p72: detached HEAD (profile ref release/7.2)", ""}}},
		{"detached HEAD on a tag profile is quiet",
			driftProfile(func(p *Profile) { p.Ref = "v7.2.1"; p.RefType = "tag" }), mkFacts(withRemote("origin", origin), detached(), withRefs("refs/tags/v7.2.1")),
			nil},
		{"a tag profile checked out on a branch is neutral",
			driftProfile(func(p *Profile) { p.Ref = "v7.2.1"; p.RefType = "tag" }), mkFacts(withRemote("origin", origin), withHead("work"), withRefs("refs/tags/v7.2.1")),
			[]wantCheck{{"ok", "p72: on work (local branch; profile ref v7.2.1)", ""}}},
		{"drift and a work branch are both said",
			driftProfile(nil), mkFacts(withRemote("origin", origin), withHead("feature-x")),
			[]wantCheck{
				{"warn", "p72: release/7.2 is not on origin (no refs/remotes/origin/release/7.2; deleted upstream, or a local branch only?)", "repo edit p72 --ref <branch or tag>" + online},
				{"ok", "p72: on feature-x (local branch; profile ref release/7.2)", ""},
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := driftChecks(tc.p, driftHome, tc.f)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d checks %+v, want %d %+v", len(got), got, len(tc.want), tc.want)
			}
			for i, w := range tc.want {
				if got[i].Status != w.status || got[i].Message != w.msg || got[i].Fix != w.fix {
					t.Errorf("check %d = %+v\nwant %+v", i, got[i], w)
				}
			}
			assertDriftInvariants(t, got)
		})
	}
}

// assertDriftInvariants: drift is a warning or a neutral line, every warning has
// a fix, no neutral line has one, and no secret is ever printed (D-18, T-03.1-15).
func assertDriftInvariants(t *testing.T, cs []protocol.DoctorCheck) {
	t.Helper()
	for _, c := range cs {
		switch c.Status {
		case "warn":
			if c.Fix == "" {
				t.Errorf("warning without a fix: %+v", c)
			}
		case "ok":
			if c.Fix != "" {
				t.Errorf("neutral line with a fix: %+v", c)
			}
		default:
			t.Errorf("status %q is neither ok nor warn: %+v", c.Status, c)
		}
		for _, secret := range []string{"s3cr3tpass", "tok3n"} {
			if strings.Contains(c.Message+c.Fix, secret) {
				t.Errorf("a secret is in the answer: %+v", c)
			}
		}
	}
}

// TestDriftNeverErrors (D-18): drift.go has no way to produce an error status, so
// drift alone exits 1, never 3.
func TestDriftNeverErrors(t *testing.T) {
	src, err := os.ReadFile("drift.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), `"error"`) {
		t.Error(`drift.go mentions the "error" status`)
	}
}

// TestDriftGitVerbs (T-03.1-14): only the three read-only plumbing verbs ever run
// in a checkout; none reads the index or starts a hook.
func TestDriftGitVerbs(t *testing.T) {
	src, err := os.ReadFile("drift.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"status", "diff", "describe", "fetch", "log", "rev-list", "checkout", "clone", "pull"} {
		if strings.Contains(string(src), `"`+verb+`"`) {
			t.Errorf("drift.go runs git %s", verb)
		}
	}
	for _, verb := range []string{"config", "symbolic-ref", "for-each-ref"} {
		if !strings.Contains(string(src), `"`+verb+`"`) {
			t.Errorf("drift.go no longer runs git %s", verb)
		}
	}
}

// TestParseRemoteURLs: the shape of `git config --get-regexp` output, including a
// dotted remote name and a remote with two urls.
func TestParseRemoteURLs(t *testing.T) {
	out := "remote.origin.url git@h:a/b.git\nremote.my.fork.url https://f/x.git\nremote.origin.url https://second/x\nremote.broken\nfoo.bar.url x"
	remotes, order := parseRemoteURLs(out)
	if got := strings.Join(order, ","); got != "origin,my.fork" {
		t.Errorf("order = %q", got)
	}
	if remotes["origin"] != "git@h:a/b.git" || remotes["my.fork"] != "https://f/x.git" {
		t.Errorf("remotes = %v", remotes)
	}
	if r, o := parseRemoteURLs(""); len(r) != 0 || len(o) != 0 {
		t.Errorf("empty output gave %v %v", r, o)
	}
}
