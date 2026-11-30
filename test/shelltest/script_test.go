package shelltest

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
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
			"mkremote":  cmdMkremote,
			"mkremote2": cmdMkremote2,
			"mkclones":  cmdMkclones,
			"treehash":  cmdTreehash,
			"argvlog":   cmdArgvlog,
			"serve":     cmdServe,
			"corrupt":   cmdCorrupt,
			"mkrelease": cmdMkrelease,
			"tarball":   cmdTarball,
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

// cmdMkremote2 implements `mkremote2 <dir>`: the version fixture remote
// (buildVersionRemote: main, 1.0.0, 1.0.0-temp) at <dir>, with mkremote's
// environment handling.
func cmdMkremote2(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! mkremote2")
	}
	if len(args) != 1 {
		ts.Fatalf("usage: mkremote2 <dir>")
	}
	env := []string{
		"HOME=" + ts.Getenv("HOME"),
		"PATH=" + ts.Getenv("PATH") + ":/usr/bin:/bin",
		"LANG=C.UTF-8",
	}
	if err := buildVersionRemote(ts.MkAbs(args[0]), env); err != nil {
		ts.Fatalf("mkremote2: %v", err)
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

// cmdTreehash implements `treehash <out> <dir>...`: it writes to <out> one line
// per entry under each <dir> (all relative to the script's $WORK), sorted:
// `<path> <mode octal> <sha256 of the content | dir | link -> target>`. A <dir>
// that does not exist gives the line `<dir> absent`. Two runs that print the same
// file prove nothing under the directories changed: no file added or removed, no
// content or mode changed. Modification times are not part of the line. <out>
// must live outside the hashed directories. The amd64 emulator's cache folder
// is left out (dropEmulatorCache).
func cmdTreehash(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! treehash")
	}
	if len(args) < 2 {
		ts.Fatalf("usage: treehash <out> <dir>...")
	}
	work := ts.MkAbs(".")
	var lines []string
	for _, dir := range args[1:] {
		root := ts.MkAbs(dir)
		if _, err := os.Lstat(root); err != nil {
			lines = append(lines, dir+" absent")
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(work, path)
			if err != nil {
				return err
			}
			var what string
			switch {
			case info.Mode()&os.ModeSymlink != 0:
				target, err := os.Readlink(path)
				if err != nil {
					return err
				}
				what = "link -> " + target
			case info.IsDir():
				what = "dir"
			case info.Mode().IsRegular():
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				what = fmt.Sprintf("%x", sha256.Sum256(data))
			default:
				what = "other"
			}
			lines = append(lines, fmt.Sprintf("%s %o %s", rel, info.Mode().Perm(), what))
			return nil
		})
		if err != nil {
			ts.Fatalf("treehash: %v", err)
		}
	}
	sort.Strings(lines)
	lines = dropEmulatorCache(lines)
	if err := os.WriteFile(ts.MkAbs(args[0]), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		ts.Fatalf("treehash: %v", err)
	}
}

// cmdArgvlog implements `argvlog <file>`: it prints the records the argv-logging
// fakes (test/fixtures/bin/mw-fake-argv) appended to $MW_FAKE_LOG, one line per
// record, `<name> [<arg1>] [<arg2>] ...`: each argument in its own brackets, so a
// token with a space stays one visible unit (`rbt [post] [--summary] [a b]`) and an
// empty argument shows as `[]`. <file> is relative to the script's $WORK. A record
// is `name NUL arg NUL ... NUL newline`; it is split on the NUL-newline ending, so
// only an argument that starts with a newline right after another argument could be
// misread (the fake's format has no escape for it).
//
// A log that does not exist prints nothing and fails with `no such log` on stderr
// (so `! argvlog file` asserts that the fake never ran); negated with an existing
// log it fails, as testscript commands do.
func cmdArgvlog(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: argvlog <file>")
	}
	data, err := os.ReadFile(ts.MkAbs(args[0]))
	if err != nil {
		fmt.Fprintf(ts.Stderr(), "no such log: %s\n", args[0])
		if !neg {
			ts.Fatalf("no such log: %s", args[0])
		}
		return
	}
	if neg {
		ts.Fatalf("unexpected: %s exists", args[0])
	}
	out := ts.Stdout()
	for _, rec := range strings.Split(string(data), "\x00\n") {
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, "\x00")
		var b strings.Builder
		b.WriteString(fields[0])
		for _, a := range fields[1:] {
			b.WriteString(" [" + a + "]")
		}
		fmt.Fprintln(out, b.String())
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
	kept := make([]string, 0, len(env.Vars)+len(pinned)+1)
	localeSet := false
	for _, kv := range env.Vars {
		k, _, _ := strings.Cut(kv, "=")
		if _, ok := pinned[k]; ok || strings.HasPrefix(k, "MW_") {
			continue
		}
		if k == "LC_ALL" || k == "LC_CTYPE" || k == "LANG" {
			localeSet = true
		}
		kept = append(kept, kv)
	}
	// `ui.symbols: auto` follows the locale, and the lane containers set none (a
	// POSIX locale means ASCII marks). Scripts assert on the unicode marks, so
	// they run under a UTF-8 locale unless the environment or the script says
	// otherwise (`env LC_ALL=C`).
	if !localeSet {
		kept = append(kept, "LANG=C.UTF-8")
	}
	for _, k := range []string{"PATH", "HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "MW_ADDON_DIR"} {
		kept = append(kept, k+"="+pinned[k])
	}
	env.Vars = kept
	return nil
}

// emulatorCache is the folder the amd64 emulator of an arm64 Docker engine
// (Rosetta) creates under the cache home ($XDG_CACHE_HOME, else ~/.cache) the
// first time an amd64 binary runs there.
const emulatorCache = ".cache/rosetta"

// dropEmulatorCache removes from treehash lines every entry at or under a
// .cache/rosetta folder, and every .cache folder that holds nothing else (also
// one that was empty before the emulator wrote into it), so the amd64 pass sees
// the same tree as a native lane. my-workspace never writes there; any other
// .cache content is kept (the internal/doctor test helper of the same name
// does this for one home).
func dropEmulatorCache(lines []string) []string {
	isEmu := func(rel string) bool {
		return rel == emulatorCache || strings.HasSuffix(rel, "/"+emulatorCache) ||
			strings.HasPrefix(rel, emulatorCache+"/") || strings.Contains(rel, "/"+emulatorCache+"/")
	}
	var out []string
	for _, l := range lines {
		if rel, _, _ := strings.Cut(l, " "); !isEmu(rel) {
			out = append(out, l)
		}
	}
	// A .cache folder line stays only when another kept line lies under it.
	kept := out[:0:0]
	for _, l := range out {
		rel, _, _ := strings.Cut(l, " ")
		if rel == ".cache" || strings.HasSuffix(rel, "/.cache") {
			other := false
			for _, o := range out {
				if or, _, _ := strings.Cut(o, " "); strings.HasPrefix(or, rel+"/") {
					other = true
					break
				}
			}
			if !other {
				continue
			}
		}
		kept = append(kept, l)
	}
	return kept
}
