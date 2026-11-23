//go:build linux

package shelltest

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// treeSnapshot is every entry under dir as `rel=content` lines (folders as `rel/`),
// sorted, for an equality check of a whole folder.
func treeSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.Type().IsRegular() {
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			lines = append(lines, rel+"="+string(b))
		} else {
			lines = append(lines, rel+"/")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// treesAskSetup exports a workspace with one never-pushed repo, `solo`, together
// with its working tree, from a first home, and returns a second home that has the
// repo add-on enabled and a different folder already standing where `solo`
// belongs (~/work/solo), the bundle path, and the content of the original tree.
func treesAskSetup(t *testing.T) (hB *Home, bundle, original string) {
	t.Helper()
	hA := NewHome(t)
	enableRepo(hA)
	hA.WriteFile("work/solo/.git/HEAD", "ref: refs/heads/main\n")
	hA.WriteFile("work/solo/tracked.txt", "from the bundle\n")
	hA.WriteFile("work/solo/src/main.go", "package main\n")
	if r := runCore(t, hA, nil, "run", "repo", "repo", "--", "add", "--path", hA.Path("work/solo"), "--project", "solo", "--ref", "main"); r.RC != 0 {
		t.Fatalf("repo add rc = %d\n%s", r.RC, r.Stderr)
	}
	out := hA.Path("out/ws.mwbundle")
	if r := runCore(t, hA, []string{"MW_BUNDLE_PASSWORD=" + pwTestPassword}, "export", out, "--with-trees=solo"); r.RC != 0 {
		t.Fatalf("export rc = %d\n%s", r.RC, r.Stderr)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	hB = NewHome(t)
	enableRepo(hB)
	hB.WriteFile("in/ws.mwbundle", string(raw))
	hB.WriteFile("work/solo/mine.txt", "my own work, not in the bundle\n")
	return hB, hB.Path("in/ws.mwbundle"), treeSnapshot(t, hA.Path("work/solo"))
}

// TestImportTreesAsk (D-21, FB-13): on a terminal, a tree whose folder already
// exists is asked about, per repo.
func TestImportTreesAsk(t *testing.T) {
	RequireContainer(t)
	env := []string{"MW_BUNDLE_PASSWORD=" + pwTestPassword}

	// beside: the answer n restores the tree as ~/work/solo.imported and leaves the
	// folder that was there exactly as it was.
	t.Run("beside", func(t *testing.T) {
		h, bundle, original := treesAskSetup(t)
		before := treeSnapshot(t, h.Path("work/solo"))
		r := ptyRunFull(t, h, env, []string{"import", bundle}, []Key{
			{WaitFor: "already exists", Send: "n\r"},
		})
		if r.Code != 0 {
			t.Fatalf("import exit = %d\n%s", r.Code, r.Transcript)
		}
		if got := treeSnapshot(t, h.Path("work/solo")); got != before {
			t.Errorf("the existing folder changed:\n got  %q\n want %q", got, before)
		}
		if got := treeSnapshot(t, h.Path("work/solo.imported")); got != original {
			t.Errorf("work/solo.imported differs from the bundle's tree:\n got  %q\n want %q", got, original)
		}
		if !strings.Contains(r.Transcript, "restored next to it as ~/work/solo.imported") {
			t.Errorf("no outcome line:\n%s", r.Transcript)
		}
	})
}
