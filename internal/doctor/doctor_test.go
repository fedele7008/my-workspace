package doctor

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/rchook"
)

const testCore = "/opt/mw/bin/my-workspace"

// fixture is an isolated HOME with its own config, state, cache and add-on dirs
// under it and a PATH of one directory the test fills.
type fixture struct {
	t    *testing.T
	home string
	bin  string
	vars map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, "pathbin")
	for _, d := range []string{bin, filepath.Join(home, "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &fixture{t: t, home: home, bin: bin, vars: map[string]string{
		"HOME":          home,
		"MW_CONFIG_DIR": filepath.Join(home, "config"),
		"MW_STATE_DIR":  filepath.Join(home, "state"),
		"MW_CACHE_DIR":  filepath.Join(home, "cache"),
		"MW_ADDON_DIR":  filepath.Join(home, "addons"),
		"PATH":          bin,
	}}
}

func (f *fixture) env() Env {
	return Env{
		Getenv:      func(k string) string { return f.vars[k] },
		CorePath:    testCore,
		CoreVersion: "test",
		StatTimeout: 2 * time.Second,
	}
}

func (f *fixture) run() []Check { return Run(f.env()) }

func (f *fixture) write(path, body string, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) config(body string) {
	f.write(filepath.Join(f.vars["MW_CONFIG_DIR"], "config.yaml"), body, 0o600)
}

// shells puts executable stubs named like the shells on PATH; they never run.
func (f *fixture) shells(names ...string) {
	for _, n := range names {
		f.write(filepath.Join(f.bin, n), "#!/bin/sh\n", 0o755)
	}
}

// hook writes the managed block for sh into its rc file, for the current core.
func (f *fixture) hook(sh dialect.Shell) {
	f.t.Helper()
	getenv := f.env().Getenv
	ref, err := rchook.CoreRef(sh, testCore, getenv)
	if err != nil {
		f.t.Fatal(err)
	}
	target, err := rchook.TargetFor(sh, getenv)
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(target, rchook.Block(sh, ref), 0o644)
}

// addon writes a POSIX sh add-on whose manifest is the given JSON.
func (f *fixture) addon(name, manifest string) {
	script := "#!/bin/sh\ncase \"$1\" in\n__manifest) printf '%s\\n' '" + manifest + "' ;;\nesac\n"
	f.write(filepath.Join(f.vars["MW_ADDON_DIR"], "my-workspace-"+name), script, 0o755)
}

func find(cs []Check, sub string) (Check, bool) {
	for _, c := range cs {
		if strings.Contains(c.Message, sub) {
			return c, true
		}
	}
	return Check{}, false
}

func TestExitCode(t *testing.T) {
	ok, warn, bad := Check{Status: OK}, Check{Status: Warn}, Check{Status: Error}
	for _, tc := range []struct {
		name string
		cs   []Check
		want int
	}{
		{"no checks", nil, 0},
		{"all ok", []Check{ok, ok}, 0},
		{"warning", []Check{ok, warn}, 1},
		{"error", []Check{ok, bad}, 3},
		{"error wins over warning", []Check{warn, bad, warn}, 3},
	} {
		if got := ExitCode(tc.cs); got != tc.want {
			t.Errorf("%s: ExitCode = %d, want %d", tc.name, got, tc.want)
		}
		if ExitCode(tc.cs) == 2 {
			t.Errorf("%s: exit 2 belongs to usage errors", tc.name)
		}
	}
}

