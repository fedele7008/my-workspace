package rbtaddon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

// updEnv is one `update` call over rbt profiles and one recorded request, with the
// rbt seams replaced (no rbt is run).
type updEnv struct {
	*wrapEnv
	records string
}

// newUpdEnv writes the profiles (the first is the default) and a records file with
// p72-fix = review request 4567 on recorded, and builds the App.
func newUpdEnv(t *testing.T, recorded string, ps ...Profile) *updEnv {
	t.Helper()
	dir := t.TempDir()
	profiles := &ProfileStore{Path: filepath.Join(dir, "rbt.yaml")}
	for _, p := range ps {
		if err := profiles.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(ps) > 0 {
		if err := profiles.SetDefault(ps[0].Name); err != nil {
			t.Fatal(err)
		}
	}
	e := &updEnv{wrapEnv: newWrapEnv(t, nil, nil, nil), records: filepath.Join(dir, recordsFile)}
	q := Request{Alias: "p72-fix", Server: recorded, ID: 4567, ServerSource: sourceProfile}
	if err := (&RecordStore{Path: e.records}).AddRequest(q); err != nil {
		t.Fatal(err)
	}
	e.a.Ctx = addonsdk.Context{AddonConfig: profiles.Path, ConfigDir: dir, CommandID: "review"}
	return e
}

func (e *updEnv) recordBytes(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(e.records)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (e *updEnv) argv(t *testing.T) []string {
	t.Helper()
	if len(e.execs) != 1 {
		t.Fatalf("rbt was started %d times (%+v), want once", len(e.execs), e.execs)
	}
	return e.execs[0].argv
}

func profileOn(name, server string) Profile {
	return Profile{Name: name, Server: server, Repository: "core"}
}

// TestUpdate: update <alias> posts `rbt post -r <id>` with the profile's options
// and never lands on a server other than the one recorded for the alias; an
// unknown server refuses; -r and -u in any spelling refuse; the records file is not
// written (RBT-07, D-26, T-04-23, T-04-24).
func TestUpdate(t *testing.T) {
	t.Run("the argv is post, the profile's options, then -r <id>, and never -u", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		for _, tok := range e.argv(t) {
			if tok == "-u" || tok == "--update" {
				t.Errorf("update used %s: %q", tok, e.argv(t))
			}
		}
		for _, line := range []string{"→ rbt profile work (default)\n", "→ updating review request 4567 on https://rb.a (p72-fix)\n"} {
			if !strings.Contains(e.stderr.String(), line) {
				t.Errorf("stderr = %q, want the line %q", e.stderr, line)
			}
		}
	})
	t.Run("the user's words follow -r <id> and keep their order", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--summary", "second round", "HEAD~2..HEAD"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "-r", "4567", "--summary", "second round", "HEAD~2..HEAD"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	t.Run("--bug is sent as one --bugs-closed, typed before or after the alias", func(t *testing.T) {
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "--bugs-closed=A-1", "-r", "4567"}
		for _, args := range [][]string{
			{"p72-fix", "--bug", "A-1"},
			{"--bug", "A-1", "p72-fix"},
			{"p72-fix", "--no-bugs", "--bug", "A-1"},
			{"--no-bugs", "p72-fix", "--bug=A-1"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(args); rc != 0 {
				t.Errorf("%q: rc = %d: %s", args, rc, e.stderr)
				continue
			}
			if got := e.argv(t); !slices.Equal(got, want) {
				t.Errorf("%q: argv = %q, want %q", args, got, want)
			}
		}
	})
	t.Run("--bug merges with the user's --bugs-closed and --no-bugs alone changes nothing", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--bugs-closed", "X", "--bug", "A-1"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "--bugs-closed=X,A-1", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		e = newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-bugs"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want = []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("--no-bugs: argv = %q, want %q", got, want)
		}
	})
	t.Run("a recorded server spelled another way is the same server", func(t *testing.T) {
		for _, profile := range []string{"https://rb.a/", "https://RB.a", "https://rb.a:443", "HTTPS://rb.a:443/"} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", profile))
			if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
				t.Errorf("profile server %q: rc = %d: %s", profile, rc, e.stderr)
			}
		}
		e := newUpdEnv(t, "https://RB.a:443/", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Errorf("recorded with the default port and a slash: rc = %d: %s", rc, e.stderr)
		}
	})
	t.Run("another profile server is refused naming both servers, the alias and the id", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"))
		before := e.recordBytes(t)
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		got := e.stderr.String()
		for _, want := range []string{"p72-fix", "https://rb.a", "(review request 4567)", "rbt profile work", "https://rb.b"} {
			if !strings.Contains(got, want) {
				t.Errorf("stderr = %q, want it to name %q", got, want)
			}
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran after the refusal: %+v", e.execs)
		}
		if e.recordBytes(t) != before {
			t.Error("a refused update wrote the records")
		}
	})
	t.Run("a --server on the line is the effective server and is not injected again", func(t *testing.T) {
		for _, form := range [][]string{
			{"--server", "https://rb.a"},
			{"--server=https://rb.a"},
			{"--serv=https://rb.a"},
			{"--server", "https://RB.a:443/"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"))
			if rc := e.a.runUpdate(append([]string{"p72-fix"}, form...)); rc != 0 {
				t.Errorf("%q: rc = %d: %s", form, rc, e.stderr)
				continue
			}
			want := slices.Concat([]string{"rbt", "post", "--repository=core", "-r", "4567"}, form)
			if got := e.argv(t); !slices.Equal(got, want) {
				t.Errorf("%q: argv = %q, want %q", form, got, want)
			}
		}
	})
	t.Run("a --server on the line for another server is refused even when the profile matches", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--server", "https://rb.b"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "--server on the line posts to https://rb.b") || !strings.Contains(got, "https://rb.a") {
			t.Errorf("stderr = %q", got)
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})
	t.Run("a --server rbt would not read as an option cannot be trusted", func(t *testing.T) {
		for _, args := range [][]string{
			{"p72-fix", "HEAD", "--server", "https://rb.a"},
			{"p72-fix", "--server"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(args); rc != 2 {
				t.Errorf("%q: rc = %d, want 2", args, rc)
			}
			if len(e.execs) != 0 {
				t.Errorf("%q: rbt ran: %+v", args, e.execs)
			}
		}
	})
	t.Run("an unknown effective server refuses with the way out", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", Profile{Name: "blank"})
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "cannot check the server for p72-fix: set server in rbt profile blank or pass --server") {
			t.Errorf("stderr = %q, want the set-server hint", got)
		}
		e = newUpdEnv(t, "https://rb.a")
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 2 || !strings.Contains(e.stderr.String(), "no rbt profile applies here; pass --server URL") {
			t.Errorf("no profile: rc = %d, stderr = %q", rc, e.stderr)
		}
		e = newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-profile"}); rc != 2 || len(e.execs) != 0 {
			t.Errorf("--no-profile: rc = %d, execs = %+v, want a refusal", rc, e.execs)
		}
		e = newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-profile", "--server", "https://rb.a"}); rc != 0 {
			t.Errorf("--no-profile with --server: rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), []string{"rbt", "post", "-r", "4567", "--server", "https://rb.a"}; !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	for _, tc := range []struct {
		name string
		rest []string
	}{
		{"-r 9", []string{"-r", "9"}},
		{"-r9", []string{"-r9"}},
		{"--review-request-id=9", []string{"--review-request-id=9"}},
		{"--review-request-id 9", []string{"--review-request-id", "9"}},
		{"prefix --review-r 9", []string{"--review-r", "9"}},
		{"-u", []string{"-u"}},
		{"--update", []string{"--update"}},
		{"bundle -pu", []string{"-pu"}},
		{"-r after a revision", []string{"HEAD", "-r", "9"}},
	} {
		t.Run("user "+tc.name+" is refused before rbt runs", func(t *testing.T) {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(append([]string{"p72-fix"}, tc.rest...)); rc != 2 {
				t.Fatalf("rc = %d, want 2", rc)
			}
			if !strings.Contains(e.stderr.String(), "update sets -r itself; remove -r/-u from the arguments") {
				t.Errorf("stderr = %q", e.stderr)
			}
			if len(e.execs) != 0 {
				t.Errorf("rbt ran: %+v", e.execs)
			}
		})
	}
	t.Run("an option that only looks like -r is not refused", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--summary=-r 9", "HEAD"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := e.argv(t); got[len(got)-1] != "HEAD" || !slices.Contains(got, "--summary=-r 9") {
			t.Errorf("argv = %q, want the user's words kept", got)
		}
	})
	t.Run("two updates run rbt with the same words and write nothing", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		before := e.recordBytes(t)
		var argvs [][]string
		for range 2 {
			e.execs = nil
			if rc := e.a.runUpdate([]string{"p72-fix", "HEAD"}); rc != 0 {
				t.Fatalf("rc = %d: %s", rc, e.stderr)
			}
			argvs = append(argvs, e.argv(t))
		}
		if !slices.Equal(argvs[0], argvs[1]) {
			t.Errorf("the two runs differ: %q and %q", argvs[0], argvs[1])
		}
		if e.recordBytes(t) != before {
			t.Error("update wrote the records")
		}
	})
	t.Run("an unknown alias is refused", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"nosuch"}); rc != 2 || !strings.Contains(e.stderr.String(), "no review request alias nosuch") {
			t.Errorf("rc = %d, stderr = %q", rc, e.stderr)
		}
		if rc := e.a.runUpdate(nil); rc != 2 {
			t.Errorf("no alias: rc = %d, want 2", rc)
		}
		if rc := e.a.runUpdate([]string{"--summary", "x"}); rc != 2 {
			t.Errorf("an option where the alias goes: rc = %d, want 2", rc)
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})
	t.Run("a whole search result line is the alias", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix\thttps://rb.a\t4567\tfix the thing"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := e.argv(t); got[len(got)-1] != "4567" {
			t.Errorf("argv = %q", got)
		}
	})
	t.Run("the wrapper's own flags work before the alias and after it", func(t *testing.T) {
		for _, args := range [][]string{
			{"--dry-run", "p72-fix"},
			{"p72-fix", "--dry-run"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(args); rc != 0 {
				t.Fatalf("%q: rc = %d: %s", args, rc, e.stderr)
			}
			if len(e.execs) != 0 {
				t.Errorf("%q: a dry run started rbt: %+v", args, e.execs)
			}
			out := e.a.Stdout.(interface{ String() string }).String()
			if want := "rbt post --server=https://rb.a --repository=core -r 4567\n"; out != want {
				t.Errorf("%q: stdout = %q, want %q", args, out, want)
			}
		}
		other := Profile{Name: "other", Server: "https://rb.a"}
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"), other)
		if rc := e.a.runUpdate([]string{"p72-fix", "-P", "other"}); rc != 0 {
			t.Errorf("-P other after the alias: rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), []string{"rbt", "post", "--server=https://rb.a", "-r", "4567"}; !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	t.Run("help is the update spec's help", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}} {
			e.a.Stdout.(interface{ Reset() }).Reset()
			if rc := e.a.runUpdate(args); rc != 0 {
				t.Errorf("%q: rc = %d", args, rc)
			}
			if out := e.a.Stdout.(interface{ String() string }).String(); !strings.Contains(out, "usage: review update <alias>") {
				t.Errorf("%q: stdout = %q", args, out)
			}
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})
}
