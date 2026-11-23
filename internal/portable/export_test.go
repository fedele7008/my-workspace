package portable

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/bundle"
)

func init() { bundle.WorkFactor = 10 }

func names(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// TestWriteBundleLeavesNothingBehind (D-06): a refused bundle leaves neither the
// target nor a temporary file, an existing target is never replaced without force,
// and a good bundle is the only file in the directory with mode 0600.
func TestWriteBundleLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "ws.mwbundle")
	small := []bundle.Entry{{Path: "core/config.yaml", Data: []byte("schema: 1\n")}}

	huge := []bundle.Entry{{Path: "core/config.yaml", Data: make([]byte, bundle.MaxDataFileBytes+1)}}
	err := writeBundle(out, false, "correct-horse-battery", bundle.Manifest{}, huge, nil)
	if !errors.Is(err, bundle.ErrTooLarge) {
		t.Fatalf("oversize: %v, want ErrTooLarge", err)
	}
	if got := names(t, dir); len(got) != 0 {
		t.Fatalf("after a refusal the directory holds %v, want nothing", got)
	}

	if err := writeBundle(out, false, "correct-horse-battery", bundle.Manifest{}, small, nil); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); len(got) != 1 || got[0] != "ws.mwbundle" {
		t.Fatalf("after a write the directory holds %v, want only ws.mwbundle", got)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	before, _ := os.ReadFile(out)

	err = writeBundle(out, false, "correct-horse-battery", bundle.Manifest{}, small, nil)
	var xe *ExitError
	if !errors.As(err, &xe) || xe.Code != 1 {
		t.Fatalf("second write: %v, want ExitError 1", err)
	}
	if after, _ := os.ReadFile(out); string(after) != string(before) {
		t.Errorf("the existing bundle was changed without --force")
	}
	if got := names(t, dir); len(got) != 1 {
		t.Errorf("a temporary file was left behind: %v", got)
	}

	if err := writeBundle(out, true, "correct-horse-battery", bundle.Manifest{}, small, nil); err != nil {
		t.Fatalf("forced write: %v", err)
	}
	if after, _ := os.ReadFile(out); string(after) == string(before) {
		t.Errorf("--force did not replace the bundle")
	}
	if got := names(t, dir); len(got) != 1 {
		t.Errorf("a temporary file was left behind after --force: %v", got)
	}
}

// TestExportEmptyPassword (MIG-02 empty): an empty bundle password is refused
// before anything is looked at or written.
func TestExportEmptyPassword(t *testing.T) {
	out := filepath.Join(t.TempDir(), "x.mwbundle")
	_, err := Export(ExportOptions{Out: out, Password: ""})
	var xe *ExitError
	if !errors.As(err, &xe) || xe.Code != 1 || !strings.Contains(xe.Msg, "password is empty") {
		t.Fatalf("err = %v, want ExitError{1} naming the empty password", err)
	}
	if _, serr := os.Lstat(out); serr == nil {
		t.Error("a bundle was written without a password")
	}
}
