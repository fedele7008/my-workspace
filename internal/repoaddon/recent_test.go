package repoaddon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNaturalLess(t *testing.T) {
	// Descending use: 7.10 before 7.9 before 7.2 before 6.9.
	asc := []string{"6.9", "7.2", "7.9", "7.10"}
	for i := range asc {
		for j := range asc {
			if got, want := NaturalLess(asc[i], asc[j]), i < j; got != want {
				t.Errorf("NaturalLess(%q, %q) = %v, want %v", asc[i], asc[j], got, want)
			}
		}
	}
	shuffled := []string{"7.2", "7.10", "6.9", "7.9"}
	slices.SortFunc(shuffled, func(a, b string) int {
		switch {
		case NaturalLess(b, a):
			return -1
		case NaturalLess(a, b):
			return 1
		}
		return 0
	})
	if want := []string{"7.10", "7.9", "7.2", "6.9"}; !slices.Equal(shuffled, want) {
		t.Errorf("descending sort = %v, want %v", shuffled, want)
	}

	t.Run("leading zeros are numerically equal, then lexical", func(t *testing.T) {
		if !NaturalLess("v007", "v7") || NaturalLess("v7", "v007") {
			t.Error("v007 must sort before v7 by the byte tie-break")
		}
		if !NaturalLess("v007", "v8") || NaturalLess("v8", "v007") {
			t.Error("v007 is numerically 7, below v8")
		}
	})
	t.Run("irreflexive, empty and prefixes", func(t *testing.T) {
		if NaturalLess("7.2", "7.2") {
			t.Error("a string is not less than itself")
		}
		if !NaturalLess("", "a") || NaturalLess("a", "") {
			t.Error("empty sorts first")
		}
		if !NaturalLess("7", "7.1") {
			t.Error("a prefix sorts first")
		}
	})
}

func TestOrder(t *testing.T) {
	home := "/home/u"
	mk := func(alias, project, version, dir string) Profile {
		return Profile{Alias: alias, Parent: "~/w", Dir: dir, Project: project, Version: version}
	}
	ps := []Profile{
		mk("zeta", "Zed", "1.0", "z"),
		mk("p72", "prod", "7.2", "p72"),
		mk("p710", "prod", "7.10", "p710"),
		mk("p79", "prod", "7.9", "p79"),
		mk("alpha", "alpha", "1.0", "a"),
		mk("old", "used", "1", "old"),
		mk("new", "used", "2", "new"),
		mk("twin2", "prod", "7.10", "twinb"),
		mk("twin1", "prod", "7.10", "twina"),
	}
	base := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	r := Recent{Version: 1, LastUsed: map[string]time.Time{
		ps[5].Path(home): base,
		ps[6].Path(home): base.Add(time.Hour),
	}}
	got := names(Order(ps, r, home))
	want := []string{
		"new", "old", // used, newest first
		"alpha",                  // project alpha
		"p710", "twin1", "twin2", // prod 7.10 (path tie-break: p710 < twina < twinb)
		"p79", "p72", // prod 7.9 then 7.2
		"zeta", // project Zed sorts case-insensitively last
	}
	if !slices.Equal(got, want) {
		t.Errorf("Order = %v\nwant    %v", got, want)
	}
	// The input is not reordered.
	if ps[0].Alias != "zeta" {
		t.Error("Order modified its input")
	}
}

func TestRecentRoundTrip(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 21, 9, 30, 0, 0, time.FixedZone("x", 3600))
	if err := Touch(dir, "/a/b", now); err != nil {
		t.Fatal(err)
	}
	if err := Touch(dir, "/a/c", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	r, err := LoadRecent(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.LastUsed["/a/b"]; !got.Equal(now) || got.Location() != time.UTC {
		t.Errorf("last used = %v, want %v in UTC", got, now)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "repo", "recent.json"))
	if !strings.Contains(string(data), `"version": 1`) || !strings.Contains(string(data), "2026-11-21T08:30:00Z") {
		t.Errorf("recent.json = %s", data)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "repo", "recent.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}

	if err := Rename(dir, "/a/b", "/a/renamed"); err != nil {
		t.Fatal(err)
	}
	if err := Forget(dir, "/a/c"); err != nil {
		t.Fatal(err)
	}
	r, _ = LoadRecent(dir)
	if _, ok := r.LastUsed["/a/renamed"]; !ok || len(r.LastUsed) != 1 {
		t.Errorf("after Rename and Forget: %v", r.LastUsed)
	}
}

func TestRecentMissingIsEmpty(t *testing.T) {
	dir := t.TempDir()
	r, err := LoadRecent(dir)
	if err != nil || len(r.LastUsed) != 0 {
		t.Errorf("LoadRecent on nothing = %+v, %v", r, err)
	}
	// Forget and Rename of unknown paths never create the file.
	if err := Forget(dir, "/x"); err != nil {
		t.Fatal(err)
	}
	if err := Rename(dir, "/x", "/y"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "repo", "recent.json")); !os.IsNotExist(err) {
		t.Errorf("recent.json created by a no-op: %v", err)
	}
	if r, err := LoadRecent(""); err != nil || len(r.LastUsed) != 0 {
		t.Errorf("empty state dir: %+v, %v", r, err)
	}
	if err := Touch("", "/x", time.Now()); err == nil {
		t.Error("Touch with no state dir should fail (the jump turns it into a warning)")
	}
}

func TestRecentCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repo", "recent.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, garbage := range []string{"{not json", "", "[]", `{"version":1,"last_used":{"/a":"yesterday"}}`} {
		if err := os.WriteFile(path, []byte(garbage), 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := LoadRecent(dir)
		if err == nil {
			t.Errorf("LoadRecent(%q): want an error", garbage)
		}
		if len(r.LastUsed) != 0 {
			t.Errorf("LoadRecent(%q): want an empty Recent, got %v", garbage, r.LastUsed)
		}
		if err := Touch(dir, "/a", time.Now()); err != nil {
			t.Fatalf("Touch over %q: %v", garbage, err)
		}
		if r, err := LoadRecent(dir); err != nil || len(r.LastUsed) != 1 {
			t.Errorf("after Touch over %q: %+v, %v; want one valid entry", garbage, r, err)
		}
	}

	t.Run("a newer version is reported and never overwritten", func(t *testing.T) {
		newer := `{"version":9,"last_used":{}}`
		if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadRecent(dir); err == nil {
			t.Error("LoadRecent of version 9: want an error")
		}
		if err := Touch(dir, "/a", time.Now()); err == nil {
			t.Error("Touch over version 9: want an error")
		}
		if data, _ := os.ReadFile(path); string(data) != newer {
			t.Errorf("file was rewritten: %s", data)
		}
	})
}
