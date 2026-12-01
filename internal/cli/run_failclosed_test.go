package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

// wantRefusal checks one fail-closed refusal: the failure's own exit code, the
// refusal and the fails-closed lines on stderr (each within 80 columns), and the
// real command never exec'd.
func wantRefusal(t *testing.T, rc, wantRC int, stderr string, rec *wrapExec, reason string) {
	t.Helper()
	wantRefusalFor(t, "rbt", rc, wantRC, stderr, rec, reason)
}

// wantRefusalFor is wantRefusal for the wrap named wrap.
func wantRefusalFor(t *testing.T, wrap string, rc, wantRC int, stderr string, rec *wrapExec, reason string) {
	t.Helper()
	if rc != wantRC {
		t.Errorf("rc = %d, want %d", rc, wantRC)
	}
	if rec.calls != 0 {
		t.Errorf("the real command was exec'd %d time(s) as %q, want never", rec.calls, rec.argv)
	}
	for _, want := range []string{reason, "refusing to run " + wrap, "my-workspace: " + wrap + " fails closed; see: my-workspace doctor"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "running the original") {
		t.Errorf("stderr announces the fallback, a fail-closed wrap has none:\n%s", stderr)
	}
	for _, line := range strings.Split(strings.TrimRight(stderr, "\n"), "\n") {
		if len([]rune(line)) > 80 {
			t.Errorf("stderr line is %d columns, want at most 80: %q", len([]rune(line)), line)
		}
	}
}

// TestRunWrapFailClosed (WRAP-04, T-05-01): with --fail-closed every way the
// add-on can fail before it starts refuses with that failure's own exit code and
// never runs the real command, and --fail-closed without --wrap is a usage error.
func TestRunWrapFailClosed(t *testing.T) {
	enabled := "schema: 1\naddons:\n  rbt:\n    enabled: true\n"
	disabled := "schema: 1\naddons:\n  rbt:\n    enabled: false\n"
	t.Run("not enabled", func(t *testing.T) {
		wrapSetup(t, disabled)
		rec := stubExecWrapped(t)
		var errb bytes.Buffer
		rc := runAddonWrap(&errb, "rbt", "rbt", "rbt", true, []string{"status", "--all"})
		wantRefusal(t, rc, exitNotEnabled, errb.String(), rec, "add-on rbt is not enabled")
	})
	t.Run("not found", func(t *testing.T) {
		wrapSetup(t, enabled)
		rec := stubExecWrapped(t)
		var errb bytes.Buffer
		rc := runAddonWrap(&errb, "rbt", "rbt", "rbt", true, []string{"post", "-r", "42"})
		wantRefusal(t, rc, exitNotEnabled, errb.String(), rec, "add-on rbt not found")
	})
	t.Run("config unusable", func(t *testing.T) {
		wrapSetup(t, "schema: 1\naddons: [this is: not: valid\n")
		rec := stubExecWrapped(t)
		var errb bytes.Buffer
		rc := runAddonWrap(&errb, "rbt", "rbt", "rbt", true, []string{"status"})
		wantRefusal(t, rc, exitBadConfig, errb.String(), rec, "config.yaml unusable")
	})
	t.Run("could not start", func(t *testing.T) {
		_, tmpDir := wrapSetup(t, enabled)
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-rbt", "\x00\x01 not a program\n")
		rec := stubExecWrapped(t)
		var errb bytes.Buffer
		rc := runAddonWrap(&errb, "rbt", "rbt", "rbt", true, []string{"status"})
		wantRefusal(t, rc, 1, errb.String(), rec, "add-on rbt could not start")
		if left, _ := os.ReadDir(tmpDir); len(left) != 0 {
			t.Errorf("the refusal left %d file(s) in the temp directory, want none", len(left))
		}
	})
	t.Run("through run --wrap --fail-closed", func(t *testing.T) {
		wrapSetup(t, disabled)
		rec := stubExecWrapped(t)
		var out, errb bytes.Buffer
		rc := Run([]string{"run", "--wrap", "rbt", "--fail-closed", "rbt", "rbt", "--", "delete", "x"}, &out, &errb)
		wantRefusal(t, rc, exitNotEnabled, errb.String(), rec, "add-on rbt is not enabled")
		if out.Len() != 0 {
			t.Errorf("stdout = %q, want empty", out.String())
		}
	})
	t.Run("--fail-closed without --wrap", func(t *testing.T) {
		wrapSetup(t, disabled)
		rec := stubExecWrapped(t)
		var out, errb bytes.Buffer
		rc := Run([]string{"run", "--fail-closed", "rbt", "rbt", "--", "status"}, &out, &errb)
		if rc != 2 {
			t.Errorf("rc = %d, want 2 (usage error)\nstderr:\n%s", rc, errb.String())
		}
		if !strings.Contains(errb.String(), "--fail-closed") {
			t.Errorf("stderr does not name --fail-closed:\n%s", errb.String())
		}
		if rec.calls != 0 {
			t.Errorf("exec'd %d time(s), want never", rec.calls)
		}
	})
	t.Run("without --fail-closed the fallback is unchanged", func(t *testing.T) {
		pathDir, tmpDir := wrapSetup(t, disabled)
		rec := stubExecWrapped(t)
		var errb bytes.Buffer
		rc := runAddonWrap(&errb, "rbt", "rbt", "rbt", false, []string{"status"})
		wantFallback(t, rc, errb.String(), rec, pathDir, tmpDir, "add-on rbt is not enabled", "status")
	})
}