func TestRenderText(t *testing.T) {
	cs := []Check{
		{Section: "Shell hook", Status: OK, Message: "bash: hook installed in ~/.bashrc"},
		{Section: "Shell hook", Status: Warn, Message: "zsh: no hook in ~/.zshrc", Fix: "my-workspace hook install zsh"},
		{Section: "Config", Status: Error, Message: "config.yaml line 3: bad", Fix: "edit /c/config.yaml line 3"},
	}
	var b bytes.Buffer
	RenderText(&b, cs, false)
	want := "Shell hook\n" +
		"  ✓ bash: hook installed in ~/.bashrc\n" +
		"  ! zsh: no hook in ~/.zshrc\n" +
		"    fix: my-workspace hook install zsh\n" +
		"\n" +
		"Config\n" +
		"  ✗ config.yaml line 3: bad\n" +
		"    fix: edit /c/config.yaml line 3\n" +
		"\n" +
		"1 ok, 1 warning, 1 error\n"
	if b.String() != want {
		t.Errorf("RenderText:\n%q\nwant\n%q", b.String(), want)
	}
	if strings.Contains(b.String(), "\x1b") {
		t.Errorf("colourless output holds an escape byte")
	}

	b.Reset()
	RenderText(&b, append(cs, Check{Section: "Config", Status: Warn, Message: "w", Fix: "f"}), false)
	if !strings.HasSuffix(b.String(), "1 ok, 2 warnings, 1 error\n") {
		t.Errorf("plural totals wrong: %q", b.String())
	}

	b.Reset()
	RenderText(&b, cs, true)
	for _, want := range []string{"\x1b[32m✓\x1b[0m bash", "\x1b[33m!\x1b[0m zsh", "\x1b[31m✗\x1b[0m config.yaml"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("coloured output lacks %q: %q", want, b.String())
		}
	}
	if strings.Contains(b.String(), "\x1b[32mbash") {
		t.Errorf("only the mark may be coloured")
	}
}

// TestRenderTextWith: the marks come from the set the caller resolved (D-24),
// and with colour the SGR wraps only the mark.
func TestRenderTextWith(t *testing.T) {
	cs := []Check{
		{Section: "S", Status: OK, Message: "msg"},
		{Section: "S", Status: Warn, Message: "msg", Fix: "f"},
		{Section: "S", Status: Error, Message: "msg", Fix: "f"},
	}
	ascii := MarksFrom(config.ResolveSymbols(config.SymbolsASCII, func(string) string { return "" }))
	var b bytes.Buffer
	RenderTextWith(&b, cs, false, ascii)
	for _, want := range []string{"  ok msg\n", "  ! msg\n", "  x msg\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("ascii report lacks %q:\n%s", want, b.String())
		}
	}
	if strings.ContainsAny(b.String(), "✓✗") {
		t.Errorf("ascii report holds a unicode mark:\n%s", b.String())
	}

	b.Reset()
	RenderTextWith(&b, cs, true, ascii)
	for _, want := range []string{"\x1b[32mok\x1b[0m msg", "\x1b[33m!\x1b[0m msg", "\x1b[31mx\x1b[0m msg"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("coloured ascii report lacks %q:\n%q", want, b.String())
		}
	}

	// RenderText keeps the unicode marks for existing callers.
	var plain, with bytes.Buffer
	RenderText(&plain, cs, false)
	RenderTextWith(&with, cs, false, MarksFrom(config.ResolveSymbols(config.SymbolsUnicode, func(string) string { return "" })))
	if plain.String() != with.String() {
		t.Errorf("RenderText differs from the unicode set:\n%q\n%q", plain.String(), with.String())
	}
}

func TestRenderJSON(t *testing.T) {
	cs := []Check{
		{ID: "hook.bash", Section: "Shell hook", Status: OK, Message: "bash: a<b & c"},
		{ID: "addons.problem", Section: "Add-ons", Addon: "notes", Status: Error, Message: "notes: not found", Fix: "install it"},
	}
	var b bytes.Buffer
	if err := RenderJSON(&b, cs); err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	var got []map[string]any
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatalf("not a JSON array: %v\n%s", err, b.String())
	}
	if len(got) != 2 {
		t.Fatalf("%d objects, want 2", len(got))
	}
	keys := func(m map[string]any) string {
		var ks []string
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return strings.Join(ks, ",")
	}
	if k := keys(got[0]); k != "id,message,section,status" {
		t.Errorf("ok check keys = %s (fix and addon are omitted when empty)", k)
	}
	if k := keys(got[1]); k != "addon,fix,id,message,section,status" {
		t.Errorf("error check keys = %s", k)
	}
	if got[0]["status"] != "ok" || got[1]["status"] != "error" {
		t.Errorf("statuses = %v, %v", got[0]["status"], got[1]["status"])
	}
	if !strings.Contains(b.String(), "a<b & c") {
		t.Errorf("HTML escaping is on: %s", b.String())
	}
	b.Reset()
	if err := RenderJSON(&b, nil); err != nil || strings.TrimSpace(b.String()) != "[]" {
		t.Errorf("no checks must render [], got %q (%v)", b.String(), err)
	}
}

