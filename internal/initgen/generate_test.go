package initgen

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func gen(t *testing.T, cfg *string) (script, stderr string) {
	t.Helper()
	home := t.TempDir()
	conf := filepath.Join(home, "conf")
	if err := os.MkdirAll(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	if cfg != nil {
		if err := os.WriteFile(filepath.Join(conf, "config.yaml"), []byte(*cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var errb bytes.Buffer
	out := Generate(Options{
		Shell:    dialect.Bash,
		CorePath: "/opt/mw/bin/my-workspace",
		Getenv:   env(map[string]string{"HOME": home, "MW_CONFIG_DIR": conf, "TMPDIR": filepath.Join(home, "tmp")}),
		Stderr:   &errb,
	})
	return string(out), errb.String()
}

func TestGenerateDefaultEntry(t *testing.T) {
	script, stderr := gen(t, nil)
	if !strings.Contains(script, "function mw {") || stderr != "" {
		t.Fatalf("script %q stderr %q", script, stderr)
	}
}

func TestGenerateRenamedEntry(t *testing.T) {
	cfg := "schema: 1\ncore:\n  entry_name: ws\n"
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function ws {") || strings.Contains(script, "function mw {") || stderr != "" {
		t.Fatalf("script %q stderr %q", script, stderr)
	}
}

func TestGenerateEmptyConfigIsDefaults(t *testing.T) {
	cfg := ""
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function mw {") || stderr != "" {
		t.Fatalf("script %q stderr %q", script, stderr)
	}
}

// TestGenerateWarnsOnUnknownKeysAndMissingSchema: config problems that are not
// breakage reach stderr, one line each, and init still emits the script.
func TestGenerateWarnsOnUnknownKeysAndMissingSchema(t *testing.T) {
	cfg := "core:\n  colour: red\n"
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function mw {") {
		t.Fatalf("script %q", script)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 ||
		lines[0] != "my-workspace: config.yaml: schema: missing; assuming schema 1" ||
		lines[1] != "my-workspace: config.yaml line 2: core.colour: unknown key, ignored" {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestGenerateInvalidEntrySkipsFunctionAndWarnsOnce(t *testing.T) {
	cfg := "schema: 1\ncore:\n  entry_name: 1ws\n"
	script, stderr := gen(t, &cfg)
	if script != "" {
		t.Fatalf("script not empty: %q", script)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "my-workspace: config.yaml: core.entry_name: ") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestGenerateBrokenConfigNoCacheEmitsEntryOnly(t *testing.T) {
	cfg := "core: [\n"
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function mw {") {
		t.Fatalf("script %q", script)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "my-workspace: config.yaml line ") ||
		!strings.Contains(stderr, "no cached init, only the entry function was registered") {
		t.Fatalf("stderr = %q", stderr)
	}
}

// TestGenerateReplaysLastGood: a good generation writes the per-shell snapshot;
// after config.yaml breaks, the same script is replayed with one line-numbered
// warning, ReadLastGood returns the effective config, and the broken run writes
// nothing.
func TestGenerateReplaysLastGood(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, "conf")
	if err := os.MkdirAll(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(cfg string) (string, string) {
		if err := os.WriteFile(filepath.Join(conf, "config.yaml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		var errb bytes.Buffer
		out := Generate(Options{
			Shell:    dialect.Bash,
			CorePath: "/opt/mw/bin/my-workspace",
			Getenv:   env(map[string]string{"HOME": home, "MW_CONFIG_DIR": conf, "TMPDIR": filepath.Join(home, "tmp")}),
			Stderr:   &errb,
		})
		return string(out), errb.String()
	}
	good, stderr := run("schema: 1\ncore:\n  entry_name: ws\n")
	if stderr != "" || !strings.Contains(good, "function ws {") {
		t.Fatalf("good run: script %q stderr %q", good, stderr)
	}
	cache := filepath.Join(home, ".cache", "my-workspace")
	lg, path, err := ReadLastGood(cache, dialect.Bash)
	if err != nil {
		t.Fatalf("ReadLastGood: %v", err)
	}
	if lg.Script != good || lg.Config.Core.EntryName != "ws" || path != filepath.Join(cache, "init-last-good-bash.json") {
		t.Fatalf("snapshot = %+v at %s", lg, path)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode: %v, %v", fi, err)
	}
	// Another shell has no snapshot.
	if _, _, err := ReadLastGood(cache, dialect.Fish); err == nil {
		t.Fatal("fish snapshot exists")
	}

	before, _ := os.ReadFile(path)
	replayed, stderr := run("core: [\n")
	if replayed != good {
		t.Fatalf("replayed script %q, want %q", replayed, good)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "config.yaml line ") ||
		!strings.Contains(stderr, "using last good init from "+path) {
		t.Fatalf("stderr = %q", stderr)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("a broken run rewrote the snapshot")
	}
}

func TestReadLastGoodRejectsUnusable(t *testing.T) {
	cache := t.TempDir()
	path := filepath.Join(cache, "init-last-good-bash.json")
	for name, body := range map[string]string{
		"garbage":      "not json",
		"empty script": `{"config":{},"script":""}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadLastGood(cache, dialect.Bash); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestGenerateNoHomeStillEmitsEntry(t *testing.T) {
	var errb bytes.Buffer
	out := Generate(Options{Shell: dialect.Bash, CorePath: "/c", Getenv: env(map[string]string{"TMPDIR": t.TempDir()}), Stderr: &errb})
	if !strings.Contains(string(out), "function mw {") {
		t.Fatalf("script %q", out)
	}
	if strings.Count(errb.String(), "\n") != 1 || !strings.Contains(errb.String(), "HOME") {
		t.Fatalf("stderr = %q", errb.String())
	}
}

// ---- Plan 01-09: kill switch, panic proofing, determinism, ordering, GC --------

// fixture is a hermetic HOME with explicit config, cache and temp dirs.
type fixture struct {
	t                      *testing.T
	home, conf, cache, tmp string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	f := &fixture{t: t, home: home,
		conf:  filepath.Join(home, "conf"),
		cache: filepath.Join(home, "cache"),
		tmp:   filepath.Join(home, "tmp"),
	}
	for _, d := range []string{f.conf, f.tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fixture) writeConfig(body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.conf, "config.yaml"), []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) generate(extra map[string]string) (script, stderr string) {
	f.t.Helper()
	m := map[string]string{
		"HOME": f.home, "MW_CONFIG_DIR": f.conf, "MW_CACHE_DIR": f.cache, "TMPDIR": f.tmp,
	}
	for k, v := range extra {
		m[k] = v
	}
	var errb bytes.Buffer
	out := Generate(Options{
		Shell:    dialect.Bash,
		CorePath: "/opt/mw/bin/my-workspace",
		Getenv:   env(m),
		Stderr:   &errb,
	})
	return string(out), errb.String()
}

type loaderFn = func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning)

// withLoader swaps the add-on loading seam for the duration of the test.
func withLoader(t *testing.T, fn loaderFn) {
	t.Helper()
	old := loadAddonsFn
	loadAddonsFn = fn
	t.Cleanup(func() { loadAddonsFn = old })
}

func fakeAddon(name string, cmds ...string) loadedAddon {
	a := loadedAddon{Name: name}
	for _, c := range cmds {
		a.Manifest.Commands = append(a.Manifest.Commands, protocol.Command{ID: c, DefaultName: name + c})
	}
	v := name
	a.InitDirectives = []protocol.Directive{{Op: protocol.OpExport, Name: "MW_" + strings.ToUpper(name) + "_X", Value: &v}}
	return a
}

func countFunctions(script string) int { return strings.Count(script, "function ") }

func TestGenerateKillSwitch(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		t.Error("kill switch still loaded add-ons")
		return nil, nil
	})
	for _, v := range []string{"1", "yes", "true", " "} {
		f := newFixture(t)
		f.writeConfig("core: [\n") // would warn if it were read
		script, stderr := f.generate(map[string]string{"MW_DISABLE": v})
		if script != "" || stderr != "" {
			t.Fatalf("MW_DISABLE=%q: script %q stderr %q", v, script, stderr)
		}
		if _, err := os.Stat(f.cache); err == nil {
			t.Fatalf("MW_DISABLE=%q touched the cache dir", v)
		}
	}
	// "0" and empty behave as unset.
	for _, v := range []string{"0", ""} {
		withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) { return nil, nil })
		f := newFixture(t)
		script, stderr := f.generate(map[string]string{"MW_DISABLE": v})
		if countFunctions(script) != 1 || stderr != "" {
			t.Fatalf("MW_DISABLE=%q: script %q stderr %q", v, script, stderr)
		}
	}
}

func TestGeneratePanic(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		panic("boom")
	})
	f := newFixture(t)
	f.writeConfig("core:\n  entry_name: ws\n") // no schema: one warning before the panic
	script, stderr := f.generate(nil)
	// The entry-only script uses the DEFAULT entry name, not the configured one.
	if countFunctions(script) != 1 || !strings.Contains(script, "function mw {") {
		t.Fatalf("script %q", script)
	}
	want := "my-workspace: internal error while generating init (boom); only the entry function was registered\n"
	if !strings.HasSuffix(stderr, want) {
		t.Fatalf("stderr = %q, want suffix %q", stderr, want)
	}
	if !strings.Contains(stderr, "schema: missing") {
		t.Fatalf("warnings gathered before the panic were lost: %q", stderr)
	}
	if _, err := os.Stat(f.cache); err == nil {
		t.Fatal("a panicking generation wrote a snapshot")
	}
}

func TestGeneratePanicValueIsOneLine(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		panic("a\nb")
	})
	_, stderr := newFixture(t).generate(nil)
	if strings.Count(stderr, "\n") != 1 {
		t.Fatalf("stderr spans lines: %q", stderr)
	}
}

// TestGenerateDeterministic: the same add-ons and settings give byte-identical
// script and warnings whatever order the YAML keys are written in and whatever
// order the loader hands the add-ons back (Go map iteration order).
func TestGenerateDeterministic(t *testing.T) {
	orders := [][]string{{"zeta", "alpha", "mid"}, {"mid", "zeta", "alpha"}, {"alpha", "mid", "zeta"}}
	cfgs := []string{
		"schema: 1\ncore:\n  entry_name: ws\naddons:\n  zeta:\n    enabled: true\n    commands:\n      go: \"9bad\"\n      stay: zs\n  alpha:\n    enabled: true\n    commands:\n      go: \"8bad\"\n  mid:\n    enabled: true\n",
		"addons:\n  mid:\n    enabled: true\n  alpha:\n    commands:\n      go: \"8bad\"\n    enabled: true\n  zeta:\n    commands:\n      stay: zs\n      go: \"9bad\"\n    enabled: true\ncore:\n  entry_name: ws\nschema: 1\n",
		"schema: 1\naddons:\n  alpha: {commands: {go: \"8bad\"}, enabled: true}\n  zeta: {enabled: true, commands: {stay: zs, go: \"9bad\"}}\n  mid: {enabled: true}\ncore: {entry_name: ws}\n",
	}
	var wantScript, wantErr string
	for i := range cfgs {
		order := orders[i]
		withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
			var as []loadedAddon
			var ws []diag.Warning
			for _, n := range order {
				as = append(as, fakeAddon(n, "go", "stay"))
				ws = append(ws, diag.Warning{Source: "addons." + n, Msg: "note; ignored"})
			}
			return as, ws
		})
		f := newFixture(t)
		f.writeConfig(cfgs[i])
		script, stderr := f.generate(nil)
		if i == 0 {
			wantScript, wantErr = script, stderr
			names := []string{}
			for _, l := range strings.Split(script, "\n") {
				if strings.HasPrefix(l, "function ") {
					names = append(names, strings.Fields(l)[1])
				}
			}
			if len(names) == 0 || names[0] != "ws" || !sort.StringsAreSorted(names[1:]) {
				t.Fatalf("functions %v: want the entry first, then sorted", names)
			}
			ex := strings.Index(script, "MW_ALPHA_X")
			ey := strings.Index(script, "MW_MID_X")
			ez := strings.Index(script, "MW_ZETA_X")
			if !(ex >= 0 && ex < ey && ey < ez) {
				t.Fatalf("init directives not in add-on name order:\n%s", script)
			}
			continue
		}
		if script != wantScript {
			t.Fatalf("config %d: script differs\n got: %q\nwant: %q", i, script, wantScript)
		}
		if stderr != wantErr {
			t.Fatalf("config %d: warnings differ\n got: %q\nwant: %q", i, stderr, wantErr)
		}
	}
}

// TestGenerateWarningOrder: config warnings by line, then add-on warnings by
// add-on name, then name-validation warnings by config path.
func TestGenerateWarningOrder(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		return []loadedAddon{fakeAddon("zeta", "go"), fakeAddon("alpha", "go")},
			[]diag.Warning{
				{Source: "addons.zeta", Msg: "zeta problem; add-on skipped"},
				{Source: "addons.alpha", Msg: "alpha problem; add-on skipped"},
			}
	})
	f := newFixture(t)
	f.writeConfig("" +
		"core:\n" + // 1
		"  entry_name: 1ws\n" + // 2 (a name warning, reported with the names)
		"  colour: red\n" + // 3
		"extra: 1\n" + // 4
		"addons:\n" + // 5
		"  zeta:\n" +
		"    enabled: true\n" +
		"    commands:\n" +
		"      go: 2bad\n" +
		"  alpha:\n" +
		"    enabled: true\n" +
		"    commands:\n" +
		"      go: 3bad\n")
	_, stderr := f.generate(nil)
	var got []string
	for _, l := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
		got = append(got, l)
	}
	want := []string{
		"my-workspace: config.yaml: schema: missing; assuming schema 1",
		"my-workspace: config.yaml line 3: core.colour: unknown key, ignored",
		"my-workspace: config.yaml line 4: extra: unknown key, ignored",
		"my-workspace: addons.alpha: alpha problem; add-on skipped",
		"my-workspace: addons.zeta: zeta problem; add-on skipped",
		"my-workspace: config.yaml: addons.alpha.commands.go: invalid name \"3bad\"; function skipped",
		"my-workspace: config.yaml: addons.zeta.commands.go: invalid name \"2bad\"; function skipped",
		"my-workspace: config.yaml: core.entry_name: invalid name \"1ws\"; entry function not defined",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("warning order\n got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestGenerateNoConfig(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) { return nil, nil })
	f := newFixture(t) // no config.yaml
	script, stderr := f.generate(nil)
	if countFunctions(script) != 1 || !strings.Contains(script, "function mw {") || stderr != "" {
		t.Fatalf("script %q stderr %q", script, stderr)
	}
}

// listing is a stable description of everything under dir: relative path, mode,
// size and mtime.
func listing(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, rel+" "+fi.Mode().String()+" "+fi.ModTime().String()+" "+string(rune('0'+fi.Size()%10)))
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// TestGenerateNoConfigWrites: Generate never creates or modifies anything under
// the config dir, with or without a config.yaml there (D-09).
func TestGenerateNoConfigWrites(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) { return nil, nil })
	t.Run("existing empty dir", func(t *testing.T) {
		f := newFixture(t)
		before := listing(t, f.conf)
		f.generate(nil)
		if after := listing(t, f.conf); after != before {
			t.Fatalf("config dir changed\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})
	t.Run("with config.yaml", func(t *testing.T) {
		f := newFixture(t)
		f.writeConfig("schema: 1\n")
		before := listing(t, f.conf)
		f.generate(nil)
		if after := listing(t, f.conf); after != before {
			t.Fatalf("config dir changed\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})
	t.Run("missing dir stays missing", func(t *testing.T) {
		f := newFixture(t)
		if err := os.RemoveAll(f.conf); err != nil {
			t.Fatal(err)
		}
		f.generate(nil)
		if _, err := os.Stat(f.conf); err == nil {
			t.Fatal("init created the config dir")
		}
	})
}

// TestGenerateGCsStaleDirectiveFiles: init removes the user's own directive temp
// files (mw.XXXXXXXX, mw.addon.<n>) older than the GC age from the directive temp
// dir and leaves everything else alone, including unrelated mw.* files (CR-01).
func TestGenerateGCsStaleDirectiveFiles(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) { return nil, nil })
	f := newFixture(t)
	touch := func(name string, age time.Duration) string {
		p := filepath.Join(f.tmp, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return p
	}
	veryOld := tempGCAge + time.Hour
	stale, staleAddon := touch("mw.Ab3dE9xZ", veryOld), touch("mw.addon.123456", veryOld)
	fresh, foreign := touch("mw.Fr3shAbc", time.Hour), touch("other.stale", veryOld)
	// Unrelated files that merely share the mw. prefix must survive (CR-01).
	unrelated := []string{touch("mw.log", veryOld), touch("mw.sock", veryOld), touch("mw.conf", veryOld), touch("mw.addon.notdigits", veryOld)}
	// A file in the right shape but not 0600 is not one of ours.
	wrongMode := touch("mw.Mode0644", veryOld)
	if err := os.Chmod(wrongMode, 0o644); err != nil {
		t.Fatal(err)
	}
	unrelated = append(unrelated, wrongMode)
	// The functions fall back from XDG_RUNTIME_DIR to TMPDIR, so init sweeps both:
	// a stale directive file in either is removed, and non-matching files in
	// either are left alone (WR-01).
	run := filepath.Join(f.home, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	staleRun := filepath.Join(run, "mw.Run3Stl9")
	if err := os.WriteFile(staleRun, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-veryOld)
	if err := os.Chtimes(staleRun, old, old); err != nil {
		t.Fatal(err)
	}
	f.generate(map[string]string{"XDG_RUNTIME_DIR": run})
	for _, p := range []string{stale, staleAddon, staleRun} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("stale directive temp file %s survived init", p)
		}
	}
	for _, p := range append([]string{fresh, foreign}, unrelated...) {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("init removed %s: %v", p, err)
		}
	}
}

// TestGenerateKeepsSnapshotAfterAddonFailure: a generation that skipped an
// enabled add-on (for example a transient handshake failure) must not replace
// the last good snapshot, or the add-on's function would be missing from every
// later replay until the next good init.
func TestGenerateKeepsSnapshotAfterAddonFailure(t *testing.T) {
	f := newFixture(t)
	f.writeConfig("schema: 1\naddons:\n  alpha:\n    enabled: true\n")
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		return []loadedAddon{fakeAddon("alpha", "go")}, nil
	})
	good, stderr := f.generate(nil)
	if stderr != "" || !strings.Contains(good, "function alphago {") {
		t.Fatalf("good run: %q / %q", good, stderr)
	}
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		return nil, []diag.Warning{{Source: "addons.alpha", Msg: "manifest handshake failed: timeout; add-on skipped"}}
	})
	degraded, _ := f.generate(nil)
	if strings.Contains(degraded, "alphago") {
		t.Fatalf("degraded run still defines the add-on function: %q", degraded)
	}
	lg, _, err := ReadLastGood(f.cache, dialect.Bash)
	if err != nil || lg.Script != good {
		t.Fatalf("snapshot was replaced by the degraded run: %v\n%q", err, lg.Script)
	}
}

// TestWrapInitStable (WRAP-01, WRAP-02 ordering edge): init output with the rbt and
// example add-ons is byte-identical across two runs and whatever order the loader
// hands the add-ons back, in override and in side-by-side mode, and lists the
// functions sorted by name.
func TestWrapInitStable(t *testing.T) {
	for _, tc := range []struct {
		name, cfg string
		want      []string
	}{
		{"override", "schema: 1\naddons:\n  example:\n    enabled: true\n  rbt:\n    enabled: true\n",
			[]string{"bm", "rbt", "rbt-ordinary", "review"}},
		{"side-by-side", "schema: 1\naddons:\n  rbt:\n    enabled: true\n    wraps:\n      rbt:\n        mode: side-by-side\n  example:\n    enabled: true\n",
			[]string{"bm", "rbt-enhanced", "review"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var first string
			for i, order := range [][]loadedAddon{
				{rbtLike(), exampleAddon()}, {rbtLike(), exampleAddon()}, {exampleAddon(), rbtLike()},
			} {
				order := order
				withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
					return order, nil
				})
				f := newFixture(t)
				f.writeConfig(tc.cfg)
				script, stderr := f.generate(nil)
				if stderr != "" {
					t.Fatalf("run %d: unexpected warnings %q", i, stderr)
				}
				if i == 0 {
					first = script
					var names []string
					for _, l := range strings.Split(script, "\n") {
						if strings.HasPrefix(l, "function ") && !strings.HasPrefix(l, "function mw ") && !strings.HasPrefix(l, "function __mw") {
							names = append(names, strings.Fields(l)[1])
						}
					}
					if strings.Join(names, ",") != strings.Join(tc.want, ",") {
						t.Fatalf("functions = %v, want %v\n%s", names, tc.want, script)
					}
					continue
				}
				if script != first {
					t.Fatalf("run %d: init text differs from the first run\n got: %q\nwant: %q", i, script, first)
				}
			}
		})
	}
}
