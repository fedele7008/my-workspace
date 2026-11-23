package shelltest

import (
	"os"
	"strings"
	"testing"
)

// importPassword is the bundle password the import tests use.
const importPassword = "correct-horse-battery"

// exportClonedHome builds home A of the import tests: the repo add-on enabled,
// one repository per ref cloned from the fixture remote under the alias of the
// same index, the hook installed in the rc file of hookShell (none when empty),
// and a bundle exported from it. It returns A and the bundle's bytes.
func exportClonedHome(t *testing.T, hookShell Shell, clones [][2]string) (*Home, string) {
	t.Helper()
	hA := NewHome(t)
	enableRepo(hA)
	remote := makeRemote(t, hA)
	for _, c := range clones {
		r := runCore(t, hA, []string{"MW_SHELL=bash"}, "run", "repo", "repo", "--", "clone", remote, c[0], "--alias", c[1], "--no-cd")
		if r.RC != 0 {
			t.Fatalf("repo clone %s rc = %d\n%s", c[0], r.RC, r.Stderr)
		}
	}
	if hookShell != "" {
		if r := runCore(t, hA, nil, "hook", "install", string(hookShell), "--yes"); r.RC != 0 {
			t.Fatalf("hook install %s rc = %d\n%s", hookShell, r.RC, r.Stderr)
		}
	}
	out := hA.Path("out/ws.mwbundle")
	if r := runCore(t, hA, []string{"MW_BUNDLE_PASSWORD=" + importPassword, "USER=alice"}, "export", out); r.RC != 0 {
		t.Fatalf("export rc = %d\n%s", r.RC, r.Stderr)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return hA, string(raw)
}

// TestImportThenShell (MIG-03, SC2, D-12, D-14): a workspace exported from a home
// whose rc file has the hook is imported with `import --yes` into a fresh home
// (another $HOME, another user, no checkouts, no rc file): the missing
// repository is cloned again from its stored ref, the hook is installed in that
// shell's rc file, and a new interactive shell started from that rc file runs
// `rj p72` into the clone.
func TestImportThenShell(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			_, raw := exportClonedHome(t, sh, [][2]string{{"release/7.2", "p72"}})

			hB := NewHome(t)
			hB.WriteFile("in/ws.mwbundle", raw)
			r := runCore(t, hB, []string{"MW_BUNDLE_PASSWORD=" + importPassword, "USER=bob"}, "import", hB.Path("in/ws.mwbundle"), "--yes")
			if r.RC != 0 {
				t.Fatalf("import --yes rc = %d\n%s", r.RC, r.Stderr)
			}
			for _, want := range []string{"cloning p72", "hook installed in", "repo: p72: cloned"} {
				if !strings.Contains(r.Stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, r.Stderr)
				}
			}
			if got := readFile(t, hB.Path("work/prod-7.2/BRANCH")); got != "release/7.2\n" {
				t.Errorf("BRANCH = %q, want release/7.2", got)
			}

			s := Start(t, hB, sh, Interactive, StartOpts{KeepRC: true})
			jr := s.Run("rj p72")
			if jr.RC != 0 {
				t.Fatalf("rj p72 rc = %d\ntranscript:\n%s", jr.RC, s.Transcript())
			}
			if want := hB.Path("work/prod-7.2"); jr.PWD != want {
				t.Fatalf("PWD after rj p72 = %q, want %q\ntranscript:\n%s", jr.PWD, want, s.Transcript())
			}
		})
	}
}
