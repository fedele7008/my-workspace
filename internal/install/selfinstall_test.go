package install

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testLayout(t *testing.T) Layout {
	t.Helper()
	prefix := filepath.Join(t.TempDir(), "prefix")
	l, err := ResolveLayout(prefix, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// TestInstallCoreSameFile: when the running core already is the target nothing
// is written, and the Component is still filled from the file's bytes.
func TestInstallCoreSameFile(t *testing.T) {
	l := testLayout(t)
	writeFile(t, l.CorePath, "core bytes", 0o755)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(l.CorePath, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(l.CorePath)
	if err != nil {
		t.Fatal(err)
	}
	c, err := InstallCore(l.CorePath, l)
	if err != nil {
		t.Fatalf("InstallCore: %v", err)
	}
	after, err := os.Stat(l.CorePath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the core was rewritten although it is the target")
	}
	sum := sha256.Sum256([]byte("core bytes"))
	if c.Path != l.CorePath || c.SHA256 != hex.EncodeToString(sum[:]) || c.Source != SourceSelf || c.Protocol < 1 {
		t.Errorf("component = %+v", c)
	}
}

// TestInstallCoreSymlinkTarget: a symlink at the target is replaced by a regular
// file holding the core; the file the link pointed to keeps its bytes.
func TestInstallCoreSymlinkTarget(t *testing.T) {
	l := testLayout(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "new-core")
	writeFile(t, exe, "new core", 0o755)
	linked := filepath.Join(dir, "build-output")
	writeFile(t, linked, "build output", 0o755)
	if err := os.MkdirAll(l.BinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linked, l.CorePath); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallCore(exe, l); err != nil {
		t.Fatalf("InstallCore: %v", err)
	}
	fi, err := os.Lstat(l.CorePath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o755 {
		t.Errorf("target mode = %v, want a regular 0755 file", fi.Mode())
	}
	if b, _ := os.ReadFile(l.CorePath); string(b) != "new core" {
		t.Errorf("target holds %q", b)
	}
	if b, _ := os.ReadFile(linked); string(b) != "build output" {
		t.Errorf("the old link target was written through: %q", b)
	}
}

// TestExistingCoreVersion reads `my-workspace version` of an installed core and
// refuses anything that does not answer in that shape within the timeout.
func TestExistingCoreVersion(t *testing.T) {
	old := coreVersionTimeout
	coreVersionTimeout = 500 * time.Millisecond
	t.Cleanup(func() { coreVersionTimeout = old })
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	writeFile(t, good, "#!/bin/sh\n[ \"$1\" = version ] && echo 'my-workspace 1.2.3 (protocol 1)'\n", 0o755)
	garbage := filepath.Join(dir, "garbage")
	writeFile(t, garbage, "#!/bin/sh\necho 'hello there'\n", 0o755)
	slow := filepath.Join(dir, "slow")
	writeFile(t, slow, "#!/bin/sh\nsleep 5\necho 'my-workspace 1.2.3 (protocol 1)'\n", 0o755)

	if v, ok := ExistingCoreVersion(good); !ok || v != "1.2.3" {
		t.Errorf("good: %q, %v", v, ok)
	}
	for _, p := range []string{garbage, filepath.Join(dir, "missing")} {
		if v, ok := ExistingCoreVersion(p); ok {
			t.Errorf("%s: got %q, want false", filepath.Base(p), v)
		}
	}
	start := time.Now()
	if v, ok := ExistingCoreVersion(slow); ok {
		t.Errorf("slow: got %q, want false", v)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("slow core held the call for %v", d)
	}
}

// TestExistingCoreVersionRefusesUntrusted: the file at the target path is run
// only when it is a regular file the installing user or root owns, that group and
// others cannot write, in a directory they cannot write either (A-WR-05). A
// planted script must not run with the installer's privileges.
func TestExistingCoreVersionRefusesUntrusted(t *testing.T) {
	body := "#!/bin/sh\ntouch \"$0.ran\"\necho 'my-workspace 1.2.3 (protocol 1)'\n"
	mk := func(t *testing.T, dirMode, fileMode os.FileMode) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "bin")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "my-workspace")
		writeFile(t, p, body, 0o755)
		if err := os.Chmod(p, fileMode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, dirMode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ran := func(p string) bool { _, err := os.Stat(p + ".ran"); return err == nil }

	if v, ok := ExistingCoreVersion(mk(t, 0o755, 0o755)); !ok || v != "1.2.3" {
		t.Errorf("a private 0755 core: %q, %v", v, ok)
	}
	for name, c := range map[string][2]os.FileMode{
		"group-writable file": {0o755, 0o775},
		"world-writable file": {0o755, 0o757},
		"group-writable dir":  {0o775, 0o755},
		"world-writable dir":  {0o777, 0o755},
	} {
		p := mk(t, c[0], c[1])
		if v, ok := ExistingCoreVersion(p); ok {
			t.Errorf("%s: got %q, want false", name, v)
		}
		if ran(p) {
			t.Errorf("%s: the file was run", name)
		}
	}
	// A symlink at the path is not followed to a binary.
	real := mk(t, 0o755, 0o755)
	link := filepath.Join(filepath.Dir(real), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if v, ok := ExistingCoreVersion(link); ok || ran(real) {
		t.Errorf("symlink: got %q, %v (ran %v)", v, ok, ran(real))
	}
}

func TestTrustedCoreOwner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "my-workspace")
	writeFile(t, p, "x", 0o755)
	owner := os.Geteuid()
	if !trustedCore(p, owner) {
		t.Error("an own file in an own dir must be trusted")
	}
	if owner != 0 && trustedCore(p, owner+1) {
		t.Error("a file owned by another non-root user must not be trusted")
	}
}
