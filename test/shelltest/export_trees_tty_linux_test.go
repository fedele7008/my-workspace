//go:build linux

package shelltest

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// treesExportHome is a home with the repo add-on enabled and three registered
// checkouts of different sizes: p72 (about 100 kB), p73 (about 200 kB) and notes
// (about 400 kB), none with a remote. Their ids are the aliases.
func treesExportHome(t *testing.T) *Home {
	t.Helper()
	h := NewHome(t)
	enableRepo(h)
	for _, r := range []struct {
		alias string
		size  int
	}{{"p72", 100_000}, {"p73", 200_000}, {"notes", 400_000}} {
		h.WriteFile("work/"+r.alias+"/.git/HEAD", "ref: refs/heads/main\n")
		h.WriteFile("work/"+r.alias+"/data.bin", strings.Repeat("x", r.size))
		add := runCore(t, h, nil, "run", "repo", "repo", "--", "add",
			"--path", h.Path("work/"+r.alias), "--alias", r.alias, "--project", r.alias, "--ref", "main")
		if add.RC != 0 {
			t.Fatalf("repo add %s rc = %d\n%s", r.alias, add.RC, add.Stderr)
		}
	}
	return h
}

// inspectBundle runs `my-workspace inspect` on a bundle and returns its stdout.
func inspectBundle(t *testing.T, h *Home, bundle string) string {
	t.Helper()
	cmd := exec.Command(coreBin, "inspect", bundle)
	cmd.Dir = h.Dir
	cmd.Env = append(h.Env(), "MW_BUNDLE_PASSWORD="+pwTestPassword)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("inspect: %v\n%s", err, stderr.String())
	}
	return stdout.String()
}

// leftovers lists everything in dir (the output folder of an export that wrote
// nothing): a bundle, its temporary file or a plaintext spool would show here.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// TestExportTreesChecklist (FB-13, D-18, D-20): on a terminal a bare --with-trees
// asks which repos to pack, with every repo ticked, its size and a live total;
// what is unticked stays out of the bundle. Ctrl-C while packing stops with 130
// and leaves no bundle, no temporary file and no spool.
func TestExportTreesChecklist(t *testing.T) {
	RequireContainer(t)
	env := []string{"TERM=xterm-256color", "MW_BUNDLE_PASSWORD=" + pwTestPassword}

	// A checklist: all three are offered ticked; moving to p73 and unticking it
	// packs p72 and notes only.
	t.Run("untick one", func(t *testing.T) {
		h := treesExportHome(t)
		out := h.Path("out/ws.mwbundle")
		r := ptyRunFull(t, h, env, []string{"export", out, "--with-trees"}, []Key{
			{WaitFor: "total:", Send: "\x1b[B "}, // down to the second row, space
			{WaitFor: "500.0", Send: "\r"},       // the live total follows the untick (the renderer redraws changed cells only)
		})
		if r.Code != 0 {
			t.Fatalf("export exit = %d\n%s", r.Code, r.Transcript)
		}
		for _, want := range []string{"pack these repos (untick to leave out)", "p72", "p73", "notes", "total: 700.1 kB of 700.1 kB"} {
			if !strings.Contains(r.Transcript, want) {
				t.Errorf("the checklist lacks %q:\n%s", want, r.Transcript)
			}
		}
		report := inspectBundle(t, h, out)
		// The trees lines run from `trees:` to `checksums:` (the repo table further
		// down lists every profile, whether packed or not).
		i, j := strings.Index(report, "trees:"), strings.Index(report, "checksums:")
		if i < 0 || j < i {
			t.Fatalf("inspect has no trees lines:\n%s", report)
		}
		trees := report[i:j]
		if !strings.Contains(trees, "p72 (") || !strings.Contains(trees, "notes (") {
			t.Errorf("inspect does not list p72 and notes:\n%s", report)
		}
		if strings.Contains(trees, "p73") {
			t.Errorf("inspect lists p73, which was unticked:\n%s", report)
		}
	})

	// Esc leaves everything as it was: no bundle, no spool.
	t.Run("esc", func(t *testing.T) {
		h := treesExportHome(t)
		out := h.Path("out/ws.mwbundle")
		r := ptyRunFull(t, h, env, []string{"export", out, "--with-trees"}, []Key{
			{WaitFor: "total:", Send: "\x1b"},
		})
		if r.Code != 1 {
			t.Fatalf("export exit = %d, want 1\n%s", r.Code, r.Transcript)
		}
		if !strings.Contains(r.Transcript, "cancelled; nothing written") {
			t.Errorf("no cancel line:\n%s", r.Transcript)
		}
		if got := leftovers(t, filepath.Dir(out)); len(got) != 0 {
			t.Errorf("a cancelled export left %v", got)
		}
	})

	// ctrl-c: one big sparse file (512 MiB, no disk used) keeps the packing busy
	// for longer than the test needs to send the key.
	t.Run("ctrl-c", func(t *testing.T) {
		h := NewHome(t)
		enableRepo(h)
		h.WriteFile("work/big/.git/HEAD", "ref: refs/heads/main\n")
		f, err := os.Create(h.Path("work/big/sparse.bin"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(512 << 20); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if add := runCore(t, h, nil, "run", "repo", "repo", "--", "add",
			"--path", h.Path("work/big"), "--alias", "big", "--project", "big", "--ref", "main"); add.RC != 0 {
			t.Fatalf("repo add rc = %d\n%s", add.RC, add.Stderr)
		}
		out := h.Path("out/ws.mwbundle")
		r := ptyRunFull(t, h, env, []string{"export", out, "--with-trees=big"}, []Key{
			{WaitFor: "packing", Send: "\x03"},
		})
		if r.Code != 130 {
			t.Fatalf("export exit = %d, want 130\n%s", r.Code, r.Transcript)
		}
		if !strings.Contains(r.Transcript, "interrupted; nothing written") {
			t.Errorf("no interrupted line:\n%s", r.Transcript)
		}
		if got := leftovers(t, filepath.Dir(out)); len(got) != 0 {
			t.Errorf("an interrupted export left %v in the output folder", got)
		}
		if got := leftovers(t, h.Path("work/big")); len(got) != 2 {
			t.Errorf("the tree itself changed: %v", got)
		}
	})
}