// TestRunWrapFailClosedKubectl (WRAP-04, T-05-08): the kubectl wrap's refusal
// paths in the core. An add-on that is not a program refuses with 1, a directive
// channel that cannot be created refuses with 70, and whether real kubectl is on
// PATH changes nothing: a refusal never looks for it. No case exec's anything.
func TestRunWrapFailClosedKubectl(t *testing.T) {
	enabled := "schema: 1\naddons:\n  kube:\n    enabled: true\n"
	disabled := "schema: 1\naddons:\n  kube:\n    enabled: false\n"
	args := []string{"delete", "pod", "x"}
	t.Run("add-on not a program", func(t *testing.T) {
		_, tmpDir := wrapSetup(t, enabled)
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-kube", "\x00\x01 not a program\n")
		rec := stubExecWrapped(t)
		var errb bytes.Buffer
		rc := runAddonWrap(&errb, "kube", "kubectl", "kubectl", true, args)
		wantRefusalFor(t, "kubectl", rc, 1, errb.String(), rec, "add-on kube could not start")
		if left, _ := os.ReadDir(tmpDir); len(left) != 0 {
			t.Errorf("the refusal left %d file(s) in the temp directory, want none", len(left))
		}
	})
	t.Run("directive channel unavailable", func(t *testing.T) {
		wrapSetup(t, enabled)
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-kube", "#!/bin/sh\nexit 0\n")
		// The directive file's directory is a regular file, so no temp file can
		// be created next to it, for root too.
		notDir := filepath.Join(os.Getenv("HOME"), "not-a-dir")
		if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(protocol.EnvDirectiveFile, filepath.Join(notDir, "mw.directive"))
		rec := stubExecWrapped(t)
		var errb bytes.Buffer
		rc := runAddonWrap(&errb, "kube", "kubectl", "kubectl", true, args)
		wantRefusalFor(t, "kubectl", rc, exitWriteFail, errb.String(), rec, "directive channel unavailable")
	})
	t.Run("real kubectl on PATH or not", func(t *testing.T) {
		var got [2]string
		for i, onPath := range []bool{false, true} {
			pathDir, _ := wrapSetup(t, disabled)
			if onPath {
				writeExe(t, pathDir, "kubectl", "#!/bin/sh\nexit 0\n")
			}
			rec := stubExecWrapped(t)
			var errb bytes.Buffer
			rc := runAddonWrap(&errb, "kube", "kubectl", "kubectl", true, args)
			wantRefusalFor(t, "kubectl", rc, exitNotEnabled, errb.String(), rec, "add-on kube is not enabled")
			if strings.Contains(errb.String(), "not found on PATH") {
				t.Errorf("kubectl on PATH = %v: the refusal looked for kubectl:\n%s", onPath, errb.String())
			}
			got[i] = errb.String()
		}
		if got[0] != got[1] {
			t.Errorf("the refusal depends on kubectl being on PATH:\nwithout:\n%s\nwith:\n%s", got[0], got[1])
		}
	})
}
