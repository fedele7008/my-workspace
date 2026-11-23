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
		if strings.Join(sections, ",") != "Shell hook,Config,Add-ons,Names" {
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
