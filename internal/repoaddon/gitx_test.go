package repoaddon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// typeFromLsRemote works on ls-remote output only, so the ref-typing rules are
// pinned without a git binary (the lane scripts run the same rules against a
// real remote).
func TestTypeFromLsRemote(t *testing.T) {
	const sha = "0123456789012345678901234567890123456789"
	cases := []struct {
		name, out, ref, want string
		err                  error
	}{
		{"branch", sha + "\trefs/heads/release/7.2\n", "release/7.2", "branch", nil},
		{"lightweight tag", sha + "\trefs/tags/v7.2.1\n", "v7.2.1", "tag", nil},
		{"annotated tag with peeled line", sha + "\trefs/tags/rel-7.3\n" + sha + "\trefs/tags/rel-7.3^{}\n", "rel-7.3", "tag", nil},
		{"both: branch wins", sha + "\trefs/heads/dup\n" + sha + "\trefs/tags/dup\n", "dup", "branch", nil},
		{"suffix match is not a match", sha + "\trefs/heads/feature/release/7.2\n", "release/7.2", "", ErrUnknownRef},
		{"nothing", "", "nope", "", ErrUnknownRef},
		{"line without a tab", "garbage\n", "x", "", ErrUnknownRef},
	}
	for _, c := range cases {
		got, err := typeFromLsRemote(c.out, c.ref)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: typeFromLsRemote = %q, %v; want %q, %v", c.name, got, err, c.want, c.err)
		}
	}
}

// TestAbsLocalRemote: a relative local path is made absolute so the clone, which
// runs in another directory than ls-remote, can still find it (WR-01).
func TestAbsLocalRemote(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, in := range []string{"src", "./src", "../" + filepath.Base(dir) + "/src"} {
		got := AbsLocalRemote(in)
		if !filepath.IsAbs(got) || filepath.Base(got) != "src" {
			t.Errorf("AbsLocalRemote(%q) = %q, want an absolute path to src", in, got)
		}
		if _, err := os.Stat(got); err != nil {
			t.Errorf("AbsLocalRemote(%q) = %q does not exist: %v", in, got, err)
		}
	}
	for _, in := range []string{
		"https://host/x.git", "ssh://git@host/x", "git@host:org/x.git", "host:x", "missing", "./missing",
	} {
		if got := AbsLocalRemote(in); got != in {
			t.Errorf("AbsLocalRemote(%q) = %q, want it unchanged", in, got)
		}
	}
}
