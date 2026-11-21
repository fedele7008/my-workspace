package repoaddon

import (
	"errors"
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
