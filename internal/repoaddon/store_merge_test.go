package repoaddon

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

const mergeBase = "# mine\nschema: 1\nprofiles:\n" +
	"  - alias: web\n    parent: ~/work\n    dir: web\n    project: web\n    version: 7.10\n    ref: develop\n" +
	"  - alias: tools\n    parent: ~/work\n    dir: tools\n    project: tools\n"

func mergeNames(ps []Profile) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name())
	}
	return out
}

// TestStoreMerge pins the classes of Store.Merge (D-13): every bundle profile is
// in exactly one of added, same, kept, alias-dropped and skipped, and the entries
// the target had are never changed.
func TestStoreMerge(t *testing.T) {
	prof := func(alias, dir, project, ref string) Profile {
		return Profile{Alias: alias, Parent: "~/work", Dir: dir, Project: project, Ref: ref}
	}
	t.Run("classes", func(t *testing.T) {
		s, file := newStore(t, mergeBase)
		in := []Profile{
			{Alias: "web", Parent: "~/work", Dir: "web", Project: "web", Version: "7.10", Ref: "develop"}, // equal
			prof("tools", "tools", "tools", "main"),                                                       // same path, ref differs
			prof("", "fresh", "fresh", ""),                                                                // new
			prof("web", "web2", "web", ""),                                                                // alias taken by the registered web
			prof("web", "web3", "web", ""),                                                                // alias taken again
			prof("dup", "dup1", "dup", ""),                                                                // new alias...
			prof("dup", "dup2", "dup", ""),                                                                // ...taken by the one added just before
			{Alias: "bad", Parent: "relative/dir", Dir: "bad", Project: "bad"},                            // not usable
			{Alias: "noproject", Parent: "~/work", Dir: "noproject"},                                      // not usable
		}
		res, err := s.Merge(in, MergeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := mergeNames(res.Same); !reflect.DeepEqual(got, []string{"web"}) {
			t.Errorf("Same = %v", got)
		}
		if len(res.Kept) != 1 || res.Kept[0].Profile.Dir != "tools" || !reflect.DeepEqual(res.Kept[0].Fields, []string{"ref"}) {
			t.Errorf("Kept = %+v, want tools differing in ref", res.Kept)
		}
		if got := mergeNames(res.Added); !reflect.DeepEqual(got, []string{"fresh", "dup"}) {
			t.Errorf("Added = %v", got)
		}
		if got := mergeNames(res.AliasDropped); !reflect.DeepEqual(got, []string{"web2", "web3", "dup2"}) {
			t.Errorf("AliasDropped = %v (a copy without its alias is named by its directory)", got)
		}
		wantLost := []AliasLoss{{"web", "web"}, {"web", "web"}, {"dup", "dup1"}}
		if !reflect.DeepEqual(res.AliasLost, wantLost) {
			t.Errorf("AliasLost = %v, want %v", res.AliasLost, wantLost)
		}
		if len(res.Skipped) != 2 || !strings.Contains(res.Skipped[0].Reason, "not an absolute path") || !strings.Contains(res.Skipped[1].Reason, "project is required") {
			t.Errorf("Skipped = %+v", res.Skipped)
		}
		got := fileText(t, file)
		if !strings.HasPrefix(got, "# mine\nschema: 1\nprofiles:\n") || !strings.Contains(got, "version: 7.10\n") || !strings.Contains(got, "ref: develop") {
			t.Errorf("the registered entries changed:\n%s", got)
		}
		if strings.Contains(got, "ref: main") {
			t.Errorf("a kept profile's field was written:\n%s", got)
		}
		loaded, _, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(loaded) != 2+5 {
			t.Errorf("repo.yaml holds %d profiles, want the 2 registered plus 5 new:\n%s", len(loaded), got)
		}
		for _, p := range loaded {
			if p.Dir == "web2" || p.Dir == "web3" || p.Dir == "dup2" {
				if p.Alias != "" {
					t.Errorf("%s was written with alias %q", p.Dir, p.Alias)
				}
			}
		}
	})

	t.Run("differing fields are named in repo.yaml order", func(t *testing.T) {
		s, _ := newStore(t, mergeBase)
		res, err := s.Merge([]Profile{{
			Alias: "other", Parent: "~/work", Dir: "web", Project: "x", Version: "1", Remote: "r", Ref: "main", RefType: "tag",
		}}, MergeOptions{DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"alias", "project", "version", "remote", "ref", "ref_type"}
		if len(res.Kept) != 1 || !reflect.DeepEqual(res.Kept[0].Fields, want) {
			t.Errorf("Kept = %+v, want fields %v", res.Kept, want)
		}
	})

	t.Run("a parent spelled with the absolute home equals ~/", func(t *testing.T) {
		s, _ := newStore(t, mergeBase)
		res, err := s.Merge([]Profile{{Alias: "tools", Parent: s.Home + "/work", Dir: "tools", Project: "tools"}}, MergeOptions{DryRun: true})
		if err != nil || len(res.Same) != 1 || len(res.Kept) != 0 {
			t.Errorf("Merge = %+v, %v, want the profile as the same one", res, err)
		}
	})

	t.Run("dry run classifies and leaves the file byte-identical", func(t *testing.T) {
		s, file := newStore(t, mergeBase)
		backups := 0
		res, err := s.Merge([]Profile{prof("", "fresh", "fresh", "")}, MergeOptions{DryRun: true, Backup: func() error { backups++; return nil }})
		if err != nil || len(res.Added) != 1 {
			t.Fatalf("Merge = %+v, %v", res, err)
		}
		if fileText(t, file) != mergeBase || backups != 0 {
			t.Errorf("a dry run changed the file or took a backup (%d):\n%s", backups, fileText(t, file))
		}
	})

	t.Run("backup runs once and only when something is written", func(t *testing.T) {
		s, file := newStore(t, mergeBase)
		var seenDuring string
		backups := 0
		backup := func() error { backups++; seenDuring = fileText(t, file); return nil }
		in := []Profile{prof("", "fresh", "fresh", ""), prof("", "fresh2", "fresh2", "")}
		if _, err := s.Merge(in, MergeOptions{Backup: backup}); err != nil {
			t.Fatal(err)
		}
		if backups != 1 || seenDuring != mergeBase {
			t.Errorf("backups = %d, file seen by the hook = %q, want 1 and the old file", backups, seenDuring)
		}
		// The same input again: everything is Same, nothing is written, no backup.
		after := fileText(t, file)
		res, err := s.Merge(in, MergeOptions{Backup: backup})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Same) != 2 || len(res.Added) != 0 || backups != 1 || fileText(t, file) != after {
			t.Errorf("second merge: %+v, backups %d; want everything same, no backup, no change", res, backups)
		}
	})

	t.Run("a failing backup aborts the write", func(t *testing.T) {
		s, file := newStore(t, mergeBase)
		boom := errors.New("backup folder is full")
		_, err := s.Merge([]Profile{prof("", "fresh", "fresh", "")}, MergeOptions{Backup: func() error { return boom }})
		if !errors.Is(err, boom) {
			t.Errorf("err = %v, want the backup's error", err)
		}
		if fileText(t, file) != mergeBase {
			t.Errorf("repo.yaml changed although the backup failed:\n%s", fileText(t, file))
		}
	})

	t.Run("a missing repo.yaml is created, with schema", func(t *testing.T) {
		s, file := newStore(t, "")
		backups := 0
		res, err := s.Merge([]Profile{prof("a", "a", "a", "")}, MergeOptions{Backup: func() error { backups++; return nil }})
		if err != nil || len(res.Added) != 1 || backups != 1 {
			t.Fatalf("Merge = %+v, %v", res, err)
		}
		if got := fileText(t, file); !strings.Contains(got, "schema: 1") || !strings.Contains(got, "alias: a") {
			t.Errorf("repo.yaml:\n%s", got)
		}
	})

	t.Run("nothing to merge into a missing file creates nothing", func(t *testing.T) {
		s, file := newStore(t, "")
		res, err := s.Merge([]Profile{{Parent: "x", Dir: "bad"}}, MergeOptions{})
		if err != nil || len(res.Skipped) != 1 {
			t.Fatalf("Merge = %+v, %v", res, err)
		}
		if _, err := os.Lstat(file); err == nil {
			t.Errorf("repo.yaml was created for a merge that added nothing")
		}
	})

	t.Run("a repo.yaml that does not parse is never rewritten", func(t *testing.T) {
		s, file := newStore(t, "profiles: [unclosed\n")
		if _, err := s.Merge([]Profile{prof("", "fresh", "fresh", "")}, MergeOptions{}); err == nil {
			t.Fatal("Merge into a broken file succeeded")
		}
		if fileText(t, file) != "profiles: [unclosed\n" {
			t.Errorf("a broken repo.yaml was rewritten")
		}
	})
}
