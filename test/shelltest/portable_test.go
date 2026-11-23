package shelltest

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/bundle"
)

// TestPortableExport (MIG-01, D-01, D-05, D-06): the shipped core exports a home
// with the repo add-on enabled and one registered profile into one 0600 age
// bundle that holds the config and the profiles, and nothing readable without the
// password. The file is then opened with bundle.Read, the reader Plan 03-03's
// import uses, and checked entry by entry.
func TestPortableExport(t *testing.T) {
	RequireContainer(t)
	const password = "correct horse battery"
	h := NewHome(t)
	enableRepo(h)
	h.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.2\n")
	add := runCore(t, h, nil, "run", "repo", "repo", "--", "add",
		"--path", h.Path("work/prod-7.2"), "--alias", "p72", "--project", "prod",
		"--version", "7.2", "--remote", "git@example.com:team/prod.git", "--ref", "release/7.2")
	if add.RC != 0 {
		t.Fatalf("repo add rc = %d\n%s", add.RC, add.Stderr)
	}

	out := h.Path("out/ws.mwbundle")
	r := runCore(t, h, []string{"MW_BUNDLE_PASSWORD=" + password, "USER=alice"}, "export", out)
	if r.RC != 0 {
		t.Fatalf("export rc = %d\n%s", r.RC, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "export: wrote "+out) {
		t.Errorf("stderr lacks the wrote line:\n%s", r.Stderr)
	}

	fi, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("bundle mode = %v, want 0600", fi.Mode().Perm())
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if first, _, _ := bytes.Cut(raw, []byte("\n")); string(first) != "age-encryption.org/v1" {
		t.Errorf("first line = %q, want the age header", first)
	}
	if bytes.Contains(raw, []byte("team/prod.git")) {
		t.Errorf("the bundle holds the remote in the clear")
	}
	if names := dirNames(t, h.Path("out")); len(names) != 1 {
		t.Errorf("out/ holds %v, want only the bundle (no temporary file)", names)
	}

	c, err := bundle.Read(bytes.NewReader(raw), password)
	if err != nil {
		t.Fatalf("bundle.Read: %v", err)
	}
	if c.Manifest.Format != 1 {
		t.Errorf("manifest format = %d, want 1", c.Manifest.Format)
	}
	if c.Manifest.Source.User != "alice" {
		t.Errorf("source user = %q, want alice", c.Manifest.Source.User)
	}
	if len(c.Manifest.Addons) != 1 || c.Manifest.Addons[0].Name != "repo" || c.Manifest.Addons[0].Summary != "1 profiles" {
		t.Errorf("addons = %+v, want [repo with summary 1 profiles]", c.Manifest.Addons)
	}
	if len(c.Bad) != 0 {
		t.Errorf("Bad = %v, want none", c.Bad)
	}
	for path, src := range map[string]string{
		"core/config.yaml":      h.Path(".config/my-workspace/config.yaml"),
		"addons/repo/repo.yaml": h.Path(".config/my-workspace/repo.yaml"),
	} {
		want, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if path == "addons/repo/repo.yaml" {
			// The payload holds the profile parent in portable form (D-11); the
			// rest of the file is the user's bytes.
			want = bytes.Replace(want, []byte("parent: ~/work"), []byte("parent: '{work_root}'"), 1)
		}
		if got, ok := c.Files[path]; !ok || !bytes.Equal(got, want) {
			t.Errorf("%s = %q (present %v), want the bytes of %s", path, got, ok, src)
		}
	}
	if len(c.Files) != 2 || len(c.Manifest.Files) != 2 {
		t.Errorf("bundle holds %d files, manifest lists %d, want 2 each", len(c.Files), len(c.Manifest.Files))
	}
	if _, err := bundle.Read(bytes.NewReader(raw), "not the password"); err == nil {
		t.Errorf("a wrong password opened the bundle")
	}
}

// TestPortableTracer (MIG-01, MIG-03, MIG-04, D-02, D-11, D-13, D-16): a profile
// exported from one home is registered by one `my-workspace import` in a second,
// fresh home with another $HOME and another user, a repo.yaml that was already
// there is backed up first, and `rj p72` in a live bash of the second home lands
// in that home's own checkout. A wrong password changes nothing.
func TestPortableTracer(t *testing.T) {
	RequireContainer(t)
	const password = "correct horse battery"

	hA := NewHome(t)
	enableRepo(hA)
	hA.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.2\n")
	add := runCore(t, hA, nil, "run", "repo", "repo", "--", "add",
		"--path", hA.Path("work/prod-7.2"), "--alias", "p72", "--project", "prod",
		"--version", "7.2", "--remote", "git@example.com:team/prod.git", "--ref", "release/7.2")
	if add.RC != 0 {
		t.Fatalf("repo add rc = %d\n%s", add.RC, add.Stderr)
	}
	bundleA := hA.Path("out/ws.mwbundle")
	if r := runCore(t, hA, []string{"MW_BUNDLE_PASSWORD=" + password, "USER=alice"}, "export", bundleA); r.RC != 0 {
		t.Fatalf("export rc = %d\n%s", r.RC, r.Stderr)
	}
	raw, err := os.ReadFile(bundleA)
	if err != nil {
		t.Fatal(err)
	}

	// Home B: no config.yaml, one profile of its own with a head comment, and the
	// checkout the imported profile points at already in place (re-cloning is a
	// later plan's).
	hB := NewHome(t)
	hB.WriteFile("in/ws.mwbundle", string(raw))
	hB.WriteFile("work/other/.git/HEAD", "ref: refs/heads/main\n")
	hB.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.2\n")
	const originalRepo = "# my profiles, kept by hand\nschema: 1\nprofiles:\n  - alias: other\n    parent: ~/work\n    dir: other\n"
	hB.WriteFile(".config/my-workspace/repo.yaml", originalRepo)
	repoB := hB.Path(".config/my-workspace/repo.yaml")
	cfgB := hB.Path(".config/my-workspace/config.yaml")
	envB := func(pw string) []string { return []string{"MW_BUNDLE_PASSWORD=" + pw, "USER=bob"} }

	// A wrong password changes nothing: no config.yaml, repo.yaml as it was, no
	// backup folder (T-03-10).
	bad := runCore(t, hB, envB("wrong password here"), "import", hB.Path("in/ws.mwbundle"))
	if bad.RC != 1 {
		t.Errorf("import with a wrong password: rc = %d, want 1\n%s", bad.RC, bad.Stderr)
	}
	if !strings.Contains(bad.Stderr, "wrong password, or not a my-workspace bundle") {
		t.Errorf("stderr lacks the wrong password message:\n%s", bad.Stderr)
	}
	if _, err := os.Stat(cfgB); err == nil {
		t.Errorf("a wrong password wrote config.yaml")
	}
	if got := readFile(t, repoB); got != originalRepo {
		t.Errorf("a wrong password changed repo.yaml:\n%s", got)
	}
	if _, err := os.Stat(hB.Path(".local/state/my-workspace/backups")); err == nil {
		t.Errorf("a wrong password created a backup folder")
	}

	r := runCore(t, hB, envB(password), "import", hB.Path("in/ws.mwbundle"))
	if r.RC != 0 {
		t.Fatalf("import rc = %d\n%s", r.RC, r.Stderr)
	}
	for _, want := range []string{"import: config.yaml written from the bundle", "repo: 1 added", "import: backups in"} {
		if !strings.Contains(r.Stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.Stderr)
		}
	}

	// config.yaml is the bundle's, byte for byte.
	if got, want := readFile(t, cfgB), readFile(t, hA.Path(".config/my-workspace/config.yaml")); got != want {
		t.Errorf("config.yaml = %q, want the bundle's %q", got, want)
	}
	// The old repo.yaml was copied before it changed.
	copies, _ := filepath.Glob(hB.Path(".local/state/my-workspace/backups/*/repo/repo.yaml"))
	if len(copies) != 1 {
		t.Fatalf("backup copies = %v, want exactly one", copies)
	}
	if got := readFile(t, copies[0]); got != originalRepo {
		t.Errorf("backup of repo.yaml = %q, want the original %q", got, originalRepo)
	}
	// The profile is registered under B's own home: ~ form, no path of A.
	yaml := readFile(t, repoB)
	for _, want := range []string{"parent: ~/work", "alias: p72", "alias: other", "# my profiles, kept by hand"} {
		if !strings.Contains(yaml, want) {
			t.Errorf("repo.yaml lacks %q:\n%s", want, yaml)
		}
	}
	if strings.Contains(yaml, hA.Dir) {
		t.Errorf("repo.yaml holds a path of the first home %s:\n%s", hA.Dir, yaml)
	}

	// A second import, with a wrong password again, leaves both files alone.
	beforeCfg, beforeRepo := readFile(t, cfgB), readFile(t, repoB)
	if r := runCore(t, hB, envB("nope"), "import", hB.Path("in/ws.mwbundle")); r.RC != 1 {
		t.Errorf("second import with a wrong password: rc = %d, want 1", r.RC)
	}
	if readFile(t, cfgB) != beforeCfg || readFile(t, repoB) != beforeRepo {
		t.Errorf("a refused import changed a file")
	}

	// The next shell of home B has rj, and it reaches B's checkout.
	s := Start(t, hB, Bash, Interactive, StartOpts{})
	jr := s.Run("rj p72")
	if jr.RC != 0 {
		t.Fatalf("rj p72 rc = %d\ntranscript:\n%s", jr.RC, s.Transcript())
	}
	if want := hB.Path("work/prod-7.2"); jr.PWD != want {
		t.Fatalf("PWD after rj p72 = %q, want %q\ntranscript:\n%s", jr.PWD, want, s.Transcript())
	}
}
