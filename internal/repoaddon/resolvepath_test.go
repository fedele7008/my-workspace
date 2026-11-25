package repoaddon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// mkdirs creates dirs under home.
func mkdirs(t *testing.T, home string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func inWork(dir string) Profile {
	return Profile{Alias: dir, Parent: "~/work", Dir: dir, Project: "prod", Version: "1", Remote: "r", Ref: "main"}
}

func TestResolvePathBoundary(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, "work/prod-7.2/a/b", "work/prod-7.20/x")
	ps := []Profile{inWork("prod-7.2")}

	// A sibling that only shares a name prefix is outside the profile.
	if p, sub, ok := ResolvePath(ps, home, filepath.Join(home, "work/prod-7.20/x")); ok {
		t.Errorf("prod-7.20/x resolved to %q (subpath %q), want not found", p.Dir, sub)
	}
	// The directory itself is the repository root.
	if p, sub, ok := ResolvePath(ps, home, filepath.Join(home, "work/prod-7.2")); !ok || p.Dir != "prod-7.2" || sub != "" {
		t.Errorf("root: got %q %q %v, want prod-7.2 \"\" true", p.Dir, sub, ok)
	}
	// Below it, the subpath is slash-separated.
	if p, sub, ok := ResolvePath(ps, home, filepath.Join(home, "work/prod-7.2/a/b")); !ok || p.Dir != "prod-7.2" || sub != "a/b" {
		t.Errorf("below: got %q %q %v, want prod-7.2 a/b true", p.Dir, sub, ok)
	}
	// The parent of the profile, and an unrelated path, are outside it.
	for _, outside := range []string{filepath.Join(home, "work"), "/"} {
		if _, _, ok := ResolvePath(ps, home, outside); ok {
			t.Errorf("%s resolved, want not found", outside)
		}
	}
	// An unclean request is cleaned first: ".." cannot climb out into a sibling.
	if _, _, ok := ResolvePath(ps, home, filepath.Join(home, "work/prod-7.2/../prod-7.20/x")); ok {
		t.Error("prod-7.2/../prod-7.20/x resolved, want not found")
	}
}

func TestResolvePathNested(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, "work/prod-7.2/vendor/lib/x")
	outer := inWork("prod-7.2")
	inner := Profile{Alias: "lib", Parent: "~/work/prod-7.2/vendor", Dir: "lib", Project: "lib", Version: "1", Remote: "r", Ref: "main"}

	// File order must not matter: the deepest profile wins either way.
	for _, ps := range [][]Profile{{outer, inner}, {inner, outer}} {
		p, sub, ok := ResolvePath(ps, home, filepath.Join(home, "work/prod-7.2/vendor/lib/x"))
		if !ok || p.Alias != "lib" || sub != "x" {
			t.Errorf("inside lib: got %q %q %v, want lib x true", p.Alias, sub, ok)
		}
		p, sub, ok = ResolvePath(ps, home, filepath.Join(home, "work/prod-7.2/vendor"))
		if !ok || p.Dir != "prod-7.2" || sub != "vendor" {
			t.Errorf("vendor: got %q %q %v, want prod-7.2 vendor true", p.Dir, sub, ok)
		}
	}
}

func TestResolvePathSymlinks(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, "work/prod-7.2/src")
	if err := os.Symlink(filepath.Join(home, "work"), filepath.Join(home, "w")); err != nil {
		t.Fatal(err)
	}

	t.Run("cwd reached through a symlinked parent", func(t *testing.T) {
		p, sub, ok := ResolvePath([]Profile{inWork("prod-7.2")}, home, filepath.Join(home, "w/prod-7.2/src"))
		if !ok || p.Dir != "prod-7.2" || sub != "src" {
			t.Errorf("got %q %q %v, want prod-7.2 src true", p.Dir, sub, ok)
		}
	})
	t.Run("profile parent stored through a symlink", func(t *testing.T) {
		viaLink := Profile{Alias: "p72", Parent: "~/w", Dir: "prod-7.2", Project: "prod", Version: "7.2", Remote: "r", Ref: "main"}
		p, sub, ok := ResolvePath([]Profile{viaLink}, home, filepath.Join(home, "work/prod-7.2/src"))
		if !ok || p.Alias != "p72" || sub != "src" {
			t.Errorf("got %q %q %v, want p72 src true", p.Alias, sub, ok)
		}
	})
	t.Run("the directory itself is a symlink", func(t *testing.T) {
		if err := os.Symlink(filepath.Join(home, "work/prod-7.2"), filepath.Join(home, "work/cur")); err != nil {
			t.Fatal(err)
		}
		p, sub, ok := ResolvePath([]Profile{inWork("cur")}, home, filepath.Join(home, "work/prod-7.2/src"))
		if !ok || p.Dir != "cur" || sub != "src" {
			t.Errorf("got %q %q %v, want cur src true", p.Dir, sub, ok)
		}
	})
}

