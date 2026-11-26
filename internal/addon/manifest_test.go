package addon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

const okManifest = `{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"bm"}]}`

func TestParseManifest(t *testing.T) {
	cmds := `"commands":[{"id":"go","default_name":"bm"}]`
	for _, tc := range []struct {
		name, in, want string // want: substring of the error, "" for success
		incompatible   bool
	}{
		{name: "valid", in: okManifest},
		{name: "unknown top-level field is ignored", in: `{"protocol":1,"name":"example","version":"1",` + cmds + `,"future_thing":{"a":[1,2]}}`},
		{name: "unknown command field is ignored", in: `{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"bm","tty":true}]}`},
		{name: "wraps parse", in: `{"protocol":1,"name":"example","version":"1",` + cmds + `,"wraps":[{"command":"kubectl"}]}`},
		{name: "wraps command with a space", in: `{"protocol":1,"name":"example","version":"1",` + cmds + `,"wraps":[{"command":"a b"}]}`, want: "wraps[0].command"},
		{name: "wraps command with a slash", in: `{"protocol":1,"name":"example","version":"1",` + cmds + `,"wraps":[{"command":"../x"}]}`, want: "wraps[0].command"},
		{name: "wraps duplicate", in: `{"protocol":1,"name":"example","version":"1",` + cmds + `,"wraps":[{"command":"rbt"},{"command":"rbt"}]}`, want: "duplicate"},
		{name: "not json", in: `not json`, want: "not valid JSON"},
		{name: "trailing garbage", in: okManifest + ` trailing`, want: "not valid JSON"},
		{name: "protocol 2", in: `{"protocol":2,"name":"example","version":"1",` + cmds + `}`, want: "protocol 2 not supported (core supports 1)", incompatible: true},
		{name: "protocol missing", in: `{"name":"example","version":"1",` + cmds + `}`, want: "protocol", incompatible: true},
		{name: "protocol is a string", in: `{"protocol":"1","name":"example","version":"1",` + cmds + `}`, want: "protocol", incompatible: true},
		{name: "name mismatch", in: `{"protocol":1,"name":"other","version":"1",` + cmds + `}`, want: `"other"`},
		{name: "no commands", in: `{"protocol":1,"name":"example","version":"1","commands":[]}`, want: "commands"},
		{name: "duplicate command ids", in: `{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"a"},{"id":"go","default_name":"b"}]}`, want: "duplicate"},
		{name: "invalid command id", in: `{"protocol":1,"name":"example","version":"1","commands":[{"id":"Bad Id","default_name":"a"}]}`, want: "commands[0].id"},
		{name: "empty default name", in: `{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":""}]}`, want: "commands[0].default_name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseManifest([]byte(tc.in), "example")
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if m.Name != "example" || len(m.Commands) != 1 {
					t.Fatalf("manifest = %+v", m)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if got := errors.Is(err, ErrIncompatible); got != tc.incompatible {
				t.Fatalf("errors.Is(err, ErrIncompatible) = %v, want %v (err: %v)", got, tc.incompatible, err)
			}
		})
	}

	t.Run("wraps are decoded and registered nowhere", func(t *testing.T) {
		m, err := ParseManifest([]byte(`{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"bm"}],"wraps":[{"command":"kubectl"}]}`), "example")
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Wraps) != 1 || m.Wraps[0].Command != "kubectl" || len(m.Commands) != 1 {
			t.Fatalf("manifest = %+v", m)
		}
	})
}

