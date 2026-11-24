package repoaddon

import (
	"strings"
	"testing"
)

const reservedYAML = `schema: 1
profiles:
  - alias: move
    parent: ~/work
    dir: m
    project: prod
    ref: main
  - alias: ok
    parent: ~/work
    dir: ok
    project: prod
`

// TestReservedAliasStaysEditable (WR-01): an alias that a later release reserved
// is only refused when it is being set, never when an entry that already holds it
// is edited, repointed or imported.
func TestReservedAliasStaysEditable(t *testing.T) {
	isMove := func(p Profile) bool { return p.Dir == "m" }

	t.Run("Update of another field", func(t *testing.T) {
		s, file := newStore(t, reservedYAML)
		got, err := s.Update(isMove, func(p *Profile) error { p.Ref = "develop"; return nil })
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
		if got.Alias != "move" || !strings.Contains(fileText(t, file), "ref: develop") {
			t.Errorf("Update = %+v\n%s", got, fileText(t, file))
		}
	})
	t.Run("setting a reserved alias is still refused", func(t *testing.T) {
		s, _ := newStore(t, reservedYAML)
		_, err := s.Update(func(p Profile) bool { return p.Dir == "ok" }, func(p *Profile) error { p.Alias = "relocate"; return nil })
		if err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("Update to alias relocate = %v, want a reserved error", err)
		}
		_, err = s.Update(isMove, func(p *Profile) error { p.Alias = "mv"; return nil })
		if err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("changing move to mv = %v, want a reserved error", err)
		}
	})
	t.Run("UpdateEach repoints it", func(t *testing.T) {
		s, file := newStore(t, reservedYAML)
		res, err := s.UpdateEach(moveUnder, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res {
			if r.Err != nil {
				t.Errorf("%s: %v", r.Old.Name(), r.Err)
			}
		}
		if got := fileText(t, file); strings.Contains(got, "~/work") || !strings.Contains(got, "alias: move") {
			t.Errorf("repo.yaml:\n%s", got)
		}
	})
	t.Run("Merge keeps the registration and drops the alias", func(t *testing.T) {
		s, file := newStore(t, "schema: 1\nprofiles: []\n")
		in := []Profile{
			{Alias: "relocate", Parent: "~/work", Dir: "r", Project: "prod"},
			{Alias: "bad alias", Parent: "~/work", Dir: "b", Project: "prod"},
		}
		res, err := s.Merge(in, MergeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.AliasDropped) != 1 || res.AliasDropped[0].Dir != "r" || res.AliasDropped[0].Alias != "" {
			t.Fatalf("AliasDropped = %+v", res.AliasDropped)
		}
		if len(res.AliasLost) != 1 || res.AliasLost[0] != (AliasLoss{Alias: "relocate"}) {
			t.Errorf("AliasLost = %+v", res.AliasLost)
		}
		if len(res.Skipped) != 1 || res.Skipped[0].Profile.Dir != "b" {
			t.Errorf("a malformed alias must still skip the profile: %+v", res.Skipped)
		}
		if got := fileText(t, file); !strings.Contains(got, "dir: r") || strings.Contains(got, "alias: relocate") {
			t.Errorf("repo.yaml:\n%s", got)
		}
	})
}
