package shelltest

import "testing"

// seedPickerHome enables the repo add-on and registers three profiles of project
// prod: p710 (7.10), p72 (7.2) and old (6.9, whose directory is not created).
// With nothing used yet the picker lists them in that order (D-12: project, then
// natural-descending version).
func seedPickerHome(h *Home) {
	enableRepo(h)
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  - alias: p710
    parent: ~/work
    dir: p710
    project: prod
    version: "7.10"
    remote: git@example.com:team/prod.git
    ref: release/7.10
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
    remote: git@example.com:team/prod.git
    ref: release/7.2
  - alias: old
    parent: ~/work
    dir: prod-6.9
    project: prod
    version: "6.9"
    remote: git@example.com:team/prod.git
    ref: release/6.9
`)
	h.WriteFile("work/p710/.git/HEAD", "ref: refs/heads/release/7.10\n")
	h.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.2\n")
}

// TestRepoPicker (REPO-06): `rj` with no argument opens the core-drawn picker on
// the terminal; Down then Enter cds the live shell to the second row. Plan 02-13
// extends this to zsh, fish, the min lane, cancel and ambiguous targets.
func TestRepoPicker(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedPickerHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys("rj", Key{WaitFor: "3/3", Send: "\x1b[B\r"})
			if r.RC != 0 {
				t.Fatalf("rj rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if want := h.Path("work/prod-7.2"); r.PWD != want {
				t.Fatalf("PWD after Down+Enter = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
		})
	}
}

// TestRepoPickerStdoutClean (ADDON-06): the picker is never drawn on captured
// stdout. In `x="$(rj)"` the picker still opens on the terminal, Enter picks, and
// x stays empty because the only thing the add-on writes to stdout is nothing.
func TestRepoPickerStdoutClean(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedPickerHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys(`x="$(rj)"; printf '[%s]' "$x" > "$MW_OUT/x"`, Key{WaitFor: "3/3", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got := readFile(t, h.Path("out/x")); got != "[]" {
				t.Fatalf("captured stdout = %q, want %q\ntranscript:\n%s", got, "[]", s.Transcript())
			}
		})
	}
}
