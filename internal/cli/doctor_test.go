package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
)

type jsonCheck struct {
	ID, Section, Addon, Status, Message, Fix string
}

func runDoctorJSON(t *testing.T) (int, []jsonCheck, string) {
	t.Helper()
	var out, errb bytes.Buffer
	rc := Run([]string{"doctor", "--json"}, &out, &errb)
	var cs []jsonCheck
	if err := json.Unmarshal(out.Bytes(), &cs); err != nil {
		t.Fatalf("stdout is not a JSON array: %v\n%q\nstderr %q", err, out.String(), errb.String())
	}
	return rc, cs, errb.String()
}

// TestDoctorJSON: --json prints the same report as one JSON array with the
// same exit codes (D-19). isolateEnv alone keeps the host PATH, so each case
// sets PATH itself.
func TestDoctorJSON(t *testing.T) {
	t.Run("no shell on PATH is a warning", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("PATH", t.TempDir())
		rc, cs, _ := runDoctorJSON(t)
		if rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		if len(cs) == 0 || cs[0].Section != "Shell hook" || cs[0].Status != "warn" ||
			!strings.Contains(cs[0].Message, "none of bash, zsh, fish found on PATH") || cs[0].Fix == "" {
			t.Errorf("first check = %+v", cs)
		}
		var sections []string
		for _, c := range cs {
			if len(sections) == 0 || sections[len(sections)-1] != c.Section {
				sections = append(sections, c.Section)
			}
		}
		if strings.Join(sections, ",") != "Shell hook,Config,Add-ons,Install,Names" {
			t.Errorf("sections = %v", sections)
		}
	})
	t.Run("a shell without the hook is an error", func(t *testing.T) {
		isolateEnv(t)
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "bash"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		rc, cs, _ := runDoctorJSON(t)
		if rc != 3 {
			t.Errorf("rc = %d, want 3", rc)
		}
		found := false
		for _, c := range cs {
			if c.Status == "error" && strings.HasPrefix(c.Message, "bash: no hook in") && c.Fix == "my-workspace hook install bash" {
				found = true
			}
		}
		if !found {
			t.Errorf("no error check for bash: %+v", cs)
		}
	})
}

func TestDoctorTextHasNoColourOnAPipe(t *testing.T) {
	isolateEnv(t)
	t.Setenv("PATH", t.TempDir())
	var out, errb bytes.Buffer
	if rc := Run([]string{"doctor"}, &out, &errb); rc != 1 {
		t.Fatalf("rc = %d, stderr %q", rc, errb.String())
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Errorf("colour on a pipe: %q", out.String())
	}
	if !strings.Contains(out.String(), "Shell hook\n  ! none of bash, zsh, fish found on PATH\n    fix: ") {
		t.Errorf("unexpected report:\n%s", out.String())
	}
	if errb.Len() != 0 {
		t.Errorf("stderr: %q", errb.String())
	}
}

func TestDoctorUsage(t *testing.T) {
	isolateEnv(t)
	var out, errb bytes.Buffer
	if rc := Run([]string{"doctor", "extra"}, &out, &errb); rc != 2 || out.Len() != 0 {
		t.Errorf("rc = %d stdout %q", rc, out.String())
	}
}

// TestDoctorColourRules: colour only on a terminal, never when NO_COLOR is set
// (D-20), never on a pipe.
func TestDoctorColourRules(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()
	term := []string{"TERM=xterm-256color"}
	if !useColor(tty, term) {
		t.Errorf("a terminal with TERM=xterm-256color gets no colour")
	}
	if useColor(tty, append(term, "NO_COLOR=1")) {
		t.Errorf("NO_COLOR is ignored")
	}
	if useColor(tty, []string{"TERM=dumb"}) {
		t.Errorf("TERM=dumb gets colour")
	}
	if useColor(&bytes.Buffer{}, term) {
		t.Errorf("a pipe gets colour")
	}
}

// fixHome is an isolated HOME whose PATH holds only a stub bash (never run), so
// `doctor --fix` has one hook to install.
func fixHome(t *testing.T) (rc string) {
	t.Helper()
	isolateEnv(t)
	t.Setenv("ZDOTDIR", "")
	t.Setenv("MW_DISABLE", "")
	// The report marks follow the locale (ui.symbols auto, D-24); these tests
	// assert on the unicode marks, and the lane containers set no locale.
	t.Setenv("LC_ALL", "C.UTF-8")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "bash"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return filepath.Join(os.Getenv("HOME"), ".bashrc")
}

// answer replaces the terminal question for one test.
func answer(t *testing.T, yes, haveTTY bool, asked *string) {
	t.Helper()
	old := confirmApply
	confirmApply = func(p string) (bool, bool) {
		if asked != nil {
			*asked = p
		}
		return yes, haveTTY
	}
	t.Cleanup(func() { confirmApply = old })
}

