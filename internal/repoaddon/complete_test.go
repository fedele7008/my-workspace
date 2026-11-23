package repoaddon

import (
	"os"
	"path/filepath"
	"testing"

	"my-workspace/pkg/addonsdk"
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
