package repoaddon

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func completeCtx(t *testing.T, yaml string) addonsdk.Context {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := filepath.Join(home, "repo.yaml")
	if yaml != "" {
		if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return addonsdk.Context{AddonConfig: p}
}

// TestCompleteAliases (FB-03, D-05): jump and repo complete aliases, falling back
// to the directory name, sorted, with project, version and the collapsed path as
// the description; anything wrong is an empty answer, never an error.
func TestCompleteAliases(t *testing.T) {
	ctx := completeCtx(t, `schema: 1
profiles:
  - alias: p73
    parent: ~/work
    dir: prod-7.3
    project: prod
    version: "7.3"
  - alias: notes
    parent: ~/work
    dir: notes
  - parent: ~/work
    dir: bare
`)
	for _, id := range []string{"jump", "repo"} {
		ans, err := Complete(ctx, id, []string{""})
		if err != nil {
			t.Fatal(err)
		}
		var vals []string
		for _, c := range ans.Candidates {
			vals = append(vals, c.Value)
		}
		if len(vals) != 3 || vals[0] != "bare" || vals[1] != "notes" || vals[2] != "p73" {
			t.Fatalf("%s: values = %q, want [bare notes p73]", id, vals)
		}
		if got, want := ans.Candidates[2].Description, "prod  7.3  ~/work/prod-7.3"; got != want {
			t.Errorf("%s: description = %q, want %q", id, got, want)
		}
		if got, want := ans.Candidates[1].Description, "~/work/notes"; got != want {
			t.Errorf("%s: description without project = %q, want %q", id, got, want)
		}
	}

	ans, _ := Complete(ctx, "jump", []string{"x", "p"})
	if len(ans.Candidates) != 1 || ans.Candidates[0].Value != "p73" {
		t.Errorf("prefix p = %+v", ans.Candidates)
	}
	for name, words := range map[string][]string{"a slash is the sub-folder case": {"p73/"}, "no match": {"zz"}} {
		if a, err := Complete(ctx, "jump", words); err != nil || len(a.Candidates) != 0 {
			t.Errorf("%s: %+v, %v", name, a, err)
		}
	}
	if a, err := Complete(ctx, "other", []string{""}); err != nil || len(a.Candidates) != 0 {
		t.Errorf("another command id: %+v, %v", a, err)
	}
}

func TestCompleteNeverFails(t *testing.T) {
	for name, yaml := range map[string]string{"no file": "", "not yaml": "schema: [\n", "newer schema": "schema: 99\nprofiles: []\n"} {
		ctx := completeCtx(t, yaml)
		a, err := Complete(ctx, "jump", []string{""})
		if err != nil || a.Candidates == nil || len(a.Candidates) != 0 {
			t.Errorf("%s: %+v, %v, want an empty non-nil list", name, a, err)
		}
	}
	t.Setenv("HOME", "")
	if a, err := Complete(addonsdk.Context{AddonConfig: "/x/repo.yaml"}, "jump", []string{""}); err != nil || len(a.Candidates) != 0 {
		t.Errorf("no HOME: %+v, %v", a, err)
	}
	if a, err := Complete(addonsdk.Context{}, "jump", []string{""}); err != nil || len(a.Candidates) != 0 {
		t.Errorf("no MW_ADDON_CONFIG: %+v, %v", a, err)
	}
}

// repoWithFolders makes a repository folder with the given sub-folders (a name
// ending in "/" is a folder, anything else a file) and returns its path.
func repoWithFolders(t *testing.T, dirs ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range dirs {
		p := filepath.Join(root, d)
		if strings.HasSuffix(d, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func candValues(cs []protocol.CompleteCandidate) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.Value)
	}
	return out
}

// TestSubFolders (D-06, T-03.2-52): one folder level per call, files and hidden
// folders left out until a "." is typed, the typed text kept as the prefix of
// every candidate, and nothing outside the repository ever listed.
func TestSubFolders(t *testing.T) {
	root := repoWithFolders(t, "src/main/", "src/test/", "docs/", ".hidden/", ".git/", "README.md", "src/notes.txt")

	t.Run("first level", func(t *testing.T) {
		got, ok := subFolders(root, "")
		if want := []string{"docs/", "src/"}; !ok || !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("subFolders(\"\") = %q, %v, want %q (no files, no dot folders)", candValues(got), ok, want)
		}
		for _, c := range got {
			if c.Description != "" {
				t.Errorf("a folder candidate has no description: %+v", c)
			}
		}
	})
	t.Run("a partial name", func(t *testing.T) {
		got, _ := subFolders(root, "s")
		if want := []string{"src/"}; !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("got %q, want %q", candValues(got), want)
		}
	})
	t.Run("one level deeper keeps the typed folders", func(t *testing.T) {
		got, ok := subFolders(root, "src/")
		if want := []string{"src/main/", "src/test/"}; !ok || !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("got %q, %v, want %q", candValues(got), ok, want)
		}
		got, _ = subFolders(root, "src/m")
		if want := []string{"src/main/"}; !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("got %q, want %q", candValues(got), want)
		}
		got, _ = subFolders(root, "./src/m")
		if want := []string{"./src/main/"}; !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("a typed ./ stays in the candidate: got %q, want %q", candValues(got), want)
		}
	})
	t.Run("dot rule", func(t *testing.T) {
		got, _ := subFolders(root, ".")
		if want := []string{".git/", ".hidden/"}; !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("got %q, want %q", candValues(got), want)
		}
		got, _ = subFolders(root, ".h")
		if want := []string{".hidden/"}; !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("got %q, want %q", candValues(got), want)
		}
	})
	t.Run("unreadable or missing is nothing", func(t *testing.T) {
		if got, ok := subFolders(root, "nope/"); ok || len(got) != 0 {
			t.Errorf("a folder that does not exist: %q, %v", candValues(got), ok)
		}
		if got, ok := subFolders(root, "README.md/"); ok || len(got) != 0 {
			t.Errorf("a file: %q, %v", candValues(got), ok)
		}
		if got, ok := subFolders(filepath.Join(root, "gone"), ""); ok || len(got) != 0 {
			t.Errorf("a missing repository: %q, %v", candValues(got), ok)
		}
	})
	t.Run("names with shell syntax come back as plain data", func(t *testing.T) {
		weird := repoWithFolders(t, "a b/", "it's/", "$(touch PWNED)/", `x"y/`, "new\nline/")
		got, _ := subFolders(weird, "")
		want := []string{"$(touch PWNED)/", "a b/", "it's/", `x"y/`}
		if !reflect.DeepEqual(candValues(got), want) {
			t.Fatalf("got %q, want %q (a name with a newline is left out)", candValues(got), want)
		}
	})
}