func doctorRun(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	rc := Run(append([]string{"doctor"}, args...), &out, &errb)
	return rc, out.String(), errb.String()
}

// TestDoctorFix (D-22, D-14.1): --yes needs --fix; the plan is shown and
// applied only after y on the terminal or --yes; n and no terminal change
// nothing.
func TestDoctorFix(t *testing.T) {
	t.Run("--yes without --fix is a usage error", func(t *testing.T) {
		rc := fixHome(t)
		code, out, errs := doctorRun("--yes")
		if code != 2 || out != "" {
			t.Errorf("rc = %d stdout %q stderr %q", code, out, errs)
		}
		if _, err := os.Stat(rc); err == nil {
			t.Errorf("the rc file was created")
		}
	})

	t.Run("no terminal and no --yes: the plan, exit 75, nothing changed", func(t *testing.T) {
		rc := fixHome(t)
		answer(t, false, false, nil)
		code, out, errs := doctorRun("--fix")
		if code != 75 || !strings.Contains(errs, "run again with --yes") {
			t.Errorf("rc = %d stderr %q", code, errs)
		}
		for _, want := range []string{"doctor --fix will:", "  - create config.yaml (starter file)", "  - install the hook in ~/.bashrc",
			"  - refresh the init snapshot for bash"} {
			if !strings.Contains(out, want) {
				t.Errorf("plan lacks %q:\n%s", want, out)
			}
		}
		assertUntouched(t, rc)
	})

	t.Run("a terminal that says no: nothing was changed, exit 1", func(t *testing.T) {
		rc := fixHome(t)
		var asked string
		answer(t, false, true, &asked)
		code, _, errs := doctorRun("--fix")
		if code != 1 || !strings.Contains(errs, "nothing was changed") {
			t.Errorf("rc = %d stderr %q", code, errs)
		}
		if asked != "Apply these fixes? [y/N] " {
			t.Errorf("prompt = %q", asked)
		}
		assertUntouched(t, rc)
	})

	t.Run("a terminal that says yes applies and reports again", func(t *testing.T) {
		rc := fixHome(t)
		answer(t, true, true, nil)
		code, out, errs := doctorRun("--fix")
		if code != 1 && code != 0 {
			t.Errorf("rc = %d stderr %q", code, errs)
		}
		// No rc file existed, so there was nothing to back up.
		for _, want := range []string{"doctor: applied 3 fixes", "\u2713 bash: hook installed in", "\u2713 bash: init up to date"} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "doctor: backup in") {
			t.Errorf("a backup folder is named although no file was changed:\n%s", out)
		}
		if got, _ := os.ReadFile(rc); !strings.Contains(string(got), "# >>> my-workspace >>>") {
			t.Errorf("rc = %q", got)
		}
		if _, err := os.Stat(filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml")); err != nil {
			t.Errorf("no config.yaml: %v", err)
		}
	})

	t.Run("--yes applies without asking", func(t *testing.T) {
		rc := fixHome(t)
		confirmApply = func(string) (bool, bool) { t.Error("asked although --yes"); return false, true }
		t.Cleanup(func() { confirmApply = func(string) (bool, bool) { return false, false } })
		code, out, _ := doctorRun("--fix", "--yes")
		if code != 0 && code != 1 {
			t.Errorf("rc = %d\n%s", code, out)
		}
		if got, _ := os.ReadFile(rc); !strings.Contains(string(got), "# >>> my-workspace >>>") {
			t.Errorf("rc = %q", got)
		}
		// Again: nothing is left to fix and nothing is asked.
		code2, out2, _ := doctorRun("--fix")
		if !strings.Contains(out2, "doctor: nothing to fix automatically") || code2 != code {
			t.Errorf("second run: rc = %d (first %d)\n%s", code2, code, out2)
		}
	})

	t.Run("--json keeps stdout a JSON array", func(t *testing.T) {
		fixHome(t)
		_, out, errs := doctorRun("--fix", "--yes", "--json")
		var cs []jsonCheck
		if err := json.Unmarshal([]byte(out), &cs); err != nil {
			t.Fatalf("stdout is not a JSON array: %v\n%q", err, out)
		}
		if !strings.Contains(errs, "doctor --fix will:") {
			t.Errorf("the plan did not go to stderr: %q", errs)
		}
	})
}

// assertUntouched: neither the rc file, config.yaml, the snapshot nor a backup
// exists.
func assertUntouched(t *testing.T, rc string) {
	t.Helper()
	for _, p := range []string{rc, filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"),
		os.Getenv("MW_CACHE_DIR"), os.Getenv("MW_STATE_DIR")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s exists although nothing was agreed to", p)
		}
	}
}
