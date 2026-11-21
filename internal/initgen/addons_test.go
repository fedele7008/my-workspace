package initgen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
	"my-workspace/internal/paths"
)

// fakeManifest is a protocol-1 manifest for add-on "fake" with one command whose
// function is fake-cmd, init.directives given as raw JSON (may be empty) and
// init.emit as given.
func fakeManifest(initDirectives string, emit bool) string {
	init := fmt.Sprintf(`"emit":%v`, emit)
	if initDirectives != "" {
		init += `,"directives":` + initDirectives
	}
	return `{"protocol":1,"name":"fake","version":"1","commands":[{"id":"main","default_name":"fake-cmd"}],"init":{` + init + `}}`
}

// addonFixture is a fixture with an executable my-workspace-fake in its own
// add-on dir. The script logs every verb to <dir>/log, answers __manifest with
// manifest and runs initBody for __init. It uses only shell builtins, because
// the add-on environment carries only what HandshakeEnv passes.
type addonFixture struct {
	*fixture
	dir string
}

func newAddonFixture(t *testing.T, manifest, initBody, config string) *addonFixture {
	t.Helper()
	f := newFixture(t)
	dir := filepath.Join(f.home, "addons")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$1\" >> '" + filepath.Join(dir, "log") + "'\n" +
		"case \"$1\" in\n__manifest) printf '%s\\n' '" + manifest + "' ;;\n__init)\n" + initBody + "\n;;\nesac\n"
	exe := filepath.Join(dir, "my-workspace-fake")
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f.writeConfig("schema: 1\n" + config + "addons:\n  fake:\n    enabled: true\n")
	return &addonFixture{fixture: f, dir: dir}
}

func (a *addonFixture) gen() (script, stderr string) {
	a.t.Helper()
	return a.generate(map[string]string{"MW_ADDON_DIR": a.dir, "PATH": "/usr/bin:/bin"})
}

// verbs is the list of verbs the fake add-on was called with.
func (a *addonFixture) verbs() []string {
	a.t.Helper()
	b, err := os.ReadFile(filepath.Join(a.dir, "log"))
	if err != nil {
		return nil
	}
	return strings.Fields(string(b))
}

const initOK = `printf '%s\n' '{"directives":[{"op":"export","name":"MW_FAKE_DYN","value":"d"},{"op":"path_prepend","path":"/mw-dyn-bin"}]}'`

// TestInitDirectivesManifestCdRejected: a cd in the manifest is refused for the
// init context, the whole batch is dropped with a warning naming addons.<name>,
// and the add-on's functions still register (D-21, ADDON-03).
func TestInitDirectivesManifestCdRejected(t *testing.T) {
	m := fakeManifest(`[{"op":"export","name":"MW_FAKE_OK","value":"1"},{"op":"cd","path":"/mw-marker-dir"}]`, false)
	a := newAddonFixture(t, m, ":", "")
	script, stderr := a.gen()
	if !strings.Contains(script, "fake-cmd") {
		t.Errorf("the add-on's function did not register:\n%s", script)
	}
	if strings.Contains(script, "mw-marker-dir") || strings.Contains(script, "MW_FAKE_OK") {
		t.Errorf("a rejected batch was partly applied:\n%s", script)
	}
	want := "my-workspace: addons.fake: manifest init directives rejected: directive line 2: cd is not allowed at shell start; no directives applied; skipped\n"
	if stderr != want {
		t.Errorf("stderr = %q\nwant     %q", stderr, want)
	}
}

// TestInitDirectivesForeignNamespace: a dynamic export of another add-on's (or
// the core's) variable is refused and skips the whole __init batch, while the
// valid manifest directive is kept (T-01-28).
func TestInitDirectivesForeignNamespace(t *testing.T) {
	m := fakeManifest(`[{"op":"export","name":"MW_FAKE_OK","value":"1"}]`, true)
	body := `printf '%s\n' '{"directives":[{"op":"export","name":"MW_FAKE_GOOD","value":"g"},{"op":"export","name":"MW_OTHER_X","value":"x"}]}'`
	a := newAddonFixture(t, m, body, "")
	script, stderr := a.gen()
	if !strings.Contains(script, "MW_FAKE_OK") {
		t.Errorf("the manifest directive was dropped:\n%s", script)
	}
	if strings.Contains(script, "MW_OTHER_X") || strings.Contains(script, "MW_FAKE_GOOD") {
		t.Errorf("a rejected __init batch was partly applied:\n%s", script)
	}
	if !strings.Contains(script, "fake-cmd") {
		t.Errorf("the add-on's function did not register")
	}
	for _, want := range []string{"addons.fake: __init ", "MW_OTHER_X", "outside the MW_FAKE_ namespace", "init directives skipped"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q: %q", want, stderr)
		}
	}
}

// TestInitDirectivesPathRemove: init text may be replayed, so a dynamic
// path_remove is refused.
func TestInitDirectivesPathRemove(t *testing.T) {
	m := fakeManifest("", true)
	body := `printf '%s\n' '{"directives":[{"op":"path_remove","path":"/mw-marker-bin"}]}'`
	a := newAddonFixture(t, m, body, "")
	script, stderr := a.gen()
	if strings.Contains(script, "mw-marker-bin") {
		t.Errorf("path_remove reached the init script:\n%s", script)
	}
	if !strings.Contains(script, "fake-cmd") {
		t.Errorf("the add-on's function did not register")
	}
	if !strings.Contains(stderr, "path_remove is not allowed at shell start") || !strings.Contains(stderr, "init directives skipped") {
		t.Errorf("stderr = %q", stderr)
	}
}

