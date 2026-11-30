package addon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "my-workspace-x")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

var baseEnv = []string{"PATH=/usr/bin:/bin"}

func TestHandshakeOK(t *testing.T) {
	exe := script(t, `printf '%s\n' '{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}]}'`)
	m, err := Handshake(exe, baseEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "x" || len(m.Commands) != 1 || m.Commands[0].DefaultName != "xa" {
		t.Fatalf("manifest = %+v", m)
	}
}

func TestHandshakeFailures(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"exit-code", `exit 3`, "exit status 3"},
		{"not-json", `echo hello`, "not valid JSON"},
		{"bad-protocol", `echo '{"protocol":2,"name":"x"}'`, "protocol 2 not supported"},
		{"oversize", `yes aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`, "larger than 64 KiB"},
		{"timeout", `sleep 5`, "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			_, err := Handshake(script(t, tc.body), baseEnv, 300*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if d := time.Since(start); d > 3*time.Second {
				t.Fatalf("handshake took %s; the deadline did not bound it", d)
			}
		})
	}
}

func TestHandshakeStdinIsEmpty(t *testing.T) {
	// An add-on that reads stdin must see EOF at once, never block on the
	// core's terminal.
	exe := script(t, `cat >/dev/null; printf '%s\n' '{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}]}'`)
	if _, err := Handshake(exe, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
}

// TestContractEnvSettings: MW_ADDON_SETTINGS is "{}" when there are no settings,
// compact JSON otherwise, and "{}" for settings the core dropped as too large.
func TestContractEnvSettings(t *testing.T) {
	dirs := paths.Dirs{Config: "/c", State: "/s", Cache: "/ca", Addon: "/a"}
	for _, tc := range []struct {
		name     string
		settings map[string]any
		want     string
	}{
		{"nil", nil, `{}`},
		{"empty", map[string]any{}, `{}`},
		{"one key", map[string]any{"label": "hi"}, `{"label":"hi"}`},
		{"nested", map[string]any{"a": map[string]any{"b": []any{1, "x"}}}, `{"a":{"b":[1,"x"]}}`},
		{"dropped as too large", droppedSettings(t), `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := ContractEnv("example", "bash", "/opt/mw", "v1", dirs, tc.settings)
			if got := env[protocol.EnvAddonSettings]; got != tc.want {
				t.Errorf("%s = %q, want %q", protocol.EnvAddonSettings, got, tc.want)
			}
		})
	}
}

// droppedSettings loads a config whose settings exceed config.SettingsLimit and
// returns what Load left in Settings.
func droppedSettings(t *testing.T) map[string]any {
	t.Helper()
	dir := t.TempDir()
	yaml := "schema: 1\naddons:\n  example:\n    enabled: true\n    settings: {blob: " + strings.Repeat("x", config.SettingsLimit) + "}\n"
	if err := os.WriteFile(filepath.Join(dir, config.FileName), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Addons["example"].Settings
}

// useCore points the core-relative lookup at core for one test.
func useCore(t *testing.T, core string) {
	t.Helper()
	UseCorePath(core)
	t.Cleanup(func() { UseCorePath("") })
}

// coreLayout makes <tmp>/p/bin/my-workspace's add-on dir and returns the core
// path and that dir.
func coreLayout(t *testing.T) (core, libDir string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "p")
	core = filepath.Join(p, "bin", "my-workspace")
	libDir = filepath.Join(p, "lib", "my-workspace", "addons")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return core, libDir
}

func TestSearchDirsCoreRelative(t *testing.T) {
	core, libDir := coreLayout(t)
	useCore(t, core)
	addonDir := filepath.Join(t.TempDir(), "addons")
	got := searchDirs(paths.Dirs{Addon: addonDir}, "/usr/bin"+string(os.PathListSeparator)+"rel")
	want := []string{addonDir, libDir, "/usr/bin"}
	if !slices.Equal(got, want) {
		t.Errorf("searchDirs = %q, want %q", got, want)
	}
}

func TestSearchDirsSkipsUntrustedCoreDir(t *testing.T) {
	// A derived core-relative dir that group or others can write is not
	// searched: whoever can plant a file there could get it run (A-WR-04).
	core, libDir := coreLayout(t)
	useCore(t, core)
	addonDir := filepath.Join(t.TempDir(), "addons")
	for _, mode := range []os.FileMode{0o775, 0o757, 0o777} {
		if err := os.Chmod(libDir, mode); err != nil {
			t.Fatal(err)
		}
		got := searchDirs(paths.Dirs{Addon: addonDir}, "/usr/bin")
		if want := []string{addonDir, "/usr/bin"}; !slices.Equal(got, want) {
			t.Errorf("mode %o: searchDirs = %q, want %q", mode, got, want)
		}
	}
	if err := os.Chmod(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	got := searchDirs(paths.Dirs{Addon: addonDir}, "/usr/bin")
	if want := []string{addonDir, libDir, "/usr/bin"}; !slices.Equal(got, want) {
		t.Errorf("mode 755: searchDirs = %q, want %q", got, want)
	}
}

func TestTrustedLibDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lib")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	owner := os.Geteuid()
	if !trustedLibDir(dir, owner) {
		t.Error("an own 0755 dir must be trusted")
	}
	if !trustedLibDir(dir, 0) && owner == 0 {
		t.Error("root's own dir must be trusted for root")
	}
	if owner != 0 && trustedLibDir(dir, owner+1) {
		t.Error("a dir owned by someone else (not root) must not be trusted")
	}
	if trustedLibDir(filepath.Join(dir, "missing"), owner) {
		t.Error("a missing dir is not trusted")
	}
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if trustedLibDir(file, owner) {
		t.Error("a file is not a trusted dir")
	}
}

func TestSearchDirsDedupe(t *testing.T) {
	core, libDir := coreLayout(t)
	useCore(t, core)
	got := searchDirs(paths.Dirs{Addon: libDir + "/"}, "/usr/bin")
	want := []string{libDir + "/", "/usr/bin"}
	if !slices.Equal(got, want) {
		t.Errorf("searchDirs = %q, want %q", got, want)
	}
}

func TestSearchDirsNoCore(t *testing.T) {
	// A relative override, or a core path that cannot be resolved, adds nothing.
	useCore(t, "bin/my-workspace")
	addonDir := t.TempDir()
	got := searchDirs(paths.Dirs{Addon: addonDir}, "/usr/bin")
	if want := []string{addonDir, "/usr/bin"}; !slices.Equal(got, want) {
		t.Errorf("searchDirs = %q, want %q", got, want)
	}
	UseCorePath("")
	old := coreExecutable
	coreExecutable = func() (string, error) { return "", os.ErrNotExist }
	t.Cleanup(func() { coreExecutable = old })
	got = searchDirs(paths.Dirs{Addon: addonDir}, "/usr/bin")
	if want := []string{addonDir, "/usr/bin"}; !slices.Equal(got, want) {
		t.Errorf("searchDirs without a core = %q, want %q", got, want)
	}
}

func TestSearchDirsExecutableSeam(t *testing.T) {
	// Without an override the running executable is used, symlinks resolved.
	core, libDir := coreLayout(t)
	if err := os.MkdirAll(filepath.Dir(core), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "my-workspace")
	if err := os.Symlink(core, link); err != nil {
		t.Fatal(err)
	}
	UseCorePath("")
	old := coreExecutable
	coreExecutable = func() (string, error) { return link, nil }
	t.Cleanup(func() { coreExecutable = old })
	realLib, err := filepath.EvalSymlinks(libDir)
	if err != nil {
		t.Fatal(err)
	}
	addonDir := t.TempDir()
	got := searchDirs(paths.Dirs{Addon: addonDir}, "")
	if want := []string{addonDir, realLib}; !slices.Equal(got, want) {
		t.Errorf("searchDirs = %q, want %q", got, want)
	}
}

// zzMarker writes an add-on that would create a marker file if it ever ran.
func zzMarker(t *testing.T, dir string) (exe, marker string) {
	t.Helper()
	marker = filepath.Join(t.TempDir(), "ran")
	exe = filepath.Join(dir, Prefix+"zz")
	body := "#!/bin/sh\n: > '" + marker + "'\n"
	if err := os.WriteFile(exe, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe, marker
}

func TestResolveCoreRelative(t *testing.T) {
	core, libDir := coreLayout(t)
	useCore(t, core)
	exe, marker := zzMarker(t, libDir)
	got, err := Resolve("zz", paths.Dirs{Addon: t.TempDir()}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got != exe {
		t.Errorf("Resolve = %q, want %q", got, exe)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("Resolve executed the add-on")
	}
}

func TestDiscoverCoreRelative(t *testing.T) {
	core, libDir := coreLayout(t)
	useCore(t, core)
	exe, marker := zzMarker(t, libDir)
	found := Discover(paths.Dirs{Addon: t.TempDir()}, "")
	if want := []Found{{Name: "zz", Path: exe}}; !slices.Equal(found, want) {
		t.Errorf("Discover = %v, want %v", found, want)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("Discover executed the add-on")
	}
}

func TestDiscoverCoreRelativeMissing(t *testing.T) {
	// A core whose lib dir does not exist is skipped silently.
	useCore(t, filepath.Join(t.TempDir(), "bin", "my-workspace"))
	if found := Discover(paths.Dirs{Addon: t.TempDir()}, ""); len(found) != 0 {
		t.Errorf("Discover = %v, want nothing", found)
	}
}
