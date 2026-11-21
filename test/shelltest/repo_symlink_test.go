package shelltest

import (
	"os"
	"sort"
	"strings"
	"testing"
)

// TestRepoSymlinkedConfig (CONF-03, REPO-03): a user whose config file is a
// relative symlink into a dotfiles checkout registers a repo through the shipped
// core. The write lands in the link's target, the link stays a link, the lock file
// sits beside the target (never beside the link), no temp file is left, and a
// repeated registration of the same path changes nothing.
func TestRepoSymlinkedConfig(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	enableRepo(h)
	h.WriteFile("dotfiles/my-workspace/repo.yaml", "# managed by dotfiles\nschema: 1\nprofiles: []\n")
	link := h.Path(".config/my-workspace/repo.yaml")
	if err := os.Symlink("../../dotfiles/my-workspace/repo.yaml", link); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.Path("work/prod-7.2/.git"), 0o755); err != nil {
		t.Fatal(err)
	}
	add := func() runResult {
		return runCore(t, h, nil, "run", "repo", "repo", "--", "add",
			"--path", h.Path("work/prod-7.2"), "--alias", "p72",
			"--project", "prod", "--remote", "r", "--ref", "main")
	}

	if r := add(); r.RC != 0 {
		t.Fatalf("first add rc = %d\n%s", r.RC, r.Stderr)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symlink after the write (mode %v)", link, fi.Mode())
	}
	target := h.Path("dotfiles/my-workspace/repo.yaml")
	body := readFile(t, target)
	for _, want := range []string{"dir: prod-7.2", "# managed by dotfiles", "alias: p72"} {
		if !strings.Contains(body, want) {
			t.Errorf("target lacks %q:\n%s", want, body)
		}
	}
	if _, err := os.Stat(h.Path("dotfiles/my-workspace/.repo.yaml.lock")); err != nil {
		t.Errorf("lock file beside the target: %v", err)
	}
	if _, err := os.Lstat(h.Path(".config/my-workspace/.repo.yaml.lock")); err == nil {
		t.Errorf("a lock file was created beside the link")
	}
	if got := dirNames(t, h.Path("dotfiles/my-workspace")); strings.Join(got, ",") != ".repo.yaml.lock,repo.yaml" {
		t.Errorf("target directory holds %v, want only repo.yaml and .repo.yaml.lock (no temp file)", got)
	}
	for _, name := range dirNames(t, h.Path(".config/my-workspace")) {
		if strings.HasPrefix(name, ".repo.yaml") && name != "repo.yaml" {
			t.Errorf("stray file %q beside the link", name)
		}
	}

	saved := body
	r := add()
	if r.RC != 1 {
		t.Fatalf("repeated add rc = %d, want 1\n%s", r.RC, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "p72") {
		t.Errorf("repeated add does not name the existing profile p72:\n%s", r.Stderr)
	}
	if again := readFile(t, target); again != saved {
		t.Errorf("repeated add changed the target:\n--- before\n%s--- after\n%s", saved, again)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link not a symlink after the refused add: %v %v", fi, err)
	}
	if got := dirNames(t, h.Path("dotfiles/my-workspace")); strings.Join(got, ",") != ".repo.yaml.lock,repo.yaml" {
		t.Errorf("target directory holds %v after the refused add", got)
	}
}

// dirNames lists a directory's entry names, sorted.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}