// TestInitDirectivesDynamic: the valid dynamic directives are applied after the
// manifest's, with path_prepend in the shell-side idempotent form, and an
// add-on without init.emit is never asked for __init.
func TestInitDirectivesDynamic(t *testing.T) {
	m := fakeManifest(`[{"op":"export","name":"MW_FAKE_STATIC","value":"s"}]`, true)
	a := newAddonFixture(t, m, initOK, "")
	script, stderr := a.gen()
	if stderr != "" {
		t.Fatalf("stderr = %q", stderr)
	}
	i, j, k := strings.Index(script, "MW_FAKE_STATIC"), strings.Index(script, "MW_FAKE_DYN"), strings.Index(script, "/mw-dyn-bin")
	if i < 0 || j < 0 || k < 0 || !(i < j && j < k) {
		t.Fatalf("directive order wrong (static %d, dyn %d, path %d):\n%s", i, j, k, script)
	}
	if !strings.Contains(script, `case ":${PATH-}:" in`) {
		t.Errorf("path_prepend is not in the idempotent form:\n%s", script)
	}
	if got := strings.Join(a.verbs(), " "); got != "__manifest __init" {
		t.Errorf("verbs = %q, want __manifest __init", got)
	}

	// Without init.emit the same add-on is never called with __init.
	b := newAddonFixture(t, fakeManifest("", false), initOK, "")
	script, stderr = b.gen()
	if stderr != "" || strings.Contains(script, "MW_FAKE_DYN") {
		t.Errorf("an add-on without init.emit contributed directives: stderr %q\n%s", stderr, script)
	}
	if got := strings.Join(b.verbs(), " "); got != "__manifest" {
		t.Errorf("verbs = %q, want only __manifest", got)
	}
}

// TestInitDirectivesFailureModes: a failing, garbage-printing, oversize, hanging
// or malformed __init skips only the dynamic directives; the manifest's stay and
// the function registers (D-21, T-01-42).
func TestInitDirectivesFailureModes(t *testing.T) {
	big := `i=0; while [ $i -lt 2000 ]; do printf '%s' 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx'; i=$((i+1)); done`
	for _, tc := range []struct {
		name, body, want string
		config           string
	}{
		{"exit status", "exit 3", "exit status 3", ""},
		{"garbage", `printf 'not json'`, "not a JSON object", ""},
		{"trailing data", `printf '%s\n' '{"directives":[]} {}'`, "trailing data", ""},
		{"unknown field in a directive", `printf '%s\n' '{"directives":[{"op":"export","name":"MW_FAKE_A","value":"v","paht":"x"}]}'`, "unknown field", ""},
		{"oversize", big, "larger than 64 KiB", ""},
		{"cd", `printf '%s\n' '{"directives":[{"op":"cd","path":"/"}]}'`, "cd is not allowed at shell start", ""},
		{"hang", "sleep 30", "timed out after", "core:\n  addon_timeout: 2s\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fakeManifest(`[{"op":"export","name":"MW_FAKE_OK","value":"1"}]`, true)
			a := newAddonFixture(t, m, tc.body, tc.config)
			script, stderr := a.gen()
			if !strings.Contains(script, "fake-cmd") || !strings.Contains(script, "MW_FAKE_OK") {
				t.Errorf("function or manifest directive missing:\n%s", script)
			}
			if strings.Contains(script, "MW_FAKE_A") {
				t.Errorf("a malformed directive reached the script:\n%s", script)
			}
			if !strings.Contains(stderr, "addons.fake: __init ") || !strings.Contains(stderr, tc.want) || !strings.Contains(stderr, "init directives skipped") {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.want)
			}
			if strings.Count(strings.TrimSuffix(stderr, "\n"), "\n") != 0 {
				t.Errorf("want exactly one warning line, got %q", stderr)
			}
		})
	}
}

// TestHandshakeEnvCarriesContractAndPassthrough: the handshake environment holds
// the full MW_* contract (MW_ADDON_DIR and MW_CORE_VERSION included) and the
// documented ordinary variables, and nothing else of the user's environment.
func TestHandshakeEnvCarriesContractAndPassthrough(t *testing.T) {
	user := map[string]string{
		"HOME": "/h", "PATH": "/usr/bin", "USER": "u", "LC_ALL": "C.UTF-8",
		"XDG_CONFIG_HOME": "/xc", "MW_DISABLE": "1", "SECRET_TOKEN": "s",
	}
	o := Options{Shell: dialect.Bash, CorePath: "/opt/mw", CoreVersion: "v1.2.3",
		Getenv: func(k string) string { return user[k] }}
	env := HandshakeEnv("alpha", paths.Dirs{Config: "/c", State: "/s", Cache: "/ca", Addon: "/a"}, o, map[string]any{"label": "hi"})
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	for k, v := range map[string]string{
		"MW_PROTOCOL": "1", "MW_CORE": "/opt/mw", "MW_CORE_VERSION": "v1.2.3", "MW_ADDON": "alpha",
		"MW_SHELL": "bash", "MW_CONFIG_DIR": "/c", "MW_STATE_DIR": "/s", "MW_CACHE_DIR": "/ca",
		"MW_ADDON_DIR": "/a", "MW_ADDON_CONFIG": "/c/alpha.yaml", "MW_ADDON_SETTINGS": `{"label":"hi"}`,
		"HOME": "/h", "PATH": "/usr/bin", "USER": "u", "LC_ALL": "C.UTF-8", "XDG_CONFIG_HOME": "/xc",
	} {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for _, k := range []string{"MW_DISABLE", "SECRET_TOKEN"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s leaked into the handshake environment", k)
		}
	}
}
