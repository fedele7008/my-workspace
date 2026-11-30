package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// countingWriter records each Write call so tests can assert a single write.
type countingWriter struct {
	writes int
	buf    bytes.Buffer
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.buf.Write(p)
}

// isolateEnv points init at empty temp dirs so a host unit test never reads the
// developer's real config.
func isolateEnv(t *testing.T) {
	t.Helper()
	// Drop every MW_* variable the test process inherited (a CI job may set
	// MW_DEFAULT_SOURCE, for example), so add-ons see only what the test sets.
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "MW_") {
			t.Setenv(k, "") // registers the restore
			os.Unsetenv(k)
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MW_CONFIG_DIR", home+"/config")
	t.Setenv("MW_STATE_DIR", home+"/state")
	t.Setenv("MW_CACHE_DIR", home+"/cache")
	t.Setenv("MW_ADDON_DIR", home+"/addons")
	t.Setenv("XDG_CONFIG_HOME", "")
}

func TestInitBashWritesOnceAndExitsZero(t *testing.T) {
	isolateEnv(t)
	var out countingWriter
	var errb bytes.Buffer
	if rc := Run([]string{"init", "bash"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb.String())
	}
	if out.writes != 1 {
		t.Errorf("stdout written %d times, want exactly 1", out.writes)
	}
	s := out.buf.String()
	if !strings.Contains(s, `\builtin unalias -- mw 2>/dev/null || :`) || !strings.Contains(s, "function mw {") {
		t.Errorf("unexpected init script: %q", s)
	}
	if errb.Len() != 0 {
		t.Errorf("stderr not empty: %q", errb.String())
	}
}

func TestInitUsageErrorsExitTwoWithEmptyStdout(t *testing.T) {
	isolateEnv(t)
	cases := [][]string{
		{"init", "bogus"},
		{"init"},
		{"init", "bash", "extra"},
		{"nonsense"},
		{},
		{"version", "extra"},
		{"--no-such-flag"},
	}
	for _, args := range cases {
		var out, errb bytes.Buffer
		rc := Run(args, &out, &errb)
		if rc != 2 {
			t.Errorf("%v: rc = %d, want 2", args, rc)
		}
		if out.Len() != 0 {
			t.Errorf("%v: stdout not empty: %q", args, out.String())
		}
		if !strings.Contains(errb.String(), "Usage:") {
			t.Errorf("%v: stderr lacks usage: %q", args, errb.String())
		}
	}
}

func TestVersion(t *testing.T) {
	old := Version
	Version = "1.2.3"
	defer func() { Version = old }()
	var out, errb bytes.Buffer
	if rc := Run([]string{"version"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d: %s", rc, errb.String())
	}
	if got, want := out.String(), "my-workspace 1.2.3 (protocol 1)\n"; got != want {
		t.Errorf("version output = %q, want %q", got, want)
	}
}