// TestSubFoldersContainment (T-03.2-52): ".." never leaves the repository, even
// when the walk would come back in; a symlink to a folder inside is followed, a
// symlink to a folder outside is offered as a name but never listed.
func TestSubFoldersContainment(t *testing.T) {
	outside := repoWithFolders(t, "secret/")
	root := repoWithFolders(t, "src/main/", "docs/")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "src"), filepath.Join(root, "alias-src")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "docs", "nothing"), filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}

	for _, typed := range []string{"../", "../..", "../../", "src/../../", "src/../../../"} {
		if got, ok := subFolders(root, typed); ok || len(got) != 0 {
			t.Errorf("subFolders(%q) = %q, %v, want a refusal", typed, candValues(got), ok)
		}
	}
	if got, _ := subFolders(root, ".."); len(got) != 0 {
		t.Errorf("a partial name \"..\" matches nothing inside the repository: %q", candValues(got))
	}
	// Lexical, as jump: a walk that comes back inside is not a way out.
	want := []string{"src/../alias-src/", "src/../docs/", "src/../escape/", "src/../src/"}
	if got, ok := subFolders(root, "src/../"); !ok || !reflect.DeepEqual(candValues(got), want) {
		t.Errorf("a walk that stays inside is fine: %q, %v, want %q", candValues(got), ok, want)
	}

	got, _ := subFolders(root, "")
	for _, want := range []string{"alias-src/", "docs/", "escape/", "src/"} {
		if !slices.Contains(candValues(got), want) {
			t.Errorf("first level lacks %q: %q", want, candValues(got))
		}
	}
	if slices.Contains(candValues(got), "dangling/") {
		t.Errorf("a dangling symlink is not a folder: %q", candValues(got))
	}
	if got, ok := subFolders(root, "escape/"); ok || len(got) != 0 {
		t.Errorf("the contents of a symlink that leaves the repository were listed: %q, %v", candValues(got), ok)
	}
	if got, ok := subFolders(root, "alias-src/"); !ok || !reflect.DeepEqual(candValues(got), []string{"alias-src/main/"}) {
		t.Errorf("a symlink inside the repository is followed: %q, %v", candValues(got), ok)
	}
}
