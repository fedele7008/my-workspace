package shelltest

import (
	"bytes"
	"os"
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
