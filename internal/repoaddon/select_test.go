package repoaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func registeredDirs(t *testing.T, a *App) []string {
	t.Helper()
	ps, _, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, p := range ps {
		dirs = append(dirs, p.Dir)
	}
	return dirs
}

func TestScanSelectDefaultsToAll(t *testing.T) {
	a, _, errs, _ := scanApp(t, branchFacts("git@h:t/p.git"), "p-1", "p-2", "p-3")
	master := fakeTTY(t)
	if _, err := master.WriteString("0\n"); err != nil { // confirm at once
		t.Fatal(err)
	}
	if code := runScan(a, []string{filepath.Join(a.Home, "work")}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if got := registeredDirs(t, a); strings.Join(got, ",") != "p-1,p-2,p-3" {
		t.Errorf("registered %v, want all three pre-selected", got)
	}
}

func TestScanSelectDeselect(t *testing.T) {
	a, _, errs, _ := scanApp(t, branchFacts("git@h:t/p.git"), "p-1", "p-2", "p-3")
	master := fakeTTY(t)
	if _, err := master.WriteString("1\n0\n"); err != nil { // toggle the first off, confirm
		t.Fatal(err)
	}
	if code := runScan(a, []string{filepath.Join(a.Home, "work")}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if got := registeredDirs(t, a); strings.Join(got, ",") != "p-2,p-3" {
		t.Errorf("registered %v, want p-2,p-3", got)
	}
	if !strings.Contains(errs(), "registered 2 new clone(s)") {
		t.Errorf("stderr:\n%s", errs())
	}
}

func TestScanSelectOffersOnlyNewClones(t *testing.T) {
	a, _, errs, _ := scanApp(t, branchFacts("git@h:t/p.git"), "p-1", "p-2")
	addProfiles(t, a, Profile{Parent: "~/work", Dir: "p-1", Project: "p", Ref: "release/p-1", RefType: "branch"})
	master := fakeTTY(t)
	// With p-1 registered the only option is p-2: toggling "1" would deselect it.
	if _, err := master.WriteString("0\n"); err != nil {
		t.Fatal(err)
	}
	if code := runScan(a, []string{filepath.Join(a.Home, "work")}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if got := registeredDirs(t, a); strings.Join(got, ",") != "p-1,p-2" {
		t.Errorf("registered %v", got)
	}
	if !strings.Contains(errs(), "registered 1 new clone(s)") {
		t.Errorf("stderr:\n%s", errs())
	}
}

func TestScanSelectNothingChosen(t *testing.T) {
	a, _, errs, file := scanApp(t, branchFacts("git@h:t/p.git"), "p-1")
	master := fakeTTY(t)
	if _, err := master.WriteString("1\n0\n"); err != nil {
		t.Fatal(err)
	}
	if code := runScan(a, []string{filepath.Join(a.Home, "work")}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("an empty selection created repo.yaml")
	}
}

func TestScanSelectCancelWritesNothing(t *testing.T) {
	a, _, errs, file := scanApp(t, branchFacts("git@h:t/p.git"), "p-1", "p-2")
	master := fakeTTY(t)
	if _, err := master.WriteString("1\n\x04"); err != nil { // a toggle, then end of input
		t.Fatal(err)
	}
	if code := runScan(a, []string{filepath.Join(a.Home, "work")}); code != 130 {
		t.Fatalf("rc = %d, want 130; stderr %q", code, errs())
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a cancelled selection created repo.yaml")
	}
}

func TestScanYesSkipsTheSelection(t *testing.T) {
	a, _, errs, _ := scanApp(t, branchFacts("git@h:t/p.git"), "p-1")
	fakeTTY(t) // a terminal exists, but --yes must not ask
	if code := runScan(a, []string{filepath.Join(a.Home, "work"), "--yes"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if got := registeredDirs(t, a); len(got) != 1 {
		t.Errorf("registered %v", got)
	}
}

func TestCloneAsksForWhatItCannotInfer(t *testing.T) {
	url := "/srv/x/.git" // the last segment defeats the project inference
	a, _, errb, _ := manageApp(t, "")
	noTTY(t)
	if code := a.clone([]string{url, "release/7.2"}); code != 2 || !strings.Contains(errb.String(), "--project") {
		t.Errorf("no terminal: rc = %d, stderr %q, want 2 naming --project", code, errb.String())
	}

	// On a terminal a cancelled form clones nothing and creates nothing.
	errb.Reset()
	master := fakeTTY(t)
	if _, err := master.WriteString("\x04"); err != nil {
		t.Fatal(err)
	}
	if code := a.clone([]string{url, "release/7.2"}); code != 130 {
		t.Errorf("cancelled form: rc = %d, want 130; stderr %q", code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(a.Home, "work")); err == nil {
		t.Error("a cancelled clone form created the work directory")
	}
}
