package shelltest

import (
	"strings"
	"testing"
)

// seedCompleteHome enables the repo add-on and registers the profiles notes,
// p72 and p73, whose folders exist.
func seedCompleteHome(h *Home) {
	enableRepo(h)
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  - alias: notes
    parent: ~/work
    dir: notes
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
  - alias: p73
    parent: ~/work
    dir: prod-7.3
    project: prod
    version: "7.3"
`)
	for _, d := range []string{"notes", "prod-7.2", "prod-7.3"} {
		h.WriteFile("work/"+d+"/.keep", "")
	}
}

// TestCompleteBash (FB-03, SHELL-09, D-05, D-07): in a live bash `rj no<Tab>`
// completes the alias and Enter jumps there; `rj p<Tab><Tab>` lists both p7x
// aliases. It runs in the min lane (bash 4.4.20) and the latest one.
func TestCompleteBash(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	seedCompleteHome(h)
	s := Start(t, h, Bash, Interactive, StartOpts{})

	r := s.RunTab("rj no", "notes")
	if r.RC != 0 {
		t.Fatalf("rj no<Tab> rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	if want := h.Path("work/notes"); r.PWD != want {
		t.Fatalf("PWD after `rj no<Tab>` = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
	}

	// The prompt shows the current directory, which is now .../notes: go home so a
	// "notes" in the listing can only be a candidate.
	if r := s.Run("cd"); r.RC != 0 {
		t.Fatalf("cd rc = %d", r.RC)
	}
	listing := s.TabList("rj p", "p73")
	for _, want := range []string{"p72", "p73"} {
		if !strings.Contains(listing, want) {
			t.Errorf("`rj p<Tab><Tab>` listing lacks %q:\n%s", want, listing)
		}
	}
	if strings.Contains(listing, "notes") {
		t.Errorf("`rj p<Tab><Tab>` offered notes:\n%s", listing)
	}
}