func TestResolvePathMissing(t *testing.T) {
	home := t.TempDir()
	// Nothing below home exists: matching falls back to the lexical path.
	ps := []Profile{inWork("gone")}
	p, sub, ok := ResolvePath(ps, home, filepath.Join(home, "work/gone/a/b"))
	if !ok || p.Dir != "gone" || sub != "a/b" {
		t.Errorf("got %q %q %v, want gone a/b true", p.Dir, sub, ok)
	}
	if _, _, ok := ResolvePath(ps, home, filepath.Join(home, "work/gone2/a")); ok {
		t.Error("gone2/a resolved to gone, want not found")
	}
	// A missing directory below a symlinked parent still lines up with the
	// resolved path of its sibling.
	mkdirs(t, home, "work")
	if err := os.Symlink(filepath.Join(home, "work"), filepath.Join(home, "w")); err != nil {
		t.Fatal(err)
	}
	if _, sub, ok := ResolvePath(ps, home, filepath.Join(home, "w/gone/a")); !ok || sub != "a" {
		t.Errorf("via symlinked parent: got %q %v, want a true", sub, ok)
	}
}

func TestQueryHandler(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mkdirs(t, home, "work/prod-7.2/src", "elsewhere")
	cfg := filepath.Join(home, "repo.yaml")
	yaml := "schema: 1\nprofiles:\n  - alias: p72\n    parent: ~/work\n    dir: prod-7.2\n    project: prod\n    version: \"7.2\"\n    remote: r\n    ref: release/7.2\n    ref_type: branch\n"
	if err := os.WriteFile(cfg, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := addonsdk.Context{AddonConfig: cfg}
	ask := func(capability, req string) (any, error) {
		return Query(ctx, capability, json.RawMessage(req))
	}

	t.Run("found carries the profile and the subpath", func(t *testing.T) {
		got, err := ask(protocol.CapRepoResolve, `{"path":"`+filepath.Join(home, "work/prod-7.2/src")+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		r := got.(protocol.RepoResolveResponse)
		want := protocol.RepoProfile{Alias: "p72", Project: "prod", Version: "7.2", Parent: "~/work", Dir: "prod-7.2",
			Path: filepath.Join(home, "work/prod-7.2"), Remote: "r", Ref: "release/7.2", RefType: "branch"}
		if !r.Found || r.Profile == nil || *r.Profile != want || r.Subpath != "src" {
			t.Errorf("got %+v profile %+v, want found %+v subpath src", r, r.Profile, want)
		}
	})
	t.Run("the remote's password never leaves the add-on (WR-02)", func(t *testing.T) {
		secret := filepath.Join(home, "secret.yaml")
		y := "schema: 1\nprofiles:\n  - alias: sec\n    parent: ~/work\n    dir: prod-7.2\n    project: prod\n    version: \"7.2\"\n    remote: https://u:hunter2@h/x.git\n    ref: main\n    ref_type: branch\n"
		if err := os.WriteFile(secret, []byte(y), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Query(addonsdk.Context{AddonConfig: secret}, protocol.CapRepoResolve, json.RawMessage(`{"path":"`+filepath.Join(home, "work/prod-7.2")+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(got)
		if strings.Contains(string(b), "hunter2") || !strings.Contains(string(b), "https://u:***@h/x.git") {
			t.Errorf("answer = %s, want the remote with its password redacted", b)
		}
	})
	t.Run("a path inside nothing is not found, not an error", func(t *testing.T) {
		got, err := ask(protocol.CapRepoResolve, `{"path":"`+filepath.Join(home, "elsewhere")+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		if r := got.(protocol.RepoResolveResponse); r.Found || r.Profile != nil {
			t.Errorf("got %+v, want found=false", r)
		}
		b, _ := json.Marshal(got)
		if string(b) != `{"found":false}` {
			t.Errorf("answer = %s, want {\"found\":false}", b)
		}
	})
	for name, req := range map[string]string{
		"empty path":    `{"path":""}`,
		"missing path":  `{}`,
		"relative path": `{"path":"work/prod-7.2"}`,
		"dot path":      `{"path":"."}`,
		"not an object": `[1]`,
		"not JSON":      `nope`,
	} {
		t.Run(name+" is an error", func(t *testing.T) {
			if got, err := ask(protocol.CapRepoResolve, req); err == nil {
				t.Errorf("got %+v, want an error", got)
			}
		})
	}
	t.Run("an unknown capability is an error", func(t *testing.T) {
		_, err := ask("repo.nosuch", `{"path":"/"}`)
		if err == nil || !strings.Contains(err.Error(), "unknown capability") {
			t.Errorf("err = %v, want unknown capability", err)
		}
	})
	t.Run("an unusable repo.yaml is an error", func(t *testing.T) {
		bad := filepath.Join(home, "bad.yaml")
		if err := os.WriteFile(bad, []byte("profiles: [unclosed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Query(addonsdk.Context{AddonConfig: bad}, protocol.CapRepoResolve, json.RawMessage(`{"path":"/"}`)); err == nil {
			t.Error("want an error for an unparseable repo.yaml")
		}
	})
	t.Run("a missing repo.yaml is no profiles", func(t *testing.T) {
		got, err := Query(addonsdk.Context{AddonConfig: filepath.Join(home, "none.yaml")}, protocol.CapRepoResolve, json.RawMessage(`{"path":"/"}`))
		if err != nil || got.(protocol.RepoResolveResponse).Found {
			t.Errorf("got %+v, %v, want found=false", got, err)
		}
	})
}

func TestQueryRepoList(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(name, body string) addonsdk.Context {
		t.Helper()
		p := filepath.Join(home, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return addonsdk.Context{AddonConfig: p}
	}
	list := func(ctx addonsdk.Context) (protocol.RepoListResponse, int, error) {
		t.Helper()
		got, err := Query(ctx, protocol.CapRepoList, json.RawMessage(`{}`))
		if err != nil {
			return protocol.RepoListResponse{}, 0, err
		}
		b, mErr := json.Marshal(got)
		if mErr != nil {
			t.Fatal(mErr)
		}
		return got.(protocol.RepoListResponse), len(b), nil
	}

	t.Run("profiles in file order with their paths", func(t *testing.T) {
		ctx := write("three.yaml", "schema: 1\nprofiles:\n"+
			"  - alias: zeta\n    parent: ~/work\n    dir: prod-7.2\n    project: prod\n    version: \"7.2\"\n    remote: https://u:hunter2@h/x.git\n    ref: main\n"+
			"  - parent: ~/notes-parent\n    dir: notes\n    remote: r\n    ref: main\n"+
			"  - alias: alpha\n    parent: /srv\n    dir: lib\n    project: lib\n    version: \"1.0\"\n    remote: r\n    ref: main\n")
		got, _, err := list(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := []protocol.RepoListEntry{
			{Alias: "zeta", Dir: "prod-7.2", Project: "prod", Version: "7.2", Path: filepath.Join(home, "work/prod-7.2")},
			{Dir: "notes", Path: filepath.Join(home, "notes-parent/notes")},
			{Alias: "alpha", Dir: "lib", Project: "lib", Version: "1.0", Path: "/srv/lib"},
		}
		if got.Truncated || len(got.Profiles) != len(want) {
			t.Fatalf("got %+v, want 3 profiles, not truncated", got)
		}
		for i := range want {
			if got.Profiles[i] != want[i] {
				t.Errorf("profile %d = %+v, want %+v", i, got.Profiles[i], want[i])
			}
		}
		b, _ := json.Marshal(got)
		if strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "remote") {
			t.Errorf("answer %s leaks the remote", b)
		}
	})
	t.Run("an answer past QueryLimit stops at a whole entry", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("schema: 1\nprofiles:\n")
		for i := 0; i < 3000; i++ {
			name := fmt.Sprintf("repo-%034d", i) // 40 characters
			sb.WriteString("  - alias: " + name + "\n    parent: ~/work\n    dir: " + name + "\n    remote: r\n    ref: main\n")
		}
		got, size, err := list(write("many.yaml", sb.String()))
		if err != nil {
			t.Fatal(err)
		}
		if !got.Truncated {
			t.Error("truncated = false, want true for 3000 profiles")
		}
		if size > protocol.QueryLimit {
			t.Errorf("answer is %d bytes, want at most %d", size, protocol.QueryLimit)
		}
		if n := len(got.Profiles); n == 0 || n >= 3000 {
			t.Fatalf("got %d profiles, want a non-empty prefix", n)
		}
		for i, p := range got.Profiles { // a prefix of the file order, every entry whole
			name := fmt.Sprintf("repo-%034d", i)
			if p.Alias != name || p.Dir != name || p.Path != filepath.Join(home, "work", name) {
				t.Fatalf("entry %d = %+v, want a whole %s", i, p, name)
			}
		}
	})
	t.Run("repo.resolve still answers", func(t *testing.T) {
		ctx := write("one.yaml", "schema: 1\nprofiles:\n  - alias: p72\n    parent: ~/work\n    dir: prod-7.2\n    remote: r\n    ref: main\n")
		got, err := Query(ctx, protocol.CapRepoResolve, json.RawMessage(`{"path":"`+filepath.Join(home, "work/prod-7.2")+`"}`))
		if err != nil || !got.(protocol.RepoResolveResponse).Found {
			t.Errorf("got %+v, %v, want found", got, err)
		}
	})
	t.Run("a missing repo.yaml is an empty list", func(t *testing.T) {
		got, _, err := list(addonsdk.Context{AddonConfig: filepath.Join(home, "absent.yaml")})
		if err != nil || got.Truncated || got.Profiles == nil || len(got.Profiles) != 0 {
			t.Errorf("got %+v, %v, want an empty non-nil list", got, err)
		}
	})
	t.Run("an unparsable repo.yaml is an error", func(t *testing.T) {
		if _, _, err := list(write("bad2.yaml", "profiles: [unclosed\n")); err == nil {
			t.Error("want an error for an unparseable repo.yaml")
		}
	})
	t.Run("a request that is not a JSON object is an error", func(t *testing.T) {
		ctx := write("ok.yaml", "schema: 1\nprofiles: []\n")
		for _, req := range []string{`[1]`, `nope`, ``} {
			if got, err := Query(ctx, protocol.CapRepoList, json.RawMessage(req)); err == nil {
				t.Errorf("request %q: got %+v, want an error", req, got)
			}
		}
	})
}