// TestParseManifestProvides: provides entries are capability names whose part
// before the first dot is the manifest's own name (name-prefix routing, so a
// manifest cannot claim another add-on's capabilities); a manifest without
// provides stays valid, with no protocol version bump.
func TestParseManifestProvides(t *testing.T) {
	cmds := `"commands":[{"id":"go","default_name":"bm"}]`
	manifest := func(provides string) string {
		return `{"protocol":1,"name":"repo","version":"1",` + cmds + `,"provides":` + provides + `}`
	}
	for _, tc := range []struct {
		name, in, want string // want: substring of the error, "" for success
	}{
		{name: "one capability", in: manifest(`["repo.resolve"]`)},
		{name: "several capabilities", in: manifest(`["repo.resolve","repo.list-all","repo.a.b_c"]`)},
		{name: "empty list", in: manifest(`[]`)},
		{name: "absent", in: `{"protocol":1,"name":"repo","version":"1",` + cmds + `}`},
		{name: "another add-on's prefix", in: manifest(`["other.resolve"]`), want: "provides[0]"},
		{name: "second entry has another prefix", in: manifest(`["repo.resolve","other.resolve"]`), want: "provides[1]"},
		{name: "no dot", in: manifest(`["repo"]`), want: "provides[0]"},
		{name: "uppercase", in: manifest(`["Repo.x"]`), want: "provides[0]"},
		{name: "uppercase capability", in: manifest(`["repo.Resolve"]`), want: "provides[0]"},
		{name: "empty capability", in: manifest(`["repo."]`), want: "provides[0]"},
		{name: "empty string", in: manifest(`[""]`), want: "provides[0]"},
		{name: "space", in: manifest(`["repo.re solve"]`), want: "provides[0]"},
		{name: "prefix that only starts with the name", in: manifest(`["repository.resolve"]`), want: "provides[0]"},
		{name: "duplicate", in: manifest(`["repo.resolve","repo.resolve"]`), want: "provides[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.in), "repo")
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if errors.Is(err, ErrIncompatible) {
				t.Fatalf("a bad provides entry is not a protocol incompatibility: %v", err)
			}
		})
	}

	t.Run("provides are decoded", func(t *testing.T) {
		m, err := ParseManifest([]byte(manifest(`["repo.resolve"]`)), "repo")
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Provides) != 1 || m.Provides[0] != "repo.resolve" {
			t.Fatalf("Provides = %v", m.Provides)
		}
	})

	t.Run("an empty wantName skips the name check but not the prefix rule", func(t *testing.T) {
		if _, err := ParseManifest([]byte(manifest(`["other.resolve"]`)), ""); err == nil || !strings.Contains(err.Error(), "provides[0]") {
			t.Fatalf("err = %v, want provides[0]", err)
		}
	})
}