// TestDoctorPathScanTimesOut: a PATH directory that never answers costs one
// warning and about StatTimeout, never a hang (T-03-32).
func TestDoctorPathScanTimesOut(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	env := f.env()
	env.StatTimeout = 150 * time.Millisecond
	env.statDir = func(dir, name string) (string, bool) { <-release; return "", false }

	start := time.Now()
	cs := Run(env)
	if d := time.Since(start); d > env.StatTimeout+time.Second {
		t.Fatalf("Run took %v with a blocked PATH entry", d)
	}
	n := 0
	for _, c := range cs {
		if strings.Contains(c.Message, "did not answer") {
			n++
			if c.Status != Warn || !strings.Contains(c.Fix, "check what is mounted at "+f.bin) {
				t.Errorf("timeout check = %+v", c)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d did-not-answer warnings, want 1: %+v", n, cs)
	}
}

// TestDoctorNamesAreCaseSensitive: names are compared byte for byte; RJ on PATH
// does not shadow rj.
func TestDoctorNamesAreCaseSensitive(t *testing.T) {
	f := newFixture(t)
	f.shells("bash")
	f.config("schema: 1\ncore:\n  entry_name: rj\n")
	env := f.env()
	env.statDir = func(dir, name string) (string, bool) {
		if name == "RJ" || name == "bash" {
			return filepath.Join(dir, name), true
		}
		return "", false
	}
	if _, ok := find(Run(env), "rj shadows"); ok {
		t.Errorf("RJ on PATH was reported as shadowed by rj")
	}
	env.statDir = func(dir, name string) (string, bool) {
		if name == "rj" || name == "bash" {
			return filepath.Join(dir, name), true
		}
		return "", false
	}
	c, ok := find(Run(env), "rj shadows")
	if !ok || c.Status != Warn || !strings.Contains(c.Fix, "core.entry_name") {
		t.Errorf("rj on PATH was not reported: %+v", c)
	}
}

// TestDoctorSanitizesOutput: a control character in a path prints as nothing a
// terminal acts on, in text and in JSON (T-03-33).
func TestDoctorSanitizesOutput(t *testing.T) {
	f := newFixture(t)
	hostile := filepath.Join(f.home, "cfg\x1b[31mred\x07")
	f.vars["MW_CONFIG_DIR"] = hostile
	cs := f.run()
	if _, ok := find(cs, "config.yaml not found in "); !ok {
		t.Fatalf("no config check: %+v", cs)
	}
	var text, js bytes.Buffer
	RenderText(&text, cs, false)
	if err := RenderJSON(&js, cs); err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		for _, s := range []string{c.Message, c.Fix, c.ID, c.Section, c.Addon} {
			if strings.ContainsAny(s, "\x1b\x07\r") {
				t.Errorf("unsanitised string in %+v", c)
			}
		}
	}
	if strings.ContainsAny(text.String(), "\x1b\x07") {
		t.Errorf("text output holds a control byte: %q", text.String())
	}
	if strings.ContainsAny(js.String(), "\x1b\x07") || strings.Contains(js.String(), `\u001b`) {
		t.Errorf("JSON output holds a control character: %q", js.String())
	}
}

// withSection registers a section for one test and removes it afterwards.
func withSection(t *testing.T, s Section) {
	t.Helper()
	regMu.Lock()
	saved := append([]Section(nil), registry...)
	registry = append(registry, s)
	regMu.Unlock()
	t.Cleanup(func() {
		regMu.Lock()
		registry = saved
		regMu.Unlock()
	})
}

// TestDoctorEveryProblemHasFix (D-18): no `!` or `✗` line without a fix. The
// backstop fills a blank one, and every problem the core and Names sections can
// raise names its own fix instead of the backstop.
func TestDoctorEveryProblemHasFix(t *testing.T) {
	t.Run("backstop", func(t *testing.T) {
		withSection(t, Section{Name: "Test", Order: 99, Run: func(Env, *State) []Check {
			return []Check{
				{ID: "t.addon", Addon: "notes", Status: Warn, Message: "backstop-addon"},
				{ID: "t.core", Status: Error, Message: "backstop-core", Fix: "  "},
				{ID: "t.ok", Status: OK, Message: "backstop-ok"},
			}
		}})
		cs := newFixture(t).run()
		a, _ := find(cs, "backstop-addon")
		c, _ := find(cs, "backstop-core")
		if a.Fix != "run my-workspace addons to check add-on notes" {
			t.Errorf("add-on backstop fix = %q", a.Fix)
		}
		if c.Fix != fallbackCoreFix || !strings.HasPrefix(c.Fix, "my-workspace doctor --json (this check has no fix hint yet") {
			t.Errorf("core backstop fix = %q", c.Fix)
		}
		if z, _ := find(cs, "backstop-ok"); z.Fix != "" {
			t.Errorf("an ok check got a fix: %q", z.Fix)
		}
	})

	loginBashSetup := func(f *fixture) { f.shells("bash"); f.hook(dialect.Bash) }
	cases := []struct {
		name  string
		want  string // a message that must appear, so the case is not vacuous
		setup func(f *fixture)
	}{
		{"no shell on PATH", "none of bash, zsh, fish found on PATH", func(f *fixture) {}},
		{"missing hook", "bash: no hook in", func(f *fixture) { f.shells("bash", "zsh") }},
		{"stale block", "hook block in", func(f *fixture) {
			f.shells("bash")
			target, _ := rchook.TargetFor(dialect.Bash, f.env().Getenv)
			f.write(target, rchook.Block(dialect.Bash, "/old/my-workspace"), 0o644)
		}},
		{"missing snapshot", "no init snapshot yet", loginBashSetup},
		{"stale snapshot", "init output changed", func(f *fixture) {
			loginBashSetup(f)
			f.write(filepath.Join(f.vars["MW_CACHE_DIR"], "init-last-good-bash.json"), `{"config":{},"script":"old"}`, 0o600)
		}},
		{"missing config", "config.yaml not found", func(f *fixture) {}},
		{"broken config", "config.yaml line", func(f *fixture) { f.config("schema: 1\ncore:\n\tentry_name: ws\n") }},
		{"load warning", "unknown key", func(f *fixture) { f.config("schema: 1\ncore:\n  colour: red\n") }},
		{"MW_DISABLE", "MW_DISABLE is set", func(f *fixture) { f.vars["MW_DISABLE"] = "1" }},
		{"ghost add-on", "ghost: ", func(f *fixture) { f.config("schema: 1\naddons:\n  ghost:\n    enabled: true\n") }},
		{"PATH shadow", "mw shadows", func(f *fixture) { f.shells("mw") }},
		{"rc alias", "mw is also an alias", func(f *fixture) {
			f.shells("bash")
			f.write(filepath.Join(f.home, ".bashrc"), "alias mw='echo'\n", 0o644)
		}},
		{"dropped name", "the function is not defined", func(f *fixture) { f.config("schema: 1\ncore:\n  entry_name: cd\n") }},
		{"missing wrap target", "wraps mw-no-such-tool", func(f *fixture) {
			f.addon("wrapper", `{"protocol":1,"name":"wrapper","version":"1","commands":[{"id":"go","default_name":"wgo"}],"wraps":[{"command":"mw-no-such-tool"}]}`)
			f.config("schema: 1\naddons:\n  wrapper:\n    enabled: true\n")
		}},
		{"login bash", "login bash shells read", loginBashSetup},
		{"HOME unset", "HOME is not set", func(f *fixture) { f.vars["HOME"] = "" }},
		{"HOME relative", "is not an absolute path", func(f *fixture) { f.vars["HOME"] = "rel/home" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			cs := f.run()
			if _, ok := find(cs, tc.want); !ok {
				t.Fatalf("no check mentions %q: %+v", tc.want, cs)
			}
			for _, c := range cs {
				if c.Status == OK {
					continue
				}
				if strings.TrimSpace(c.Fix) == "" || c.Fix == fallbackCoreFix || strings.HasPrefix(c.Fix, fallbackAddonFix) {
					t.Errorf("%s %q has no fix of its own: %q", c.Status, c.Message, c.Fix)
				}
			}
		})
	}
}

// treeHash lists path, mode and content hash of everything under root.
func treeHash(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		sum := "dir"
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		lines = append(lines, fmt.Sprintf("%s %o %s", rel, info.Mode().Perm(), sum))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(dropEmulatorCache(lines), "\n")
}

// dropEmulatorCache removes the lines of .cache/rosetta, which the amd64
// emulator of an arm64 Docker engine creates under HOME the first time an
// amd64 binary runs there, and of .cache when nothing else is in it. Neither is
// written by doctor (phase 02 deferred item, unblocked in 04.2-12).
func dropEmulatorCache(lines []string) []string {
	var out []string
	otherCache := false
	for _, l := range lines {
		rel, _, _ := strings.Cut(l, " ")
		switch {
		case rel == ".cache/rosetta" || strings.HasPrefix(rel, ".cache/rosetta/"):
			continue
		case strings.HasPrefix(rel, ".cache/"):
			otherCache = true
		}
		out = append(out, l)
	}
	if otherCache {
		return out
	}
	kept := out[:0]
	for _, l := range out {
		if rel, _, _ := strings.Cut(l, " "); rel != ".cache" {
			kept = append(kept, l)
		}
	}
	return kept
}

// TestDoctorChangesNothing: a full run, with an add-on to load, a hook, a stale
// snapshot and an alias, leaves every byte of HOME and the config, state and
// cache dirs as it was: no snapshot, no manifest cache, no rc edit (T-03-31).
func TestDoctorChangesNothing(t *testing.T) {
	f := newFixture(t)
	f.shells("bash", "zsh", "fish")
	f.hook(dialect.Bash)
	f.addon("wrapper", `{"protocol":1,"name":"wrapper","version":"1","commands":[{"id":"go","default_name":"wgo"}],"wraps":[{"command":"mw-no-such-tool"}]}`)
	f.config("schema: 1\naddons:\n  wrapper:\n    enabled: true\n")
	f.write(filepath.Join(f.vars["MW_CACHE_DIR"], "init-last-good-bash.json"), `{"config":{},"script":"old"}`, 0o600)
	f.write(filepath.Join(f.home, ".bash_aliases"), "alias wgo='echo'\n", 0o644)

	before := treeHash(t, f.home)
	cs := f.run()
	if after := treeHash(t, f.home); after != before {
		t.Errorf("doctor changed the tree:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if _, ok := find(cs, "wrapper 1: protocol 1"); !ok {
		t.Errorf("the add-on was not loaded, so the test proves little: %+v", cs)
	}
	if _, err := os.Stat(filepath.Join(f.vars["MW_CACHE_DIR"], "manifests")); err == nil {
		t.Errorf("doctor wrote the manifest cache")
	}
}

// TestAddonFeatures (D-10): an enabled, loaded add-on whose manifest lacks help,
// complete or both gets one warning that names what is missing; an add-on that
// declares both gets none. The warning never blocks: the add-on still loads, and
// the warning alone makes doctor exit 1, never 3.
func TestAddonFeatures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		features string
		missing  string // "" means no warning
	}{
		{"neither", ``, "help, complete"},
		{"empty list", `,"features":[]`, "help, complete"},
		{"only help", `,"features":["help"]`, "complete"},
		{"only complete", `,"features":["complete"]`, "help"},
		{"unrelated feature", `,"features":["validate"]`, "help, complete"},
		{"both", `,"features":["help","complete"]`, ""},
		{"both and more", `,"features":["complete","validate","help"]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.config("schema: 1\naddons:\n  fx:\n    enabled: true\n")
			f.addon("fx", `{"protocol":1,"name":"fx","version":"0.1.0","commands":[{"id":"go","default_name":"fxgo"}]`+tc.features+`}`)
			cs := f.run()

			var warns []Check
			for _, c := range cs {
				if c.ID == "addons.features" {
					warns = append(warns, c)
				}
			}
			if loaded, ok := find(cs, "fx 0.1.0: protocol 1"); !ok || loaded.Status != OK {
				t.Errorf("the add-on did not load: %+v", cs)
			}
			if tc.missing == "" {
				if len(warns) != 0 {
					t.Errorf("an add-on declaring both got %+v", warns)
				}
				return
			}
			if len(warns) != 1 {
				t.Fatalf("addons.features checks = %+v, want exactly one", warns)
			}
			w := warns[0]
			wantMsg := "fx does not declare " + tc.missing + "; -h or Tab may not work for its functions"
			wantFix := "update add-on fx, or ask its author to support protocol help and completion"
			if w.Status != Warn || w.Addon != "fx" || w.Message != wantMsg || w.Fix != wantFix {
				t.Errorf("check = %+v\nwant a warning for fx with message %q and fix %q", w, wantMsg, wantFix)
			}
			if got := ExitCode([]Check{w}); got != 1 {
				t.Errorf("ExitCode of the warning = %d, want 1 (a warning never blocks)", got)
			}
		})
	}
}

// rbtWrapManifest is an rbt-like add-on: the command rbt is the wrapper of the
// wrapped command rbt, and review is an ordinary command.
const rbtWrapManifest = `{"protocol":1,"name":"rbt","version":"1","commands":[{"id":"rbt","default_name":"rbt-x"},{"id":"review","default_name":"review"}],"wraps":[{"command":"rbt"}]}`

// findCheck returns the check with the given ID whose message contains sub.
func findCheck(cs []Check, id, sub string) (Check, bool) {
	for _, c := range cs {
		if c.ID == id && strings.Contains(c.Message, sub) {
			return c, true
		}
	}
	return Check{}, false
}

// TestDoctorWrap (RESEARCH Pitfall 10): the shadow of a wrapper over the command it
// wraps is the user's choice, so doctor reports it as ok and says where the
// original stays reachable, instead of warning that rbt shadows rbt on PATH. A
// shadow of anything else is still a warning.
func TestDoctorWrap(t *testing.T) {
	const enableRbt = "schema: 1\naddons:\n  rbt:\n    enabled: true\n"
	t.Run("override is on purpose", func(t *testing.T) {
		f := newFixture(t)
		f.shells("rbt")
		f.addon("rbt", rbtWrapManifest)
		f.config(enableRbt)
		cs := f.run()
		want := "rbt wraps rbt (" + filepath.Join(f.bin, "rbt") + ") on purpose; the original stays reachable as rbt-ordinary"
		c, ok := findCheck(cs, "names.wrap", want)
		if !ok {
			t.Fatalf("no names.wrap check %q in %+v", want, cs)
		}
		if c.Status != OK || c.Fix != "" {
			t.Errorf("check = %+v, want ok without a fix", c)
		}
		if c, ok := findCheck(cs, "names.shadows", "rbt shadows"); ok {
			t.Errorf("the intended shadow is still reported: %+v", c)
		}
	})
	t.Run("escape hatch name comes from config", func(t *testing.T) {
		f := newFixture(t)
		f.shells("rbt")
		f.addon("rbt", rbtWrapManifest)
		f.config(enableRbt + "    wraps:\n      rbt:\n        original: rbt-plain\n")
		cs := f.run()
		if _, ok := findCheck(cs, "names.wrap", "the original stays reachable as rbt-plain"); !ok {
			t.Errorf("no check names rbt-plain: %+v", cs)
		}
	})
	t.Run("side by side", func(t *testing.T) {
		f := newFixture(t)
		f.shells("rbt")
		f.addon("rbt", rbtWrapManifest)
		f.config(enableRbt + "    wraps:\n      rbt:\n        mode: side-by-side\n")
		cs := f.run()
		want := "rbt-enhanced wraps rbt (" + filepath.Join(f.bin, "rbt") + ")"
		c, ok := findCheck(cs, "names.wrap", want)
		if !ok {
			t.Fatalf("no names.wrap check %q in %+v", want, cs)
		}
		if c.Status != OK || strings.Contains(c.Message, "on purpose") {
			t.Errorf("check = %+v, want a plain ok line", c)
		}
		if c, ok := findCheck(cs, "names.shadows", "shadows"); ok {
			t.Errorf("side by side shadows nothing, got %+v", c)
		}
	})
	t.Run("wrap target missing keeps its warning", func(t *testing.T) {
		f := newFixture(t)
		f.addon("rbt", rbtWrapManifest)
		f.config(enableRbt)
		cs := f.run()
		c, ok := findCheck(cs, "names.wrap", "wraps rbt, which is not on PATH")
		if !ok {
			t.Fatalf("no missing-target warning in %+v", cs)
		}
		if c.Status != Warn || !strings.Contains(c.Fix, "install rbt") {
			t.Errorf("check = %+v, want a warning with the install fix", c)
		}
	})
	t.Run("an escape hatch that is not defined is a warning", func(t *testing.T) {
		f := newFixture(t)
		f.shells("rbt")
		f.addon("rbt", rbtWrapManifest)
		f.config(enableRbt + "    wraps:\n      rbt:\n        original: cd\n")
		cs := f.run()
		for _, c := range cs {
			if c.ID == "names.wrap" && strings.Contains(c.Message, "on purpose") {
				t.Errorf("claims the original stays reachable although its function is dropped: %+v", c)
			}
		}
		c, ok := findCheck(cs, "names.wrap", "rbt-ordinary")
		if !ok {
			c, ok = findCheck(cs, "names.wrap", "cd")
		}
		if !ok {
			t.Fatalf("no names.wrap check about the missing escape hatch in %+v", cs)
		}
		if c.Status != Warn || !strings.Contains(c.Fix, "addons.rbt.wraps.rbt.original") {
			t.Errorf("check = %+v, want a warning whose fix names addons.rbt.wraps.rbt.original", c)
		}
	})
	t.Run("other shadows still warn", func(t *testing.T) {
		f := newFixture(t)
		f.shells("rbt", "review")
		f.addon("rbt", rbtWrapManifest)
		f.config(enableRbt)
		cs := f.run()
		if _, ok := findCheck(cs, "names.shadows", "review shadows"); !ok {
			t.Errorf("review shadowing a PATH binary is no longer reported: %+v", cs)
		}
	})
}

// kubeWrapManifest is a kube-like add-on: kubectl's wrapper fails closed.
const kubeWrapManifest = `{"protocol":1,"name":"kube","version":"0.1.0","commands":[{"id":"kubectl","default_name":"kubectl"},{"id":"kc","default_name":"kc"}],"wraps":[{"command":"kubectl","fail_closed":true}]}`

// TestDoctorUnguardedWrap (C-IN-06): a wrap that fails closed is a guard, so
// doctor warns when typing the wrapped command bypasses it: side-by-side mode,
// or a wrapper renamed away from the command. The fix says how to guard the
// command itself. Override mode under the command's own name is fine, and
// rbt (no fail_closed) keeps its plain side-by-side line.
func TestDoctorUnguardedWrap(t *testing.T) {
	const enable = "schema: 1\naddons:\n  kube:\n    enabled: true\n"
	for _, tc := range []struct {
		name, cfg, msg, fix string
	}{
		{"side by side", enable + "    wraps:\n      kubectl:\n        mode: side-by-side\n",
			"plain kubectl is not guarded; only kubectl-enhanced is", "addons.kube.wraps.kubectl.mode: override"},
		{"renamed", enable + "    commands:\n      kubectl: kg\n",
			"plain kubectl is not guarded; only kg is", "remove addons.kube.commands.kubectl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.shells("kubectl")
			f.addon("kube", kubeWrapManifest)
			f.config(tc.cfg)
			c, ok := findCheck(f.run(), "names.wrap", tc.msg)
			if !ok {
				t.Fatalf("no names.wrap check %q", tc.msg)
			}
			if c.Status != Warn || !strings.Contains(c.Fix, tc.fix) {
				t.Errorf("check = %+v, want a warning whose fix names %s", c, tc.fix)
			}
			if len("  ! "+c.Message) > 80 || len("    fix: "+c.Fix) > 80 {
				t.Errorf("a line is over 80 columns: %q / %q", c.Message, c.Fix)
			}
		})
	}
	t.Run("override under its own name", func(t *testing.T) {
		f := newFixture(t)
		f.shells("kubectl")
		f.addon("kube", kubeWrapManifest)
		f.config(enable)
		if c, ok := findCheck(f.run(), "names.wrap", "not guarded"); ok {
			t.Errorf("override mode was reported unguarded: %+v", c)
		}
	})
}
