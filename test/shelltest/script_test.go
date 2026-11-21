package shelltest

import (
	"embed"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

// scriptFS holds the txtar CLI scripts. They are extracted into a per-test temp
// dir so testscript sees a plain directory of .txtar files.
//
//go:embed testdata/script/*.txtar
var scriptFS embed.FS

// coreBinDir is where the lane image installs the shipped static core. Scripts
// `exec my-workspace`, which resolves to /opt/mw/bin/my-workspace on the script
// PATH. No in-process command is registered: the binary under test is the one
// users get.
const coreBinDir = "/opt/mw/bin"

// TestScript runs the txtar CLI layer. It lives in package shelltest, so it is
// compiled into the shelltest binary and runs only inside a lane container
// (D-18): RequireContainer skips on the host and in the Docker build stage, and
// fails in a lane whose sentinel is missing.
func TestScript(t *testing.T) {
	RequireContainer(t)

	dir := t.TempDir()
	entries, err := scriptFS.ReadDir("testdata/script")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := scriptFS.ReadFile("testdata/script/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	testscript.Run(t, testscript.Params{
		Dir:   dir,
		Setup: pinScriptEnv,
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"mkremote": cmdMkremote,
			"mkclones": cmdMkclones,
		},
	})
}

// cmdMkremote implements `mkremote <dir>`: it builds the fixture bare remote
// (gitfixture.go) at <dir>, relative to the script's $WORK. The git calls get the
// script's HOME and PATH, with the system bin dirs appended so git is found even
// when a script has narrowed PATH.
func cmdMkremote(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! mkremote")
	}
	if len(args) != 1 {
		ts.Fatalf("usage: mkremote <dir>")
	}
	env := []string{
		"HOME=" + ts.Getenv("HOME"),
		"PATH=" + ts.Getenv("PATH") + ":/usr/bin:/bin",
		"LANG=C.UTF-8",
	}
	if err := buildRemote(ts.MkAbs(args[0]), env); err != nil {
		ts.Fatalf("mkremote: %v", err)
	}
}

// cmdMkclones implements `mkclones <remote> <root>`: it lays out the scan fixture
// tree (buildScanTree) under <root>, cloned from the bare remote at <remote>; both
// are relative to the script's $WORK. The git environment is mkremote's.
func cmdMkclones(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! mkclones")
	}
	if len(args) != 2 {
		ts.Fatalf("usage: mkclones <remote> <root>")
	}
	env := []string{
		"HOME=" + ts.Getenv("HOME"),
		"PATH=" + ts.Getenv("PATH") + ":/usr/bin:/bin",
		"LANG=C.UTF-8",
	}
	if err := buildScanTree(ts.MkAbs(args[0]), ts.MkAbs(args[1]), env); err != nil {
		ts.Fatalf("mkclones: %v", err)
	}
}

// pinScriptEnv gives every script a closed world: PATH is the shipped core plus
// the script's own bin dir, and HOME, the XDG dirs and the add-on dir all live
// under $WORK. Every inherited MW_* variable is dropped, so nothing from the
// container's own environment can steer the core.
func pinScriptEnv(env *testscript.Env) error {
	work := env.WorkDir
	pinned := map[string]string{
		"PATH":            coreBinDir + ":" + filepath.Join(work, "bin"),
		"HOME":            filepath.Join(work, "home"),
		"XDG_CONFIG_HOME": filepath.Join(work, "xdg", "config"),
		"XDG_CACHE_HOME":  filepath.Join(work, "xdg", "cache"),
		"XDG_STATE_HOME":  filepath.Join(work, "xdg", "state"),
		"MW_ADDON_DIR":    filepath.Join(work, "addons"),
	}
	kept := make([]string, 0, len(env.Vars)+len(pinned))
	for _, kv := range env.Vars {
		k, _, _ := strings.Cut(kv, "=")
		if _, ok := pinned[k]; ok || strings.HasPrefix(k, "MW_") {
			continue
		}
		kept = append(kept, kv)
	}
	for _, k := range []string{"PATH", "HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "MW_ADDON_DIR"} {
		kept = append(kept, k+"="+pinned[k])
	}
	env.Vars = kept
	return nil
}
