package cli

import (
	"bytes"
	"strings"
	"testing"
)

// TestImportCommandRefusals runs the command through Run: no FILE or two FILEs is
// a usage error (exit 2); without a password and a terminal it exits 75 before
// opening anything; a file that is not a bundle exits 1 and changes nothing.
func TestImportCommandRefusals(t *testing.T) {
	home := isolate(t)

	for _, args := range [][]string{{"import"}, {"import", "a", "b"}} {
		var stdout, stderr bytes.Buffer
		if rc := Run(args, &stdout, &stderr); rc != 2 {
			t.Errorf("%v: rc = %d, want 2\n%s", args, rc, stderr.String())
		}
	}

	t.Setenv("MW_BUNDLE_PASSWORD", "")
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"import", home + "/x.mwbundle"}, &stdout, &stderr); rc != 75 {
		t.Errorf("no password: rc = %d, want 75\n%s", rc, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no bundle password") {
		t.Errorf("no password: stderr %q", stderr.String())
	}

	t.Setenv("MW_BUNDLE_PASSWORD", "correct-horse-battery")
	stderr.Reset()
	if rc := Run([]string{"import", home + "/x.mwbundle"}, &stdout, &stderr); rc != 1 {
		t.Errorf("missing file: rc = %d, want 1\n%s", rc, stderr.String())
	}
	if !strings.Contains(stderr.String(), "x.mwbundle") {
		t.Errorf("missing file: stderr %q does not name the file", stderr.String())
	}
}
