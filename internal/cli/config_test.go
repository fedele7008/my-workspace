package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/config"
)

// TestConfigInitCreatesStarterAndNeverOverwrites: `config init` writes the
// starter with mode 0600 in a 0700 directory, prints its path on stdout, the
// starter loads cleanly, and a second run exits 1 and leaves the file as it was
// (D-09).
func TestConfigInitCreatesStarterAndNeverOverwrites(t *testing.T) {
	isolateEnv(t)
	dir := os.Getenv("MW_CONFIG_DIR")
	path := filepath.Join(dir, "config.yaml")

	var out, errb bytes.Buffer
	if rc := Run([]string{"config", "init"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb.String())
	}
	if strings.TrimSpace(out.String()) != path || errb.Len() != 0 {
		t.Fatalf("stdout %q stderr %q", out.String(), errb.String())
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v, %v", fi, err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode: %v, %v", fi, err)
	}
	if got, _ := os.ReadFile(path); string(got) != config.StarterYAML {
		t.Fatalf("file content differs from StarterYAML:\n%s", got)
	}
	if _, warns, err := config.Load(dir); err != nil || len(warns) != 0 {
		t.Fatalf("starter loads with err %v warnings %v", err, warns)
	}

	if err := os.WriteFile(path, []byte("schema: 1\n# mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	if rc := Run([]string{"config", "init"}, &out, &errb); rc != 1 {
		t.Fatalf("second run rc = %d, want 1", rc)
	}
	if out.Len() != 0 || !strings.Contains(errb.String(), path+" already exists; not overwritten") {
		t.Fatalf("stdout %q stderr %q", out.String(), errb.String())
	}
	if got, _ := os.ReadFile(path); string(got) != "schema: 1\n# mine\n" {
		t.Fatalf("existing file was overwritten: %q", got)
	}
}

func TestConfigUsageErrors(t *testing.T) {
	isolateEnv(t)
	for _, args := range [][]string{{"config"}, {"config", "bogus"}, {"config", "init", "extra"}} {
		var out, errb bytes.Buffer
		if rc := Run(args, &out, &errb); rc != 2 || out.Len() != 0 {
			t.Errorf("%v: rc = %d stdout %q", args, rc, out.String())
		}
	}
	if _, err := os.Stat(os.Getenv("MW_CONFIG_DIR")); err == nil {
		t.Error("a usage error created the config dir")
	}
}
