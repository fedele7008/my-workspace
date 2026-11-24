package repoaddon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func prof(alias, project, version, dir string) Profile {
	return Profile{Alias: alias, Parent: "~/work", Dir: dir, Project: project, Version: version, Remote: "r", Ref: "main"}
}

func names(ps []Profile) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name())
	}
	return out
}

func TestTierPrecedence(t *testing.T) {
	t.Run("tier 1 beats tier 4", func(t *testing.T) {
		// Alias "prod" on A (project other); project "prod" has one version on B.
		a := prof("prod", "other", "1.0", "a-dir")
		b := prof("b", "prod", "7.2", "b-dir")
		res, err := Resolve([]Profile{b, a}, []string{"prod"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Kind != KindOne || res.Profile.Dir != "a-dir" || res.Tier != 1 {
			t.Errorf("got kind=%d dir=%q tier=%d, want KindOne a-dir tier 1", res.Kind, res.Profile.Dir, res.Tier)
		}
		if res.Fuzzy {
			t.Error("an exact-tier hit must not be Fuzzy")
		}
	})

	t.Run("tier 2 beats tier 3", func(t *testing.T) {
		a := prof("a", "x", "1", "prod-7.10")
		b := prof("b", "prod", "7.10", "b-dir")
		res, _ := Resolve([]Profile{b, a}, []string{"prod-7.10"})
		if res.Kind != KindOne || res.Profile.Dir != "prod-7.10" || res.Tier != 2 {
			t.Errorf("got kind=%d dir=%q tier=%d, want KindOne prod-7.10 tier 2", res.Kind, res.Profile.Dir, res.Tier)
		}
	})

	t.Run("tier 1 and 2 compare bytes exactly", func(t *testing.T) {
		res, _ := Resolve([]Profile{prof("P72", "prod", "7.2", "prod-7.2")}, []string{"p72"})
		if res.Tier == 1 || res.Tier == 2 {
			t.Errorf("alias match was case-insensitive: tier %d", res.Tier)
		}
	})

	t.Run("tier 4: project with exactly one version", func(t *testing.T) {
		res, _ := Resolve([]Profile{prof("", "solo", "1.0", "solo-x"), prof("p72", "prod", "7.2", "prod-7.2")}, []string{"solo"})
		if res.Kind != KindOne || res.Tier != 4 || res.Profile.Dir != "solo-x" {
			t.Errorf("got kind=%d tier=%d dir=%q, want KindOne tier 4 solo-x", res.Kind, res.Tier, res.Profile.Dir)
		}
	})

	t.Run("a project with two versions has no tier-4 hit and is ambiguous at tier 5", func(t *testing.T) {
		ps := []Profile{prof("p72", "prod", "7.2", "prod-7.2"), prof("p710", "prod", "7.10", "p710")}
		res, _ := Resolve(ps, []string{"prod"})
		if res.Kind != KindMany || res.Tier != 5 || len(res.Candidates) != 2 {
			t.Errorf("got kind=%d tier=%d candidates=%v, want KindMany tier 5 with 2", res.Kind, res.Tier, names(res.Candidates))
		}
	})

	t.Run("two clones of one project and version are ambiguous at tier 4", func(t *testing.T) {
		ps := []Profile{prof("", "twin", "1.0", "twin-a"), prof("", "twin", "1.0", "twin-b")}
		res, _ := Resolve(ps, []string{"twin"})
		if res.Kind != KindMany || res.Tier != 4 || len(res.Candidates) != 2 {
			t.Errorf("got kind=%d tier=%d candidates=%v, want KindMany tier 4 with 2", res.Kind, res.Tier, names(res.Candidates))
		}
	})

	t.Run("a tier with no hit falls through", func(t *testing.T) {
		res, _ := Resolve([]Profile{prof("p72", "prod", "7.2", "other-dir")}, []string{"prod-7.2"})
		if res.Kind != KindOne || res.Tier != 3 {
			t.Errorf("got kind=%d tier=%d, want KindOne tier 3", res.Kind, res.Tier)
		}
	})
}

func TestTokenForms(t *testing.T) {
	ps := []Profile{
		prof("a", "prod", "7.2", "dir-a"),
		prof("b", "prod", "7.10", "dir-b"),
		prof("c", "other", "7.10", "dir-c"),
	}
	for _, token := range []string{"prod-7.10", "PROD_7.10", "prod7.10", "Prod-7.10"} {
		t.Run(token, func(t *testing.T) {
			res, _ := Resolve(ps, []string{token})
			if res.Kind != KindOne || res.Tier != 3 || res.Profile.Alias != "b" {
				t.Errorf("got kind=%d tier=%d alias=%q, want KindOne tier 3 b", res.Kind, res.Tier, res.Profile.Alias)
			}
		})
	}
	t.Run("two arguments are project and version", func(t *testing.T) {
		res, _ := Resolve(ps, []string{"prod", "7.10"})
		if res.Kind != KindOne || res.Tier != 3 || res.Profile.Alias != "b" {
			t.Errorf("got kind=%d tier=%d alias=%q, want KindOne tier 3 b", res.Kind, res.Tier, res.Profile.Alias)
		}
	})
	t.Run("no project+version hit falls to tier 5", func(t *testing.T) {
		res, _ := Resolve(ps, []string{"prod", "9.9"})
		if res.Kind != KindNone {
			t.Errorf("got kind=%d, want KindNone (no fuzzy match for 'prod 9.9')", res.Kind)
		}
		res, _ = Resolve(ps, []string{"prod", "7"})
		if res.Tier != 5 || res.Kind != KindMany {
			t.Errorf("prod 7: got kind=%d tier=%d, want KindMany tier 5", res.Kind, res.Tier)
		}
		if res.Query != "prod 7" {
			t.Errorf("Query = %q, want %q", res.Query, "prod 7")
		}
	})
	t.Run("two arguments are never a subpath", func(t *testing.T) {
		res, _ := Resolve(ps, []string{"a", "src"})
		if res.Subpath != "" {
			t.Errorf("Subpath = %q, want empty", res.Subpath)
		}
	})
}

func TestFuzzyUnique(t *testing.T) {
	ps := []Profile{prof("", "prod", "7.10", "p710"), prof("", "prod", "7.2", "prod-7.2")}
	res, _ := Resolve(ps, []string{"pr710"})
	if res.Kind != KindOne || !res.Fuzzy || res.Profile.Version != "7.10" {
		t.Errorf("pr710: got kind=%d fuzzy=%v version=%q, want KindOne fuzzy 7.10", res.Kind, res.Fuzzy, res.Profile.Version)
	}
	res, _ = Resolve(ps, []string{"p7"})
	if res.Kind != KindMany || len(res.Candidates) != 2 {
		t.Errorf("p7: got kind=%d candidates=%v, want KindMany with 2", res.Kind, names(res.Candidates))
	}
	res, _ = Resolve(ps, []string{"zzz"})
	if res.Kind != KindNone {
		t.Errorf("zzz: got kind=%d, want KindNone", res.Kind)
	}
}

func TestSubpath(t *testing.T) {
	ps := []Profile{prof("p72", "prod", "7.2", "prod-7.2")}
	tests := []struct{ arg, want string }{
		{"p72/src", "src"},
		{"p72/src/server", "src/server"},
		{"p72/", ""},
		{"p72", ""},
		{"p72/../..", "../.."},
		{"p72/a/../b", "b"},
	}
	for _, tc := range tests {
		res, err := Resolve(ps, []string{tc.arg})
		if err != nil || res.Kind != KindOne {
			t.Fatalf("%s: kind=%d err=%v, want KindOne", tc.arg, res.Kind, err)
		}
		if res.Subpath != tc.want {
			t.Errorf("%s: Subpath = %q, want %q", tc.arg, res.Subpath, tc.want)
		}
	}

	t.Run("containment is checked by the jump", func(t *testing.T) {
		home := t.TempDir()
		repo := filepath.Join(home, "work", "prod-7.2")
		for _, d := range []string{"src/server", "real"} {
			if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// A symlinked directory inside the repo works: containment is lexical.
		if err := os.Symlink(filepath.Join(repo, "real"), filepath.Join(repo, "link")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "file"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		a := &App{Home: home, Stderr: &stderr}
		p := prof("p72", "prod", "7.2", "prod-7.2")

		for _, tc := range []struct {
			sub      string
			wantDir  string // relative to repo; "" with wantErr
			wantErr  string
			wantWarn string // a fallback: exit 0, this text on stderr
		}{
			{sub: "", wantDir: "."},
			{sub: "src/server", wantDir: "src/server"},
			{sub: "link", wantDir: "link"},
			{sub: "../..", wantErr: `subpath "../.." escapes p72`},
			{sub: "..", wantErr: `subpath ".." escapes p72`},
			{sub: "nothere", wantDir: ".", wantWarn: `no "nothere" in p72; stopped at the project root`},
			{sub: "src/nope", wantDir: "src", wantWarn: `no "nope" in src; stopped at src`},
			{sub: "src/nope/deeper", wantDir: "src", wantWarn: `no "nope" in src; stopped at src`},
			{sub: "src/server/nope", wantDir: "src/server", wantWarn: `no "nope" in src/server; stopped at src/server`},
			{sub: "file", wantDir: ".", wantWarn: `no "file" in p72`},
		} {
			stderr.Reset()
			got, code := a.target(p, tc.sub)
			if tc.wantErr == "" {
				if code != 0 || got != filepath.Join(repo, tc.wantDir) {
					t.Errorf("sub %q: got (%q, %d), want (%q, 0); stderr %q", tc.sub, got, code, filepath.Join(repo, tc.wantDir), stderr.String())
				}
				if tc.wantWarn == "" && stderr.Len() != 0 {
					t.Errorf("sub %q: unexpected stderr %q", tc.sub, stderr.String())
				}
				if tc.wantWarn != "" && !strings.Contains(stderr.String(), "repo: warning: "+tc.wantWarn) {
					t.Errorf("sub %q: stderr %q, want the warning %q", tc.sub, stderr.String(), tc.wantWarn)
				}
				continue
			}
			if code != 1 || got != "" || !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("sub %q: got (%q, %d) stderr %q, want exit 1 and %q", tc.sub, got, code, stderr.String(), tc.wantErr)
			}
		}

		t.Run("missing checkout without a remote (D-01)", func(t *testing.T) {
			stderr.Reset()
			gone := prof("gone", "x", "1", "gone-dir")
			gone.Remote = ""
			if _, code := a.target(gone, ""); code != 1 {
				t.Fatalf("code = %d, want 1", code)
			}
			out := stderr.String()
			if !strings.Contains(out, "no remote to re-clone from") || !strings.Contains(out, "repo rm gone") || strings.Contains(out, "repo clone") {
				t.Errorf("stderr = %q, want the no-remote message and repo rm only", out)
			}
		})

		t.Run("missing checkout (D-09)", func(t *testing.T) {
			stderr.Reset()
			gone := prof("gone", "x", "1", "gone-dir")
			if _, code := a.target(gone, "src"); code != 1 || !strings.Contains(stderr.String(), "profile gone: ~/work/gone-dir missing") {
				t.Errorf("code=%d stderr=%q", code, stderr.String())
			}
		})

		t.Run("missing checkout never prints a remote's password", func(t *testing.T) {
			stderr.Reset()
			gone := prof("gone", "x", "1", "gone-dir")
			gone.Remote = "https://alice:hunter2@example.com/team/gone.git"
			if _, code := a.target(gone, ""); code != 1 {
				t.Fatalf("code = %d, want 1", code)
			}
			out := stderr.String()
			if strings.Contains(out, "hunter2") {
				t.Errorf("the password reached stderr:\n%s", out)
			}
			if !strings.Contains(out, "https://alice:***@example.com/team/gone.git") {
				t.Errorf("the redacted remote is missing:\n%s", out)
			}
		})
	})
}

func TestEmptyAndUsage(t *testing.T) {
	ps := []Profile{prof("a", "p", "1", "d")}
	for _, args := range [][]string{nil, {}, {""}, {"  "}} {
		res, err := Resolve(ps, args)
		if err != nil || res.Kind != KindAll || res.Query != "" || len(res.Candidates) != 1 {
			t.Errorf("Resolve(%q) = kind %d, %v, candidates %d; want KindAll", args, res.Kind, err, len(res.Candidates))
		}
	}
	for _, args := range [][]string{{"a", "b", "c"}, {"-x"}, {"a", "-b"}, {"--help"}} {
		if _, err := Resolve(ps, args); err == nil {
			t.Errorf("Resolve(%q): want a usage error", args)
		}
	}
	if res, _ := Resolve(ps, []string{"/abs"}); res.Kind != KindNone {
		t.Errorf("leading slash: kind=%d, want KindNone", res.Kind)
	}
}

func TestNoDirNameParsing(t *testing.T) {
	// D-05: dir prod-7.2 but project other: `prod 7.2` must not find it.
	ps := []Profile{prof("", "other", "3", "prod-7.2")}
	res, _ := Resolve(ps, []string{"prod", "7.2"})
	if res.Kind == KindOne && res.Tier == 3 {
		t.Fatalf("tier 3 matched through the directory name: %+v", res)
	}
	res, _ = Resolve(ps, []string{"prod-7.2"})
	if res.Kind != KindOne || res.Tier != 2 {
		t.Errorf("exact dir name should still hit tier 2, got kind=%d tier=%d", res.Kind, res.Tier)
	}
}

// jumpEnv writes a repo.yaml with one profile per dir (alias, dir and version all
// the dir name, project "proj"), creates the directories under a temp HOME and
// returns the add-on context, the home and the directive file path.
func jumpEnv(t *testing.T, dirs ...string) (ctx addonsdk.Context, home, dfile string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	var yaml strings.Builder
	yaml.WriteString("schema: 1\nprofiles:\n")
	for _, d := range dirs {
		yaml.WriteString("  - alias: " + d + "\n    parent: ~/work\n    dir: " + d + "\n    project: proj\n    version: \"" + d + "\"\n    remote: r\n    ref: main\n")
		if err := os.MkdirAll(filepath.Join(home, "work", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(t.TempDir(), "repo.yaml")
	if err := os.WriteFile(cfg, []byte(yaml.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	dfile = filepath.Join(t.TempDir(), "directives")
	ctx = addonsdk.Context{Addon: "repo", AddonConfig: cfg, Directives: dfile, StateDir: t.TempDir()}
	return ctx, home, dfile
}

func TestJumpRecordsAndWarns(t *testing.T) {
	ctx, home, dfile := jumpEnv(t, "one", "two")
	var out, errb bytes.Buffer

	if code := run(ctx, "jump", []string{"one"}, &out, &errb); code != 0 {
		t.Fatalf("jump rc = %d, stderr %q", code, errb.String())
	}
	if data, _ := os.ReadFile(dfile); !strings.Contains(string(data), filepath.Join(home, "work", "one")) {
		t.Errorf("directive file = %q, want a cd to one", data)
	}
	rec, err := LoadRecent(ctx.StateDir)
	if err != nil || len(rec.LastUsed) != 1 {
		t.Fatalf("recent after jump = %+v, %v", rec, err)
	}
	if _, ok := rec.LastUsed[filepath.Join(home, "work", "one")]; !ok {
		t.Errorf("recent keys = %v, want the absolute path of one", rec.LastUsed)
	}
	if strings.Contains(errb.String(), "warning") {
		t.Errorf("unexpected warning: %q", errb.String())
	}

	// D-11: an exact jump says where it went.
	if want := "→ one (~/work/one)"; !strings.Contains(errb.String(), want) {
		t.Errorf("stderr = %q, want %q", errb.String(), want)
	}

	// D-11: a sub-folder jump shows the folder entered, not the repository root.
	if err := os.MkdirAll(filepath.Join(home, "work", "one", "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if code := run(ctx, "jump", []string{"one/src"}, &out, &errb); code != 0 {
		t.Fatalf("sub-folder jump rc = %d, stderr %q", code, errb.String())
	}
	if want := "→ one (~/work/one/src)"; !strings.Contains(errb.String(), want) {
		t.Errorf("stderr = %q, want %q", errb.String(), want)
	}

	// D-12: quiet_jump drops the line but not the fallback warning.
	quiet := ctx
	quiet.Settings = json.RawMessage(`{"quiet_jump": true}`)
	errb.Reset()
	if code := run(quiet, "jump", []string{"one/src/nope"}, &out, &errb); code != 0 {
		t.Fatalf("quiet jump rc = %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String(), "→") {
		t.Errorf("quiet_jump still printed the line: %q", errb.String())
	}
	if !strings.Contains(errb.String(), `repo: warning: no "nope" in src; stopped at src`) {
		t.Errorf("quiet_jump dropped the fallback warning: %q", errb.String())
	}

	// A non-boolean quiet_jump warns naming the key and keeps the line on.
	bad := ctx
	bad.Settings = json.RawMessage(`{"quiet_jump": "yes"}`)
	errb.Reset()
	if code := run(bad, "jump", []string{"one"}, &out, &errb); code != 0 {
		t.Fatalf("bad quiet_jump rc = %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "repo: addons.repo.settings.quiet_jump: wrong type") || !strings.Contains(errb.String(), "→ one") {
		t.Errorf("stderr = %q, want the key warning and the line", errb.String())
	}

	// A corrupt recent.json warns, the jump still succeeds and the file is rewritten.
	if err := os.WriteFile(filepath.Join(ctx.StateDir, "repo", "recent.json"), []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if code := run(ctx, "jump", []string{"two"}, &out, &errb); code != 0 {
		t.Fatalf("jump with corrupt state rc = %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "repo: warning: recent.json unreadable, ignoring it") {
		t.Errorf("stderr = %q, want the unreadable warning", errb.String())
	}
	if rec, err := LoadRecent(ctx.StateDir); err != nil || len(rec.LastUsed) != 1 {
		t.Errorf("recent after rewrite = %+v, %v; want one valid entry", rec, err)
	}
}

// fakeCore writes a stand-in for `my-workspace pick` that saves the request it
// reads on stdin to the returned file and answers by FAKE_MODE: "cancel" exits
// 130, "notty" exits protocol.PickExitNoTTY, anything else prints {"id": $FAKE_ID}.
func fakeCore(t *testing.T) (core, reqFile string) {
	t.Helper()
	dir := t.TempDir()
	core = filepath.Join(dir, "core")
	reqFile = filepath.Join(dir, "request.json")
	script := "#!/bin/sh\ncat > '" + reqFile + "'\ncase \"$FAKE_MODE\" in\n cancel) exit 130;;\n notty) exit 75;;\nesac\nprintf '{\"id\":\"%s\"}' \"$FAKE_ID\"\n"
	if err := os.WriteFile(core, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return core, reqFile
}

// TestJumpAsksCoreToPick (D-07, D-13, D-14): an ambiguous target is never listed
// by the add-on; it goes to the core picker pre-filtered with the query. A
// cancelled pick exits 130 and a terminal-less one exits protocol.PickExitNoTTY, both without a
// directive; a chosen profile is jumped to, with the subpath given alongside the
// target applied after the choice and refused when it escapes.
func TestJumpAsksCoreToPick(t *testing.T) {
	setup := func(t *testing.T) (ctx addonsdk.Context, home, dfile, reqFile string) {
		ctx, home, dfile = jumpEnv(t, "aa", "ab")
		if err := os.MkdirAll(filepath.Join(home, "work", "aa", "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(home, "work", "ab")); err != nil {
			t.Fatal(err)
		}
		ctx.Core, reqFile = fakeCore(t)
		return ctx, home, dfile, reqFile
	}
	directive := func(dfile string) string {
		data, _ := os.ReadFile(dfile)
		return string(data)
	}

	t.Run("the request carries the query, the candidates and the missing mark", func(t *testing.T) {
		ctx, home, dfile, reqFile := setup(t)
		t.Setenv("FAKE_MODE", "notty")
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{"a"}, &out, &errb); code != protocol.PickExitNoTTY {
			t.Fatalf("no terminal rc = %d, want %d", code, protocol.PickExitNoTTY)
		}
		var req protocol.PickRequest
		data, err := os.ReadFile(reqFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &req); err != nil {
			t.Fatalf("request %q: %v", data, err)
		}
		if req.Query != "a" {
			t.Errorf("Query = %q, want the user's query %q", req.Query, "a")
		}
		if len(req.Items) != 2 {
			t.Fatalf("items = %+v, want both candidates", req.Items)
		}
		missing := 0
		for _, it := range req.Items {
			if it.Mark == "✗" && it.Dim && it.ID == filepath.Join(home, "work", "ab") {
				missing++
			}
		}
		if missing != 1 {
			t.Errorf("want exactly the missing checkout marked and dimmed: %+v", req.Items)
		}
		if errb.Len() != 0 {
			t.Errorf("the add-on printed its own listing:\n%s", errb.String())
		}
		if got := directive(dfile); got != "" {
			t.Errorf("a pick without a terminal wrote a directive: %q", got)
		}
		if out.Len() != 0 {
			t.Errorf("stdout = %q, want empty", out.String())
		}
	})

	t.Run("cancel exits 130 without a directive", func(t *testing.T) {
		ctx, _, dfile, _ := setup(t)
		t.Setenv("FAKE_MODE", "cancel")
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{"a"}, &out, &errb); code != 130 {
			t.Fatalf("cancel rc = %d, want 130", code)
		}
		if got := directive(dfile); got != "" {
			t.Errorf("cancel wrote a directive: %q", got)
		}
	})

	t.Run("a chosen profile is jumped to, subpath after the choice", func(t *testing.T) {
		ctx, home, dfile, _ := setup(t)
		t.Setenv("FAKE_ID", filepath.Join(home, "work", "aa"))
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{"a/src"}, &out, &errb); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		if got := directive(dfile); !strings.Contains(got, filepath.Join(home, "work", "aa", "src")) {
			t.Errorf("directive %q, want a cd into aa/src", got)
		}
	})

	t.Run("a subpath that escapes after the choice is refused", func(t *testing.T) {
		ctx, home, dfile, _ := setup(t)
		t.Setenv("FAKE_ID", filepath.Join(home, "work", "aa"))
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{"a/../.."}, &out, &errb); code != 1 {
			t.Fatalf("rc = %d, want 1", code)
		}
		if !strings.Contains(errb.String(), "escapes") {
			t.Errorf("stderr %q, want the escape refusal", errb.String())
		}
		if got := directive(dfile); got != "" {
			t.Errorf("an escaping subpath wrote a directive: %q", got)
		}
	})

	t.Run("a chosen missing checkout is refused", func(t *testing.T) {
		ctx, home, dfile, _ := setup(t)
		t.Setenv("FAKE_ID", filepath.Join(home, "work", "ab"))
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{"a"}, &out, &errb); code != 1 {
			t.Fatalf("rc = %d, want 1", code)
		}
		if got := directive(dfile); got != "" {
			t.Errorf("a missing checkout wrote a directive: %q", got)
		}
	})
}

func TestJumpNoProfiles(t *testing.T) {
	ctx, _, _ := jumpEnv(t)
	for _, args := range [][]string{{"x"}, {""}, nil} {
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", args, &out, &errb); code != 1 {
			t.Errorf("args %q: rc = %d, want 1", args, code)
		}
		// A bare Context has no names and no manifest defaults, so the command
		// id is the name; through the core it reads rj (names_run.txtar).
		if !strings.Contains(errb.String(), "jump: no repo profiles yet; add one with: repo add, repo clone or repo scan") {
			t.Errorf("args %q: stderr = %q", args, errb.String())
		}
	}
}

// TestPickerQueryMatchesEveryCandidate pins the invariant the picker and the
// no-TTY listing rely on: the pre-fill query of a KindMany resolution must match
// every candidate in the shared haystack, whatever tier decided (CR-01).
func TestPickerQueryMatchesEveryCandidate(t *testing.T) {
	ps := []Profile{
		prof("", "prod", "7.2", "main"),
		prof("", "prod", "7.2", "hotfix"),
		prof("", "twin", "1.0", "twin-a"),
		prof("", "twin", "1.0", "twin-b"),
	}
	cases := [][]string{
		{"prod-7.2"}, {"prod_7.2"}, {"prod7.2"}, {"PROD-7.2"}, {"prod", "7.2"},
		{"twin"}, {"twin-a/sub"},
	}
	for _, args := range cases {
		res, err := Resolve(ps, args)
		if err != nil {
			t.Fatal(err)
		}
		if res.Kind != KindMany {
			continue
		}
		hays := make([]string, len(res.Candidates))
		for i, c := range res.Candidates {
			hays[i] = matcher.Join(Haystack(c))
		}
		if got := matcher.Find(res.Query, hays); len(got) != len(hays) {
			t.Errorf("%v: query %q matches %d of %d candidates (tier %d)", args, res.Query, len(got), len(hays), res.Tier)
		}
	}
	res, _ := Resolve(ps, []string{"prod-7.2"})
	if res.Kind != KindMany || res.Tier != 3 {
		t.Fatalf("setup: prod-7.2 resolved to kind=%d tier=%d, want KindMany tier 3", res.Kind, res.Tier)
	}
}

// renamedJumpCtx is ctx with the user's names (rp for the repo command, go2 for
// the jump command) as the core hands them to an add-on.
func renamedJumpCtx(t *testing.T, ctx addonsdk.Context) addonsdk.Context {
	t.Helper()
	t.Setenv("MW_COMMAND_NAMES", `{"repo":"rp","jump":"go2"}`)
	out := addonsdk.FromEnv()
	out.Addon, out.AddonConfig, out.Directives, out.StateDir, out.Core = ctx.Addon, ctx.AddonConfig, ctx.Directives, ctx.StateDir, ctx.Core
	return out
}

// TestJumpHelpAndUsageErrors pins D-01 and D-02 for the jump function: help three
// ways on stdout (exit 0), a mistake as three lines on stderr (exit 2), in the
// user's name for the jump command.
func TestJumpHelpAndUsageErrors(t *testing.T) {
	ctx, _, _ := jumpEnv(t, "one")
	ctx = renamedJumpCtx(t, ctx)
	for _, arg := range []string{"-h", "--help", "help"} {
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{arg}, &out, &errb); code != 0 {
			t.Fatalf("go2 %s rc = %d, stderr %q", arg, code, errb.String())
		}
		for _, want := range []string{"usage: go2 ", "examples:", "go2 p72/src/main", "go2 prod 7.2"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("go2 %s: stdout lacks %q:\n%s", arg, want, out.String())
			}
		}
		if errb.Len() != 0 {
			t.Errorf("go2 %s wrote stderr: %q", arg, errb.String())
		}
	}
	for _, args := range [][]string{{"--nope"}, {"a", "b", "c"}} {
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", args, &out, &errb); code != 2 {
			t.Errorf("go2 %v rc = %d, want 2", args, code)
		}
		lines := strings.Split(strings.TrimRight(errb.String(), "\n"), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "go2: ") || !strings.HasPrefix(lines[1], "usage: go2 ") || lines[2] != "run 'go2 -h' for help" {
			t.Errorf("go2 %v: not the three D-02 lines:\n%s", args, errb.String())
		}
		if out.Len() != 0 {
			t.Errorf("go2 %v wrote stdout: %q", args, out.String())
		}
	}
	// Through the repo command the overview answers -h, with every name the user chose.
	var out, errb bytes.Buffer
	if code := run(ctx, "repo", []string{"-h"}, &out, &errb); code != 0 || errb.Len() != 0 {
		t.Fatalf("rp -h rc = %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"usage: rp <sub-command> [args]", "rp add ", "rp clone ", "rp ls ", "(also: list)", "rp mv ", "(also: move)", "rp rm ", "(also: remove)", "rp relocate ", "rp scan ", "rp <alias>", "go2 <alias>", "run 'rp <sub-command> -h' for its options"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("rp -h: stdout lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "repo add") || strings.Contains(out.String(), "rj ") {
		t.Errorf("rp -h names a default command:\n%s", out.String())
	}
}

// TestJumpMessagesUseNames pins D-04 for jump: the no-profiles message, the
// no-match hint, the missing-checkout hints and the picker title name the user's
// commands.
func TestJumpMessagesUseNames(t *testing.T) {
	ctx, home, _ := jumpEnv(t, "one", "two")
	ctx = renamedJumpCtx(t, ctx)
	if err := os.RemoveAll(filepath.Join(home, "work", "two")); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run(ctx, "jump", []string{"two"}, &out, &errb); code != 1 {
		t.Fatalf("go2 two rc = %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"remove it with: rp rm two", "re-clone with: rp clone r main"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("a missing checkout: stderr lacks %q:\n%s", want, errb.String())
		}
	}
	errb.Reset()
	if code := run(ctx, "jump", []string{"zzzz"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), `go2: no profile matches "zzzz"; see: rp ls`) {
		t.Errorf("no match: rc %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String(), "repo") || strings.Contains(errb.String(), "rj") {
		t.Errorf("a message names a default command: %q", errb.String())
	}

	// The picker the core draws is titled with the name the user typed.
	for _, tc := range []struct{ id, want string }{{"jump", "go2: choose a repo"}, {"repo", "rp: choose a repo"}} {
		core, req := fakeCore(t)
		ctx.Core = core
		t.Setenv("FAKE_MODE", "notty")
		out.Reset()
		errb.Reset()
		if code := run(ctx, tc.id, []string{"o"}, &out, &errb); code != 75 {
			t.Fatalf("%s: rc = %d, stderr %q", tc.id, code, errb.String())
		}
		var pr protocol.PickRequest
		data, err := os.ReadFile(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &pr); err != nil {
			t.Fatal(err)
		}
		if pr.Title != tc.want {
			t.Errorf("%s: Title = %q, want %q", tc.id, pr.Title, tc.want)
		}
	}
}
