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
		// `repo <Tab>` also offers the sub-commands (TestRepoComplete); this test is
		// about the profile aliases.
		var vals, targets []string
		for _, c := range ans.Candidates {
			if _, isSub := findSubcommand(c.Value); isSub {
				continue
			}
			vals = append(vals, c.Value)
			targets = append(targets, c.Value)
		}
		ans.Candidates = ans.Candidates[len(ans.Candidates)-len(targets):]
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

// repoCompleteCtx registers notes and p72 (project prod, version 7.2) whose
// folders exist under $HOME/work, and returns the context.
func repoCompleteCtx(t *testing.T) (addonsdk.Context, string) {
	t.Helper()
	ctx := completeCtx(t, `schema: 1
profiles:
  - alias: notes
    parent: ~/work
    dir: notes
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
`)
	home := os.Getenv("HOME")
	for _, d := range []string{"work/notes", "work/prod-7.2/src/main", "work/prod-7.2/docs", "work/prod-7.2/.hidden", "work/other"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return ctx, home
}

func completeWords(t *testing.T, ctx addonsdk.Context, cmdID string, words ...string) protocol.CompleteAnswer {
	t.Helper()
	ans, err := Complete(ctx, cmdID, words)
	if err != nil {
		t.Fatal(err)
	}
	if ans.Candidates == nil {
		t.Fatalf("%v: a nil candidate list (the answer must be an empty list)", words)
	}
	return ans
}

// TestRepoComplete (FB-03, D-05, D-08): the repo command completes sub-commands
// (canonical names and aliases, described by their summary), flags with their help
// lines, profile targets after edit and rm, fixed values after --ref-type, folders
// after the DIR flags, and sub-folders; commands that need a remote or a free-form
// value complete nothing.
func TestRepoComplete(t *testing.T) {
	ctx, home := repoCompleteCtx(t)

	t.Run("first word offers sub-commands and aliases", func(t *testing.T) {
		ans := completeWords(t, ctx, "repo", "")
		got := candValues(ans.Candidates)
		for _, want := range []string{"add", "register", "clone", "edit", "ls", "list", "mv", "move", "rm", "remove", "scan", "notes", "p72"} {
			if !slices.Contains(got, want) {
				t.Errorf("repo <Tab> lacks %q: %q", want, got)
			}
		}
		if ans.NoSpace {
			t.Error("sub-commands and aliases take a space")
		}
		for _, c := range ans.Candidates {
			switch c.Value {
			case "clone":
				if c.Description != cloneSpec(&cloneOptions{}).Summary {
					t.Errorf("clone is described as %q, want its summary", c.Description)
				}
			case "p72":
				if c.Description != "prod  7.2  ~/work/prod-7.2" {
					t.Errorf("p72 is described as %q", c.Description)
				}
			case "register":
				if c.Description != addSpec(&addOptions{}).Summary {
					t.Errorf("an alias of a sub-command carries the summary: %q", c.Description)
				}
			}
		}
		if got := candValues(completeWords(t, ctx, "repo", "ed").Candidates); !reflect.DeepEqual(got, []string{"edit"}) {
			t.Errorf("repo ed = %q", got)
		}
		if got := candValues(completeWords(t, ctx, "repo", "n").Candidates); !reflect.DeepEqual(got, []string{"notes"}) {
			t.Errorf("repo n = %q", got)
		}
		if got := candValues(completeWords(t, ctx, "repo", "-").Candidates); !reflect.DeepEqual(got, []string{"-h", "--help"}) {
			t.Errorf("repo - = %q", got)
		}
	})

	t.Run("sub-commands do not leak into jump", func(t *testing.T) {
		if got := candValues(completeWords(t, ctx, "jump", "").Candidates); !reflect.DeepEqual(got, []string{"notes", "p72"}) {
			t.Errorf("rj <Tab> = %q, want the aliases only", got)
		}
	})

	t.Run("targets after edit and rm", func(t *testing.T) {
		for _, sub := range []string{"edit", "rm", "remove"} {
			ans := completeWords(t, ctx, "repo", sub, "")
			if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"notes", "p72"}) {
				t.Errorf("repo %s <Tab> = %q", sub, got)
			}
			if ans.NoSpace {
				t.Errorf("repo %s <Tab>: a target takes a space", sub)
			}
		}
		if got := candValues(completeWords(t, ctx, "repo", "rm", "no").Candidates); !reflect.DeepEqual(got, []string{"notes"}) {
			t.Errorf("repo rm no = %q", got)
		}
		if got := completeWords(t, ctx, "repo", "edit", "p72", ""); len(got.Candidates) != 0 {
			t.Errorf("edit takes one target: %q", candValues(got.Candidates))
		}
		if got := candValues(completeWords(t, ctx, "repo", "edit", "--alias", "x", "p").Candidates); !reflect.DeepEqual(got, []string{"p72"}) {
			t.Errorf("a flag and its value before the target are not positionals: %q", got)
		}
	})

	t.Run("mv: a target, then a folder only for a path", func(t *testing.T) {
		for _, sub := range []string{"mv", "move"} {
			if got := candValues(completeWords(t, ctx, "repo", sub, "p7").Candidates); !reflect.DeepEqual(got, []string{"p72"}) {
				t.Errorf("repo %s p7 = %q", sub, got)
			}
		}
		if got := candValues(completeWords(t, ctx, "repo", "mv", "").Candidates); !reflect.DeepEqual(got, []string{"notes", "p72"}) {
			t.Errorf("repo mv <Tab> = %q", got)
		}
		ans := completeWords(t, ctx, "repo", "mv", "p72", "~/wo")
		if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"~/work/"}) || !ans.NoSpace {
			t.Errorf("repo mv p72 ~/wo = %q (no space %v), want [~/work/] with no space", got, ans.NoSpace)
		}
		ans = completeWords(t, ctx, "repo", "mv", "p72", "~/work/n")
		if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"~/work/notes/"}) {
			t.Errorf("repo mv p72 ~/work/n = %q", got)
		}
		if got := completeWords(t, ctx, "repo", "mv", "p72", "pro"); len(got.Candidates) != 0 {
			t.Errorf("a bare new name completes nothing: %q", candValues(got.Candidates))
		}
		if got := completeWords(t, ctx, "repo", "mv", "p72", "x", ""); len(got.Candidates) != 0 {
			t.Errorf("mv takes two arguments: %q", candValues(got.Candidates))
		}
		if got := candValues(completeWords(t, ctx, "repo", "m").Candidates); !reflect.DeepEqual(got, []string{"move", "mv"}) {
			t.Errorf("repo m = %q, want move and mv", got)
		}
	})

	t.Run("relocate: the registered parent folders, then any folder", func(t *testing.T) {
		ans := completeWords(t, ctx, "repo", "relocate", "~/w")
		if len(ans.Candidates) != 1 || ans.Candidates[0].Value != "~/work" || ans.Candidates[0].Description != "2 profiles" {
			t.Errorf("repo relocate ~/w = %+v", ans.Candidates)
		}
		if got := candValues(completeWords(t, ctx, "repo", "relocate", "~/x").Candidates); len(got) != 0 {
			t.Errorf("repo relocate ~/x = %q", got)
		}
		ans = completeWords(t, ctx, "repo", "relocate", "~/work", "~/wo")
		if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"~/work/"}) {
			t.Errorf("repo relocate ~/work ~/wo = %q", got)
		}
		if got := candValues(completeWords(t, ctx, "repo", "relocate", "--d").Candidates); !reflect.DeepEqual(got, []string{"--dry-run"}) {
			t.Errorf("repo relocate --d = %q", got)
		}
		if got := candValues(completeWords(t, ctx, "repo", "relocate", "--i").Candidates); !reflect.DeepEqual(got, []string{"--include-missing"}) {
			t.Errorf("repo relocate --i = %q", got)
		}
		if got := completeWords(t, ctx, "repo", "relocate", "a", "b", ""); len(got.Candidates) != 0 {
			t.Errorf("relocate takes two arguments: %q", candValues(got.Candidates))
		}
		if got := candValues(completeWords(t, ctx, "repo", "rel").Candidates); !reflect.DeepEqual(got, []string{"relocate"}) {
			t.Errorf("repo rel = %q", got)
		}
	})

	t.Run("flags with help lines", func(t *testing.T) {
		ans := completeWords(t, ctx, "repo", "clone", "--re")
		if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"--ref"}) {
			t.Fatalf("repo clone --re = %q", got)
		}
		if want := "branch or tag to check out (default: pick one, or the remote's default branch)"; ans.Candidates[0].Description != want {
			t.Errorf("--ref is described as %q, want %q", ans.Candidates[0].Description, want)
		}
		ans = completeWords(t, ctx, "repo", "add", "--ref")
		if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"--ref", "--ref-type"}) {
			t.Fatalf("repo add --ref = %q", got)
		}
		if ans.Candidates[1].Description != "branch, tag or commit" {
			t.Errorf("--ref-type is described as %q", ans.Candidates[1].Description)
		}
		if got := candValues(completeWords(t, ctx, "repo", "scan", "--").Candidates); !reflect.DeepEqual(got, []string{"--depth", "--yes", "--help"}) {
			t.Errorf("repo scan -- = %q", got)
		}
		if got := candValues(completeWords(t, ctx, "repo", "ls", "-").Candidates); !reflect.DeepEqual(got, []string{"--help"}) {
			t.Errorf("repo ls - = %q", got)
		}
	})

	t.Run("fixed values after --ref-type", func(t *testing.T) {
		for _, sub := range []string{"add", "edit"} {
			words := []string{sub, "--ref-type", ""}
			if sub == "edit" {
				words = []string{"edit", "p72", "--ref-type", ""}
			}
			ans := completeWords(t, ctx, "repo", words...)
			if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"branch", "tag", "commit"}) {
				t.Errorf("repo %s --ref-type = %q", sub, got)
			}
			if ans.NoSpace {
				t.Errorf("repo %s --ref-type: a value takes a space", sub)
			}
		}
		if got := candValues(completeWords(t, ctx, "repo", "add", "--ref-type", "t").Candidates); !reflect.DeepEqual(got, []string{"tag"}) {
			t.Errorf("--ref-type t = %q", got)
		}
	})

	t.Run("folders after DIR values", func(t *testing.T) {
		for _, words := range [][]string{
			{"add", "--path", "~/wo"},
			{"edit", "p72", "--path", "~/wo"},
			{"clone", "git@host:x.git", "--parent", "~/wo"},
			{"scan", "~/wo"},
			{"scan", "--yes", "~/wo"},
		} {
			ans := completeWords(t, ctx, "repo", words...)
			if got := candValues(ans.Candidates); !reflect.DeepEqual(got, []string{"~/work/"}) || !ans.NoSpace {
				t.Errorf("repo %v = %q (no space %v), want [~/work/] with no space", words, got, ans.NoSpace)
			}
		}
		ans := completeWords(t, ctx, "repo", "scan", home+"/work/")
		if want := []string{home + "/work/notes/", home + "/work/other/", home + "/work/prod-7.2/"}; !reflect.DeepEqual(candValues(ans.Candidates), want) {
			t.Errorf("an absolute path completes as typed: %q, want %q", candValues(ans.Candidates), want)
		}
	})

	t.Run("nothing for remote refs, free text and a second DIR", func(t *testing.T) {
		for _, words := range [][]string{
			{"clone", ""},
			{"clone", "git@host:x.git", ""},
			{"clone", "git@host:x.git", "--ref", ""},
			{"clone", "--dir", ""},
			{"add", "--alias", ""},
			{"add", ""},
			{"scan", "~/work", ""},
			{"ls", ""},
			{"add", "--ref=ma"},
			{"nosuchsub", "x/"},
		} {
			if ans := completeWords(t, ctx, "repo", words...); len(ans.Candidates) != 0 {
				t.Errorf("repo %q = %q, want nothing", words, candValues(ans.Candidates))
			}
		}
	})

	t.Run("sub-folders of a profile", func(t *testing.T) {
		ans := completeWords(t, ctx, "repo", "p72/")
		if want := []string{"p72/docs/", "p72/src/"}; !reflect.DeepEqual(candValues(ans.Candidates), want) || !ans.NoSpace {
			t.Errorf("repo p72/ = %q (no space %v), want %q", candValues(ans.Candidates), ans.NoSpace, want)
		}
		ans = completeWords(t, ctx, "jump", "p72/src/m")
		if want := []string{"p72/src/main/"}; !reflect.DeepEqual(candValues(ans.Candidates), want) || !ans.NoSpace {
			t.Errorf("rj p72/src/m = %q (no space %v), want %q", candValues(ans.Candidates), ans.NoSpace, want)
		}
		if ans := completeWords(t, ctx, "jump", "p72/."); !reflect.DeepEqual(candValues(ans.Candidates), []string{"p72/.hidden/"}) {
			t.Errorf("rj p72/. = %q", candValues(ans.Candidates))
		}
		// The directory name and the project-version tiers resolve the head too, a
		// fuzzy guess never does.
		for _, head := range []string{"prod-7.2", "prod_7.2", "prod7.2"} {
			if ans := completeWords(t, ctx, "jump", head+"/d"); !reflect.DeepEqual(candValues(ans.Candidates), []string{head + "/docs/"}) {
				t.Errorf("rj %s/d = %q", head, candValues(ans.Candidates))
			}
		}
		for _, head := range []string{"p7", "prd", "nosuch", "", "-x"} {
			if ans := completeWords(t, ctx, "jump", head+"/"); len(ans.Candidates) != 0 {
				t.Errorf("rj %s/ = %q, want nothing (no fuzzy guess)", head, candValues(ans.Candidates))
			}
		}
		if ans := completeWords(t, ctx, "jump", "p72/../.."); len(ans.Candidates) != 0 {
			t.Errorf("rj p72/../.. = %q, want nothing", candValues(ans.Candidates))
		}
	})
}

