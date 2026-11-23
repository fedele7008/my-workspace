package doctor

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
)

func whats(fixes []Fix) string {
	var w []string
	for _, f := range fixes {
		w = append(w, f.What)
	}
	return strings.Join(w, " | ")
}

// snapshot runs the persisting init for sh the way a shell start does.
func (f *fixture) snapshot(sh dialect.Shell) {
	f.t.Helper()
	initgen.Generate(initgen.Options{Shell: sh, CorePath: testCore, CoreVersion: "test", Getenv: f.env().Getenv})
}

func (f *fixture) plan() []Fix {
	f.t.Helper()
	fixes, err := PlanFixes(f.env(), f.run())
	if err != nil {
		f.t.Fatal(err)
	}
	return fixes
}

// TestPlanFixes (D-22): what is planned, in what order, and what never is.
func TestPlanFixes(t *testing.T) {
	t.Run("a missing config, hook and snapshot give three fixes in that order", func(t *testing.T) {
		f := newFixture(t)
		f.shells("bash")
		got := whats(f.plan())
		want := "create config.yaml (starter file) | install the hook in ~/.bashrc | refresh the init snapshot for bash"
		if got != want {
			t.Errorf("fixes =\n %s\nwant\n %s", got, want)
		}
	})

	t.Run("each present shell gets its own hook fix and then its own refresh", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash", "zsh", "fish")
		got := whats(f.plan())
		want := "install the hook in ~/.bashrc | install the hook in ~/.zshrc | install the hook in ~/.config/fish/config.fish" +
			" | refresh the init snapshot for bash | refresh the init snapshot for zsh | refresh the init snapshot for fish"
		if got != want {
			t.Errorf("fixes =\n %s\nwant\n %s", got, want)
		}
	})

	t.Run("a hooked shell without a snapshot gets one refresh and nothing else", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash")
		f.hook(dialect.Bash)
		if got := whats(f.plan()); got != "refresh the init snapshot for bash" {
			t.Errorf("fixes = %s", got)
		}
	})

	t.Run("a changed snapshot gives one refresh", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash")
		f.hook(dialect.Bash)
		f.snapshot(dialect.Bash)
		f.config("schema: 1\ncore:\n  entry_name: ws\n")
		if got := whats(f.plan()); got != "refresh the init snapshot for bash" {
			t.Errorf("fixes = %s", got)
		}
	})

	t.Run("a stale hook block is replaced, then the snapshot refreshed", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash")
		f.hook(dialect.Bash)
		rc := filepath.Join(f.home, ".bashrc")
		old, _ := os.ReadFile(rc)
		if !strings.Contains(string(old), testCore) {
			t.Fatalf("the block does not name the core: %q", old)
		}
		f.write(rc, strings.ReplaceAll(string(old), testCore, "/elsewhere/my-workspace"), 0o644)
		got := whats(f.plan())
		if got != "install the hook in ~/.bashrc | refresh the init snapshot for bash" {
			t.Errorf("fixes = %s", got)
		}
	})

	t.Run("a healthy setup has nothing to fix", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash")
		f.hook(dialect.Bash)
		f.snapshot(dialect.Bash)
		if got := whats(f.plan()); got != "" {
			t.Errorf("fixes = %s", got)
		}
	})

	t.Run("a shell that is neither hooked nor getting a hook fix gets no refresh", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash", "zsh")
		f.hook(dialect.Zsh)
		f.snapshot(dialect.Zsh)
		// A damaged block cannot be planned: the hook check keeps saying so.
		f.write(filepath.Join(f.home, ".bashrc"), "export A=1\n# >>> my-workspace >>>\n", 0o644)
		if got := whats(f.plan()); got != "" {
			t.Errorf("fixes = %s", got)
		}
	})

	t.Run("a broken config.yaml is not replaced and plans no refresh", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\ncore:\n\tentry_name: ws\n")
		f.shells("bash")
		f.hook(dialect.Bash)
		if got := whats(f.plan()); got != "" {
			t.Errorf("fixes = %s", got)
		}
	})

	t.Run("MW_DISABLE plans no snapshot that could not take effect", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash")
		f.vars["MW_DISABLE"] = "1"
		if got := whats(f.plan()); got != "install the hook in ~/.bashrc" {
			t.Errorf("fixes = %s", got)
		}
	})

	t.Run("add-on checks never produce a fix", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\n")
		f.shells("bash")
		f.hook(dialect.Bash)
		f.snapshot(dialect.Bash)
		cs := append(f.run(),
			Check{ID: "repo.missing", Section: "repo", Addon: "repo", Status: Error, Message: "p: ~/p is missing", Fix: "repo clone p"},
			Check{ID: "addons.problem", Section: "Add-ons", Addon: "ghost", Status: Error, Message: "ghost: not found", Fix: "install it"})
		fixes, err := PlanFixes(f.env(), cs)
		if err != nil || len(fixes) != 0 {
			t.Errorf("fixes = %s, err %v", whats(fixes), err)
		}
	})

	t.Run("planning and previewing change nothing", func(t *testing.T) {
		f := newFixture(t)
		f.shells("bash", "zsh", "fish")
		before := treeHash(t, f.home)
		var out bytes.Buffer
		for _, fx := range f.plan() {
			if fx.Preview != nil {
				fx.Preview(&out)
			}
		}
		if after := treeHash(t, f.home); after != before {
			t.Errorf("planning changed the tree:\nbefore:\n%s\nafter:\n%s", before, after)
		}
		if !strings.Contains(out.String(), "--- ~/.bashrc") || !strings.Contains(out.String(), "+ # >>> my-workspace >>>") {
			t.Errorf("preview lacks the rc change:\n%s", out.String())
		}
	})
}

// TestApplyFixes (W-2): after every fix is applied the report has no hook or init
// warning for any present shell, and the hand line of the rc file is untouched.
func TestApplyFixes(t *testing.T) {
	f := newFixture(t)
	f.shells("bash", "zsh", "fish")
	rc := filepath.Join(f.home, ".bashrc")
	f.write(rc, "export EDITOR=vi\n", 0o644)

	fixes := f.plan()
	if len(fixes) != 7 {
		t.Fatalf("fixes = %s", whats(fixes))
	}
	for _, fx := range fixes {
		if err := fx.Apply(); err != nil {
			t.Fatalf("%s: %v", fx.What, err)
		}
	}
	if dir := BackupDir(fixes); dir == "" {
		t.Errorf("the .bashrc was backed up but BackupDir is empty")
	}

	after := f.run()
	for _, sh := range []string{"bash", "zsh", "fish"} {
		if _, ok := find(after, sh+": hook installed in"); !ok {
			t.Errorf("no ok hook line for %s: %+v", sh, after)
		}
		if _, ok := find(after, sh+": init up to date"); !ok {
			t.Errorf("no ok init line for %s: %+v", sh, after)
		}
	}
	for _, bad := range []string{"no init snapshot yet", "init output changed", "no hook in", "out of date"} {
		if c, ok := find(after, bad); ok {
			t.Errorf("still reported after the fixes: %+v", c)
		}
	}
	got, _ := os.ReadFile(rc)
	if !strings.HasPrefix(string(got), "export EDITOR=vi\n") {
		t.Errorf(".bashrc = %q", got)
	}
	if again := f.plan(); len(again) != 0 {
		t.Errorf("a second plan still has fixes: %s", whats(again))
	}
}