// loggedAddon writes an add-on named x whose every invocation appends a line to
// log, then prints out. extra is a distinguishing comment so a rewrite changes
// the file's size.
func loggedAddon(t *testing.T, dir, log, out, extra string) string {
	t.Helper()
	p := filepath.Join(dir, "my-workspace-x")
	body := "#!/bin/sh\n# " + extra + "\necho called >> '" + log + "'\n" + out + "\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func logLines(t *testing.T, log string) int {
	t.Helper()
	b, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

func printfManifest(json string) string { return "printf '%s\\n' '" + json + "'" }

const xManifest = `{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}]}`

func TestLoadManifest(t *testing.T) {
	const to = 2 * time.Second

	t.Run("cache hit executes nothing, a replaced executable invalidates it", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
		exe := loggedAddon(t, bin, log, printfManifest(xManifest), "v1")

		m, err := LoadManifest("x", exe, dirs, baseEnv, to)
		if err != nil || m.Name != "x" {
			t.Fatalf("first load: %+v, %v", m, err)
		}
		if n := logLines(t, log); n != 1 {
			t.Fatalf("after the first call the add-on ran %d times, want 1", n)
		}
		cache := filepath.Join(dirs.Cache, "manifests", "x.json")
		fi, err := os.Stat(cache)
		if err != nil {
			t.Fatalf("no cache file: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("cache file mode = %o, want 600", fi.Mode().Perm())
		}
		if di, err := os.Stat(filepath.Dir(cache)); err != nil || di.Mode().Perm() != 0o700 {
			t.Errorf("cache dir mode = %v (err %v), want 700", di, err)
		}

		m2, err := LoadManifest("x", exe, dirs, baseEnv, to)
		if err != nil || m2.Name != "x" || len(m2.Commands) != 1 || m2.Commands[0].DefaultName != "xa" {
			t.Fatalf("second load: %+v, %v", m2, err)
		}
		if n := logLines(t, log); n != 1 {
			t.Fatalf("a cache hit ran the add-on: %d invocations, want 1", n)
		}

		loggedAddon(t, bin, log, printfManifest(xManifest), "v2 with different content")
		if _, err := LoadManifest("x", exe, dirs, baseEnv, to); err != nil {
			t.Fatalf("load after rewrite: %v", err)
		}
		if n := logLines(t, log); n != 2 {
			t.Fatalf("after replacing the executable the add-on ran %d times, want 2", n)
		}
	})

	t.Run("same add-on name at another path is a miss", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		log := filepath.Join(t.TempDir(), "log")
		a := loggedAddon(t, t.TempDir(), log, printfManifest(xManifest), "same")
		b := loggedAddon(t, t.TempDir(), log, printfManifest(xManifest), "same")
		for _, exe := range []string{a, b} {
			if _, err := LoadManifest("x", exe, dirs, baseEnv, to); err != nil {
				t.Fatal(err)
			}
		}
		if n := logLines(t, log); n != 2 {
			t.Fatalf("ran %d times, want 2 (the key includes the absolute path)", n)
		}
	})

	t.Run("a deterministic failure is cached", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		log := filepath.Join(t.TempDir(), "log")
		v2 := `{"protocol":2,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}]}`
		exe := loggedAddon(t, t.TempDir(), log, printfManifest(v2), "p2")

		_, err1 := LoadManifest("x", exe, dirs, baseEnv, to)
		if err1 == nil || !errors.Is(err1, ErrIncompatible) || !strings.Contains(err1.Error(), "protocol 2 not supported") {
			t.Fatalf("first err = %v", err1)
		}
		_, err2 := LoadManifest("x", exe, dirs, baseEnv, to)
		if err2 == nil || !errors.Is(err2, ErrIncompatible) || !strings.Contains(err2.Error(), "protocol 2 not supported") || !strings.Contains(err2.Error(), "(cached)") {
			t.Fatalf("second err = %v, want the same error marked (cached)", err2)
		}
		if n := logLines(t, log); n != 1 {
			t.Fatalf("the add-on ran %d times, want 1", n)
		}
	})

	t.Run("a name mismatch is cached", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		log := filepath.Join(t.TempDir(), "log")
		other := `{"protocol":1,"name":"y","version":"1","commands":[{"id":"a","default_name":"xa"}]}`
		exe := loggedAddon(t, t.TempDir(), log, printfManifest(other), "name")
		for i := 0; i < 2; i++ {
			if _, err := LoadManifest("x", exe, dirs, baseEnv, to); err == nil || !strings.Contains(err.Error(), `"y"`) {
				t.Fatalf("load %d: err = %v", i, err)
			}
		}
		if n := logLines(t, log); n != 1 {
			t.Fatalf("the add-on ran %d times, want 1", n)
		}
	})

	t.Run("a timeout is not cached", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		log := filepath.Join(t.TempDir(), "log")
		exe := loggedAddon(t, t.TempDir(), log, "sleep 5", "slow")
		// A generous deadline: the first exec of a fresh file can be slow (macOS
		// scans new executables), and the log line must land before the kill.
		for i := 0; i < 2; i++ {
			if _, err := LoadManifest("x", exe, dirs, baseEnv, time.Second); err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("load %d: err = %v", i, err)
			}
		}
		if n := logLines(t, log); n != 2 {
			t.Fatalf("the add-on ran %d times, want 2 (timeouts are retried)", n)
		}
		if _, err := os.Stat(filepath.Join(dirs.Cache, "manifests", "x.json")); err == nil {
			t.Fatalf("a timeout left a cache entry")
		}
	})

	t.Run("an exec failure is not cached", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		log := filepath.Join(t.TempDir(), "log")
		exe := loggedAddon(t, t.TempDir(), log, "exit 3", "bad exit")
		for i := 0; i < 2; i++ {
			if _, err := LoadManifest("x", exe, dirs, baseEnv, to); err == nil || !strings.Contains(err.Error(), "exit status 3") {
				t.Fatalf("load %d: err = %v", i, err)
			}
		}
		if n := logLines(t, log); n != 2 {
			t.Fatalf("the add-on ran %d times, want 2", n)
		}
	})

	t.Run("an oversize manifest is a cached deterministic failure", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		log := filepath.Join(t.TempDir(), "log")
		exe := loggedAddon(t, t.TempDir(), log, "yes aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "big")
		for i := 0; i < 2; i++ {
			if _, err := LoadManifest("x", exe, dirs, baseEnv, to); err == nil || !strings.Contains(err.Error(), "larger than 64 KiB") {
				t.Fatalf("load %d: err = %v", i, err)
			}
		}
		if n := logLines(t, log); n != 1 {
			t.Fatalf("the add-on ran %d times, want 1", n)
		}
	})

	t.Run("a corrupt cache file is a miss and is replaced", func(t *testing.T) {
		dirs := paths.Dirs{Cache: t.TempDir()}
		log := filepath.Join(t.TempDir(), "log")
		exe := loggedAddon(t, t.TempDir(), log, printfManifest(xManifest), "corrupt")
		if err := os.MkdirAll(filepath.Join(dirs.Cache, "manifests"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dirs.Cache, "manifests", "x.json"), []byte("{garbage"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadManifest("x", exe, dirs, baseEnv, to); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadManifest("x", exe, dirs, baseEnv, to); err != nil {
			t.Fatal(err)
		}
		if n := logLines(t, log); n != 1 {
			t.Fatalf("the add-on ran %d times, want 1 (the corrupt entry should have been replaced)", n)
		}
	})

	t.Run("a cache directory that cannot be written does not fail the load", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		dirs := paths.Dirs{Cache: filepath.Join(blocker, "cache")} // a path below a regular file
		log := filepath.Join(t.TempDir(), "log")
		exe := loggedAddon(t, t.TempDir(), log, printfManifest(xManifest), "nocache")
		if m, err := LoadManifest("x", exe, dirs, baseEnv, to); err != nil || m.Name != "x" {
			t.Fatalf("load: %+v, %v", m, err)
		}
	})
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	log := filepath.Join(root, "executed")
	mk := func(dir, name string, mode os.FileMode) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho ran >> '"+log+"'\n"), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	addonDir, pathDir, cwd := filepath.Join(root, "addons"), filepath.Join(root, "path"), filepath.Join(root, "cwd")
	aAddon := mk(addonDir, "my-workspace-a", 0o755)
	mk(addonDir, "my-workspace-b", 0o644)   // not executable
	mk(addonDir, "my-workspace-Bad", 0o755) // not a valid add-on name
	mk(addonDir, "my-workspace-", 0o755)    // empty name
	mk(addonDir, "other", 0o755)            // no prefix
	mk(addonDir, "xmy-workspace-z", 0o755)  // prefix not at the start
	mk(pathDir, "my-workspace-a", 0o755)    // loses to the add-on dir
	cPath := mk(pathDir, "my-workspace-c", 0o755)
	mk(cwd, "my-workspace-dotty", 0o755) // reachable only through a relative PATH element
	if err := os.MkdirAll(filepath.Join(addonDir, "my-workspace-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)

	pathEnv := strings.Join([]string{".", "", "relative/dir", pathDir}, string(os.PathListSeparator))
	got := Discover(paths.Dirs{Addon: addonDir}, pathEnv)
	want := []Found{{Name: "a", Path: aAddon}, {Name: "c", Path: cPath}}
	if len(got) != len(want) {
		t.Fatalf("Discover = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Discover[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatalf("Discover executed something:\n%s", readAll(t, log))
	}

	if got := Discover(paths.Dirs{Addon: filepath.Join(root, "missing")}, ""); len(got) != 0 {
		t.Fatalf("Discover over missing dirs = %+v, want none", got)
	}
}

func readAll(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseManifestLifecycle(t *testing.T) {
	m, err := ParseManifest([]byte(`{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"bm"}],"lifecycle":["export","import","doctor","bogus"]}`), "example")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Lifecycle) != 4 {
		t.Fatalf("Lifecycle = %v, want the four values as listed", m.Lifecycle)
	}
	for verb, want := range map[string]bool{protocol.LifecycleExport: true, protocol.LifecycleImport: true, protocol.LifecycleDoctor: true, "bogus": false} {
		if got := HasLifecycle(m, verb); got != want {
			t.Errorf("HasLifecycle(%q) = %v, want %v (unknown values are ignored)", verb, got, want)
		}
	}

	old, err := ParseManifest([]byte(okManifest), "example")
	if err != nil {
		t.Fatal(err)
	}
	if len(old.Lifecycle) != 0 || HasLifecycle(old, protocol.LifecycleExport) {
		t.Errorf("a manifest without lifecycle matched: %v", old.Lifecycle)
	}

	if _, err := ParseManifest([]byte(`{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"bm"}],"lifecycle":"export"}`), "example"); err == nil {
		t.Error("a lifecycle that is not a list was accepted")
	}
}

// TestManifestCacheGeneration: an entry written by a core that predates the
// lifecycle field has no cache key, so it is a miss and the handshake runs
// again, now picking up what the add-on declares (T-03-04).
func TestManifestCacheGeneration(t *testing.T) {
	curGen := fmt.Sprintf(`"cache":%d`, manifestCacheGen)
	dirs := paths.Dirs{Cache: t.TempDir()}
	log := filepath.Join(t.TempDir(), "log")
	const withLifecycle = `{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}],"lifecycle":["export"]}`
	exe := loggedAddon(t, t.TempDir(), log, printfManifest(withLifecycle), "gen")
	cache := filepath.Join(dirs.Cache, "manifests", "x.json")

	if _, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cache)
	if err != nil || !strings.Contains(string(b), curGen) {
		t.Fatalf("cache entry = %q (%v), want the key to carry %s", b, err, curGen)
	}

	// Age the entry: no cache key, and a manifest as an older core stored it.
	stale := strings.Replace(string(b), ","+curGen, "", 1)
	stale = strings.Replace(stale, `,"lifecycle":["export"]`, "", 1)
	if stale == string(b) || strings.Contains(stale, "lifecycle") || strings.Contains(stale, `"cache"`) {
		t.Fatalf("could not age the entry: %s", stale)
	}
	if err := os.WriteFile(cache, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := logLines(t, log); n != 2 {
		t.Fatalf("the add-on ran %d times, want 2: an entry without the cache key must be a miss", n)
	}
	if !HasLifecycle(m, protocol.LifecycleExport) {
		t.Errorf("after the re-handshake Lifecycle = %v, want export", m.Lifecycle)
	}

	// The entry was rewritten at the current generation: now it is a hit.
	if _, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := logLines(t, log); n != 2 {
		t.Fatalf("the add-on ran %d times, want 2 (the rewritten entry is a hit)", n)
	}
}

// TestManifestCacheGen2Miss: an entry written under generation 2 (before features
// and files) is a miss under the current generation, so an add-on that now declares them is
// asked again instead of being served a manifest without them.
func TestManifestCacheGen2Miss(t *testing.T) {
	dirs := paths.Dirs{Cache: t.TempDir()}
	log := filepath.Join(t.TempDir(), "log")
	const withFiles = `{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}],"features":["help"],"files":[{"id":"main","path":"x.yaml"}]}`
	exe := loggedAddon(t, t.TempDir(), log, printfManifest(withFiles), "gen2")
	cache := filepath.Join(dirs.Cache, "manifests", "x.json")

	if _, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(b), fmt.Sprintf(`"cache":%d`, manifestCacheGen), `"cache":2`, 1)
	old = strings.Replace(old, `,"features":["help"],"files":[{"id":"main","path":"x.yaml"}]`, "", 1)
	if old == string(b) || strings.Contains(old, "features") {
		t.Fatalf("could not age the entry to generation 2: %s", old)
	}
	if err := os.WriteFile(cache, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := logLines(t, log); n != 2 {
		t.Fatalf("the add-on ran %d times, want 2: a generation 2 entry must be a miss", n)
	}
	if len(m.Files) != 1 || len(m.Features) != 1 {
		t.Errorf("after the re-handshake features = %v, files = %v, want one each", m.Features, m.Files)
	}
}

// TestParseManifestFeaturesAndFiles: features are kept as given (unknown values
// are the reader's to ignore) and a files entry that could leave the config dir
// or name the core's own file makes the manifest invalid (T-03.2-03).
func TestParseManifestFeaturesAndFiles(t *testing.T) {
	head := `{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"bm"}]`
	m, err := ParseManifest([]byte(head+`,"features":["help","complete","bogus"],"files":[{"id":"main","path":"example.yaml","summary":"s"},{"id":"sub","path":"dir/x.yaml"}]}`), "example")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Features) != 3 || m.Features[2] != "bogus" {
		t.Errorf("Features = %v, want the three values as listed", m.Features)
	}
	if len(m.Files) != 2 || m.Files[0].Path != "example.yaml" || m.Files[1].ID != "sub" {
		t.Errorf("Files = %+v", m.Files)
	}

	var many []string
	for i := 0; i < protocol.MaxConfigFiles+1; i++ {
		many = append(many, `{"id":"f`+strings.Repeat("a", i%5)+string(rune('a'+i))+`","path":"f`+string(rune('a'+i))+`.yaml"}`)
	}
	for _, tc := range []struct{ name, files, want string }{
		{"dotdot", `[{"id":"a","path":"../x"}]`, "files[0].path"},
		{"dotdot inside", `[{"id":"a","path":"d/../../x"}]`, "files[0].path"},
		{"absolute", `[{"id":"a","path":"/etc/passwd"}]`, "files[0].path"},
		{"config.yaml", `[{"id":"a","path":"config.yaml"}]`, "files[0].path"},
		{"unclean", `[{"id":"a","path":"./x.yaml"}]`, "files[0].path"},
		{"empty path", `[{"id":"a","path":""}]`, "files[0].path"},
		{"bad id upper", `[{"id":"Main","path":"x.yaml"}]`, "files[0].id"},
		{"bad id start", `[{"id":"1a","path":"x.yaml"}]`, "files[0].id"},
		{"bad id long", `[{"id":"` + strings.Repeat("a", 33) + `","path":"x.yaml"}]`, "files[0].id"},
		{"duplicate id", `[{"id":"a","path":"x.yaml"},{"id":"a","path":"y.yaml"}]`, "files[1].id"},
		{"too many", "[" + strings.Join(many, ",") + "]", "files[16]"},
	} {
		_, err := ParseManifest([]byte(head+`,"files":`+tc.files+`}`), "example")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to name %s", tc.name, err, tc.want)
		}
	}
}

// TestManifestCacheGen3Miss: an entry written under generation 3 (before the
// settings declaration) is a miss, so an add-on that now declares settings is
// asked again and the core sees them.
func TestManifestCacheGen3Miss(t *testing.T) {
	if manifestCacheGen < 4 {
		t.Fatalf("manifestCacheGen = %d, want at least 4 (settings added)", manifestCacheGen)
	}
	dirs := paths.Dirs{Cache: t.TempDir()}
	log := filepath.Join(t.TempDir(), "log")
	const withSettings = `{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}],"settings":[{"key":"work_root","type":"string"}]}`
	exe := loggedAddon(t, t.TempDir(), log, printfManifest(withSettings), "gen3")
	cache := filepath.Join(dirs.Cache, "manifests", "x.json")

	if _, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(b), fmt.Sprintf(`"cache":%d`, manifestCacheGen), `"cache":3`, 1)
	old = strings.Replace(old, `,"settings":[{"key":"work_root","type":"string"}]`, "", 1)
	if old == string(b) || strings.Contains(old, "settings") {
		t.Fatalf("could not age the entry to generation 3: %s", old)
	}
	if err := os.WriteFile(cache, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := logLines(t, log); n != 2 {
		t.Fatalf("the add-on ran %d times, want 2: a generation 3 entry must be a miss", n)
	}
	if len(m.Settings) != 1 || m.Settings[0].Key != "work_root" {
		t.Errorf("after the re-handshake settings = %v, want work_root", m.Settings)
	}
}

// TestManifestCacheGen4Miss: an entry written under generation 4 (before events)
// is a miss, so a listener that now declares events is asked again and the core
// sees them (a stale hit would make it deaf to every event until it was rebuilt).
func TestManifestCacheGen4Miss(t *testing.T) {
	if manifestCacheGen < 5 {
		t.Fatalf("manifestCacheGen = %d, want at least 5 (events added)", manifestCacheGen)
	}
	dirs := paths.Dirs{Cache: t.TempDir()}
	log := filepath.Join(t.TempDir(), "log")
	const withEvents = `{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}],"events":["repo.renamed"]}`
	exe := loggedAddon(t, t.TempDir(), log, printfManifest(withEvents), "gen4")
	cache := filepath.Join(dirs.Cache, "manifests", "x.json")

	if _, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(b), fmt.Sprintf(`"cache":%d`, manifestCacheGen), `"cache":4`, 1)
	old = strings.Replace(old, `,"events":["repo.renamed"]`, "", 1)
	if old == string(b) || strings.Contains(old, "events") {
		t.Fatalf("could not age the entry to generation 4: %s", old)
	}
	if err := os.WriteFile(cache, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest("x", exe, dirs, baseEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := logLines(t, log); n != 2 {
		t.Fatalf("the add-on ran %d times, want 2: a generation 4 entry must be a miss", n)
	}
	if len(m.Events) != 1 || m.Events[0] != "repo.renamed" {
		t.Errorf("after the re-handshake events = %v, want repo.renamed", m.Events)
	}
}

// TestParseManifestSettings: a settings declaration round-trips. It is only a
// hint, so a key the core could not safely write into config.yaml, an unknown
// type, a duplicate or an entry past the cap is dropped and the manifest stays
// valid, which keeps an add-on that declares something newer working (WR-06).
func TestParseManifestSettings(t *testing.T) {
	head := `{"protocol":1,"name":"example","version":"1","commands":[{"id":"go","default_name":"bm"}]`
	m, err := ParseManifest([]byte(head+`,"settings":[{"key":"work_root","type":"string"},{"key":"quiet_jump","type":"bool"},{"key":"columns","type":"list"}]}`), "example")
	if err != nil {
		t.Fatal(err)
	}
	want := []protocol.Setting{{Key: "work_root", Type: "string"}, {Key: "quiet_jump", Type: "bool"}, {Key: "columns", Type: "list"}}
	if len(m.Settings) != 3 || m.Settings[0] != want[0] || m.Settings[1] != want[1] || m.Settings[2] != want[2] {
		t.Errorf("Settings = %+v, want %+v", m.Settings, want)
	}
	// An absent declaration is the old behaviour.
	if m, err := ParseManifest([]byte(okManifest), "example"); err != nil || len(m.Settings) != 0 {
		t.Errorf("no settings: %v, %v", m.Settings, err)
	}

	var many []string
	for i := 0; i < protocol.MaxSettings+1; i++ {
		many = append(many, `{"key":"k`+strings.Repeat("a", i/26)+string(rune('a'+i%26))+`","type":"string"}`)
	}
	good := `{"key":"ok","type":"string"}`
	for _, tc := range []struct{ name, settings string }{
		{"upper", `{"key":"Bad","type":"string"}`},
		{"dot", `{"key":"a.b","type":"string"}`},
		{"colon", `{"key":"a: b","type":"string"}`},
		{"newline", `{"key":"a\nb","type":"string"}`},
		{"empty key", `{"key":"","type":"string"}`},
		{"digit first", `{"key":"1a","type":"string"}`},
		{"hyphen", `{"key":"a-b","type":"string"}`},
		{"too long", `{"key":"` + strings.Repeat("a", 65) + `","type":"string"}`},
		{"unknown type", `{"key":"a","type":"int"}`},
		{"missing type", `{"key":"a"}`},
		{"duplicate", `{"key":"ok","type":"bool"}`},
	} {
		m, err := ParseManifest([]byte(head+`,"settings":[`+good+`,`+tc.settings+`]}`), "example")
		if err != nil {
			t.Errorf("%s: err = %v, want the manifest kept", tc.name, err)
			continue
		}
		if len(m.Settings) != 1 || m.Settings[0] != (protocol.Setting{Key: "ok", Type: "string"}) {
			t.Errorf("%s: Settings = %+v, want only the usable entry", tc.name, m.Settings)
		}
	}
	// A declaration of nothing usable leaves none, and past the cap is cut.
	if m, err := ParseManifest([]byte(head+`,"settings":[{"key":"Bad","type":"string"}]}`), "example"); err != nil || len(m.Settings) != 0 {
		t.Errorf("only bad entries: %+v, %v", m.Settings, err)
	}
	if m, err := ParseManifest([]byte(head+`,"settings":[`+strings.Join(many, ",")+`]}`), "example"); err != nil || len(m.Settings) != protocol.MaxSettings {
		t.Errorf("too many: %d kept, %v, want %d", len(m.Settings), err, protocol.MaxSettings)
	}
	// Exactly MaxSettings is fine.
	if _, err := ParseManifest([]byte(head+`,"settings":[`+strings.Join(many[:protocol.MaxSettings], ",")+`]}`), "example"); err != nil {
		t.Errorf("%d settings: %v", protocol.MaxSettings, err)
	}
}

// TestParseManifestSettingSummary (D-30): a setting's summary is kept when it is
// one clean line of at most protocol.SettingSummaryMax runes; otherwise it is
// dropped and the setting stays, because the core writes it as a YAML comment.
func TestParseManifestSettingSummary(t *testing.T) {
	long := strings.Repeat("x", protocol.SettingSummaryMax+1)
	for _, tc := range []struct{ in, want string }{
		{"text on the label", "text on the label"},
		{"  padded  ", "padded"},
		{strings.Repeat("y", protocol.SettingSummaryMax), strings.Repeat("y", protocol.SettingSummaryMax)},
		{long, ""},
		{"two\nlines", ""},
		{"tab\there", ""},
		{"esc \x1b[31m", ""},
		{"line\u2028sep", ""},
		{"bom\ufeff", ""},
		// JSON decoding already turns invalid UTF-8 into U+FFFD, a harmless rune.
		{"bad \xff utf8", "bad \ufffd utf8"},
	} {
		js, _ := json.Marshal(tc.in)
		raw := `{"protocol":1,"name":"s","version":"1","commands":[{"id":"c","default_name":"c"}],` +
			`"settings":[{"key":"label","type":"string","summary":` + string(js) + `}]}`
		m, err := ParseManifest([]byte(raw), "s")
		if err != nil {
			t.Fatalf("summary %q: %v", tc.in, err)
		}
		if len(m.Settings) != 1 || m.Settings[0].Summary != tc.want {
			t.Errorf("summary %q: settings = %+v, want summary %q", tc.in, m.Settings, tc.want)
		}
	}
}