// TestDirValues (D-05, D-06): folders one level per call, ~ kept as typed, the dot
// rule as for sub-folders, nothing for another user's home or a path that is not
// there.
func TestDirValues(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"work/a", "work/b b", "work/.dot", "work/file"} {
		p := filepath.Join(home, d)
		if d == "work/file" {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		typed string
		want  []string
	}{
		{"~", []string{"~/"}},
		{"~/", []string{"~/work/"}},
		{"~/wo", []string{"~/work/"}},
		{"~/work/", []string{"~/work/a/", "~/work/b b/"}},
		{"~/work/b", []string{"~/work/b b/"}},
		{"~/work/.", []string{"~/work/.dot/"}},
		{"~/work/file/", nil},
		{"~/nope/", nil},
		{"~other/", nil},
		{"~other", nil},
		{home + "/work/a", []string{home + "/work/a/"}},
		{home + "/work/", []string{home + "/work/a/", home + "/work/b b/"}},
	} {
		got := candValues(dirValues(home, tc.typed))
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("dirValues(%q) = %q, want %q", tc.typed, got, tc.want)
		}
	}
	t.Run("relative to the current folder", func(t *testing.T) {
		t.Chdir(filepath.Join(home, "work"))
		if got := candValues(dirValues(home, "")); !reflect.DeepEqual(got, []string{"a/", "b b/"}) {
			t.Errorf("dirValues(\"\") = %q", got)
		}
		if got := candValues(dirValues(home, "b")); !reflect.DeepEqual(got, []string{"b b/"}) {
			t.Errorf("dirValues(b) = %q", got)
		}
		if got := candValues(dirValues(home, "./a")); !reflect.DeepEqual(got, []string{"./a/"}) {
			t.Errorf("dirValues(./a) = %q", got)
		}
	})
}

// TestParentValues: every stored parent and its ancestors, ~ form, never ~ or /,
// each counted by the profiles in or under it.
func TestParentValues(t *testing.T) {
	home := "/home/u"
	ps := []Profile{
		{Parent: "~/work/team", Dir: "a"},
		{Parent: "/home/u/work", Dir: "b"},
		{Parent: "~/work/team/deep", Dir: "c"},
		{Parent: "/data/repos", Dir: "d"},
		{Parent: "", Dir: "e"},
	}
	type cand struct{ v, d string }
	var got []cand
	for _, c := range parentValues(ps, home, "") {
		got = append(got, cand{c.Value, c.Description})
	}
	want := []cand{
		{"/data", "1 profile"}, {"/data/repos", "1 profile"},
		{"~/work", "3 profiles"}, {"~/work/team", "2 profiles"}, {"~/work/team/deep", "1 profile"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parentValues = %v, want %v", got, want)
	}
	if got := parentValues(ps, home, "~/work/t"); len(got) != 2 {
		t.Errorf("prefix ~/work/t = %v", got)
	}
}
