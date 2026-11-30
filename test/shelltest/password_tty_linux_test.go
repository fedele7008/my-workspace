//go:build linux

package shelltest

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// pwTestPassword is the password the prompt tests type: 21 characters, above
// the 12-character minimum.
const pwTestPassword = "correct-horse-battery"

// ptyResult is one core command run with a pty as its controlling terminal.
type ptyResult struct {
	Code       int
	Transcript string
	Before     unix.Termios // the pty's settings before the core started
	After      unix.Termios // and after it ended (the slave was still open)
}

// ptyRunFull starts the core with args in home h with a pty as its terminal (the
// core leads a session whose controlling terminal is the pty and is in its
// foreground group, the way a shell's foreground job has it), plays script
// against it, and waits for the core to end. Each Key waits until WaitFor shows
// up in the output written after the previous match, then writes Send. env
// entries are added to the home's own environment; MW_BUNDLE_PASSWORD is never
// set unless the caller adds it.
func ptyRunFull(t *testing.T, h *Home, env, args []string, script []Key) ptyResult {
	t.Helper()
	return ptyRunExe(t, h, coreBin, env, args, script)
}

// ptyRunExe is ptyRunFull for the executable exe instead of the dev core (the
// installer tests run release-style cores).
func ptyRunExe(t *testing.T, h *Home, exe string, env, args []string, script []Key) ptyResult {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	// The test keeps the slave open until it has read the settings back, so the
	// line discipline cannot be reset by a last close.
	t.Cleanup(func() { _ = slave.Close() })

	res := ptyResult{Before: ptyTermios(t, master)}
	cmd := exec.Command(exe, args...)
	cmd.Dir = h.Dir
	cmd.Env = mergeEnv(h.Env(), append([]string{"USER=bob"}, env...))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	out := &lockedBuffer{}
	go func() { _, _ = io.Copy(out, master) }()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	from := 0
	for _, k := range script {
		deadline := time.Now().Add(stepTimeout)
		for {
			s := out.String()
			if i := strings.Index(s[from:], k.WaitFor); i >= 0 {
				from += i + len(k.WaitFor)
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("never saw %q in the output\n%s", k.WaitFor, out.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := master.Write([]byte(k.Send)); err != nil {
			t.Fatal(err)
		}
	}

	select {
	case err := <-done:
		var ee *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &ee):
			res.Code = ee.ExitCode()
		default:
			t.Fatalf("core: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatalf("core did not exit\n%s", out.String())
	}
	time.Sleep(200 * time.Millisecond) // let the copy goroutine drain the pty
	res.After = ptyTermios(t, master)
	res.Transcript = out.String()
	return res
}

// ptyRun is ptyRunFull for a test that only needs the exit status and the output.
func ptyRun(t *testing.T, h *Home, env, args []string, script []Key) (code int, transcript string) {
	t.Helper()
	r := ptyRunFull(t, h, env, args, script)
	return r.Code, r.Transcript
}

// passwordHome is a home with the repo add-on enabled and one profile.
func passwordHome(t *testing.T) *Home {
	t.Helper()
	h := NewHome(t)
	enableRepo(h)
	h.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.2\n")
	add := runCore(t, h, nil, "run", "repo", "repo", "--", "add",
		"--path", h.Path("work/prod-7.2"), "--alias", "p72", "--project", "prod",
		"--version", "7.2", "--remote", "git@example.com:team/prod.git", "--ref", "release/7.2")
	if add.RC != 0 {
		t.Fatalf("repo add rc = %d\n%s", add.RC, add.Stderr)
	}
	return h
}

// TestBundlePasswordPrompt (D-10): with MW_BUNDLE_PASSWORD unset, export asks for
// the password twice on the terminal and writes the bundle, and import asks once
// and registers the profile. What is typed is never echoed.
func TestBundlePasswordPrompt(t *testing.T) {
	RequireContainer(t)
	hA := passwordHome(t)
	out := hA.Path("out/ws.mwbundle")

	code, tr := ptyRun(t, hA, nil, []string{"export", out}, []Key{
		{WaitFor: "Bundle password: ", Send: pwTestPassword + "\r"},
		{WaitFor: "Repeat password: ", Send: pwTestPassword + "\r"},
	})
	if code != 0 {
		t.Fatalf("export exit = %d\n%s", code, tr)
	}
	if strings.Contains(tr, pwTestPassword) {
		t.Errorf("the password was echoed:\n%s", tr)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("export wrote no bundle: %v\n%s", err, tr)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	hB := NewHome(t)
	hB.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n")
	hB.WriteFile("in/ws.mwbundle", string(raw))
	// --no-clone: this test pins the password prompt only; without it the
	// terminal clone checklist (added for re-cloning missing repos) waits for input.
	code, tr = ptyRun(t, hB, nil, []string{"import", "--no-clone", hB.Path("in/ws.mwbundle")}, []Key{
		{WaitFor: "Bundle password: ", Send: pwTestPassword + "\r"},
	})
	if code != 0 {
		t.Fatalf("import exit = %d\n%s", code, tr)
	}
	if strings.Contains(tr, pwTestPassword) {
		t.Errorf("the password was echoed on import:\n%s", tr)
	}
	if strings.Count(tr, "Bundle password: ") != 1 || strings.Contains(tr, "Repeat password: ") {
		t.Errorf("import must ask exactly once:\n%s", tr)
	}
	if got := readFile(t, hB.Path(".config/my-workspace/repo.yaml")); !strings.Contains(got, "p72") {
		t.Errorf("repo.yaml after import lacks the profile:\n%s", got)
	}
}

// bundleFile is the export target of the password tests.
func bundleFile(h *Home) string { return h.Path("out/ws.mwbundle") }

// TestBundlePasswordRetries (D-10, A5): the export prompt refuses a password
// shorter than 12 characters and two entries that differ, asks again, and gives
// up after three rounds with exit 1 and nothing written. The same minimum holds
// for MW_BUNDLE_PASSWORD.
func TestBundlePasswordRetries(t *testing.T) {
	RequireContainer(t)
	bundlePrompt, repeatPrompt := "Bundle password: ", "Repeat password: "

	t.Run("too-short-then-good", func(t *testing.T) {
		h := passwordHome(t)
		code, tr := ptyRun(t, h, nil, []string{"export", bundleFile(h)}, []Key{
			{WaitFor: bundlePrompt, Send: "short\r"},
			{WaitFor: bundlePrompt, Send: pwTestPassword + "\r"},
			{WaitFor: repeatPrompt, Send: pwTestPassword + "\r"},
		})
		if code != 0 {
			t.Fatalf("exit = %d\n%s", code, tr)
		}
		if !strings.Contains(tr, "password too short (at least 12 characters); try again") {
			t.Errorf("no too-short message:\n%s", tr)
		}
		if strings.Contains(tr, pwTestPassword) {
			t.Errorf("the password was echoed:\n%s", tr)
		}
		if _, err := os.Stat(bundleFile(h)); err != nil {
			t.Errorf("no bundle written: %v", err)
		}
	})

	t.Run("differ-then-equal", func(t *testing.T) {
		h := passwordHome(t)
		code, tr := ptyRun(t, h, nil, []string{"export", bundleFile(h)}, []Key{
			{WaitFor: bundlePrompt, Send: pwTestPassword + "\r"},
			{WaitFor: repeatPrompt, Send: pwTestPassword + "x\r"},
			{WaitFor: bundlePrompt, Send: pwTestPassword + "\r"},
			{WaitFor: repeatPrompt, Send: pwTestPassword + "\r"},
		})
		if code != 0 {
			t.Fatalf("exit = %d\n%s", code, tr)
		}
		if !strings.Contains(tr, "passwords differ; try again") {
			t.Errorf("no passwords-differ message:\n%s", tr)
		}
		if _, err := os.Stat(bundleFile(h)); err != nil {
			t.Errorf("no bundle written: %v", err)
		}
	})

	t.Run("gives-up-after-three", func(t *testing.T) {
		h := passwordHome(t)
		code, tr := ptyRun(t, h, nil, []string{"export", bundleFile(h)}, []Key{
			{WaitFor: bundlePrompt, Send: "a\r"},
			{WaitFor: bundlePrompt, Send: "b\r"},
			{WaitFor: bundlePrompt, Send: "c\r"},
		})
		if code != 1 {
			t.Fatalf("exit = %d, want 1\n%s", code, tr)
		}
		if got := strings.Count(tr, "password too short"); got != 3 {
			t.Errorf("%d too-short messages, want 3:\n%s", got, tr)
		}
		if !strings.Contains(tr, "no password confirmed; nothing was written") {
			t.Errorf("no giving-up message:\n%s", tr)
		}
		if names := dirNames(t, h.Path("out")); len(names) != 0 {
			t.Errorf("out/ holds %v, want nothing written", names)
		}
	})

	t.Run("env-var-short", func(t *testing.T) {
		h := passwordHome(t)
		r := runCore(t, h, []string{"MW_BUNDLE_PASSWORD=elevenchars"}, "export", bundleFile(h))
		if r.RC != 1 || !strings.Contains(r.Stderr, "MW_BUNDLE_PASSWORD is shorter than 12 characters") {
			t.Errorf("rc = %d, stderr:\n%s", r.RC, r.Stderr)
		}
		if strings.Contains(r.Stderr, "elevenchars") {
			t.Errorf("stderr carries the password:\n%s", r.Stderr)
		}
		if names := dirNames(t, h.Path("out")); len(names) != 0 {
			t.Errorf("out/ holds %v, want nothing written", names)
		}
	})

	t.Run("no-terminal", func(t *testing.T) {
		h := passwordHome(t)
		for _, args := range [][]string{{"export", bundleFile(h)}, {"import", bundleFile(h)}, {"inspect", bundleFile(h)}} {
			// runCore gives the core no terminal: no session, no /dev/tty.
			r := runCore(t, h, nil, args...)
			if r.RC != 75 || !strings.Contains(r.Stderr, "no bundle password: set MW_BUNDLE_PASSWORD, or run on a terminal") {
				t.Errorf("%v: rc = %d, stderr:\n%s", args, r.RC, r.Stderr)
			}
		}
	})
}

// TestBundlePasswordCtrlC (D-10, T-03-16, Pitfall 10): Ctrl-C at the password
// prompt puts the terminal back exactly as it was and exits 130 with nothing
// written; Ctrl-Z is ignored, so the process is never left stopped with echo off.
func TestBundlePasswordCtrlC(t *testing.T) {
	RequireContainer(t)

	t.Run("ctrl-c", func(t *testing.T) {
		h := passwordHome(t)
		r := ptyRunFull(t, h, nil, []string{"export", bundleFile(h)}, []Key{
			{WaitFor: "Bundle password: ", Send: "\x03"},
		})
		if r.Code != 130 {
			t.Errorf("exit = %d, want 130\n%s", r.Code, r.Transcript)
		}
		if r.After != r.Before {
			t.Errorf("terminal not restored after Ctrl-C:\n got  %+v\n want %+v", r.After, r.Before)
		}
		if names := dirNames(t, h.Path("out")); len(names) != 0 {
			t.Errorf("out/ holds %v, want nothing written", names)
		}
	})

	t.Run("ctrl-c-at-repeat", func(t *testing.T) {
		h := passwordHome(t)
		r := ptyRunFull(t, h, nil, []string{"export", bundleFile(h)}, []Key{
			{WaitFor: "Bundle password: ", Send: pwTestPassword + "\r"},
			{WaitFor: "Repeat password: ", Send: "\x03"},
		})
		if r.Code != 130 {
			t.Errorf("exit = %d, want 130\n%s", r.Code, r.Transcript)
		}
		if r.After != r.Before {
			t.Errorf("terminal not restored after Ctrl-C at the second prompt:\n got  %+v\n want %+v", r.After, r.Before)
		}
		if names := dirNames(t, h.Path("out")); len(names) != 0 {
			t.Errorf("out/ holds %v, want nothing written", names)
		}
	})

	t.Run("ctrl-z-ignored", func(t *testing.T) {
		h := passwordHome(t)
		r := ptyRunFull(t, h, nil, []string{"export", bundleFile(h)}, []Key{
			{WaitFor: "Bundle password: ", Send: "\x1a" + pwTestPassword + "\r"},
			{WaitFor: "Repeat password: ", Send: pwTestPassword + "\r"},
		})
		if r.Code != 0 {
			t.Errorf("exit = %d, want 0 (Ctrl-Z ignored)\n%s", r.Code, r.Transcript)
		}
		if r.After != r.Before {
			t.Errorf("terminal changed after the export:\n got  %+v\n want %+v", r.After, r.Before)
		}
		if _, err := os.Stat(bundleFile(h)); err != nil {
			t.Errorf("no bundle written: %v", err)
		}
	})
}
