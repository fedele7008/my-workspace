package cli

import (
	"bytes"
	"strings"
	"testing"

	"my-workspace/internal/portable"
)

// rw is a terminal double: reads come from in, writes are kept in out.
type rw struct {
	in  *strings.Reader
	out bytes.Buffer
}

func (r *rw) Read(p []byte) (int, error)  { return r.in.Read(p) }
func (r *rw) Write(p []byte) (int, error) { return r.out.Write(p) }

// TestAskTree (D-21): the per-tree question takes s, n or o (and the long words),
// treats an empty line, end of input and three unknown answers as skip, and only
// ever overwrites on an explicit o.
func TestAskTree(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        portable.TreeChoice
		asked       int
	}{
		{"empty-is-skip", "\n", portable.TreeSkip, 1},
		{"s", "s\n", portable.TreeSkip, 1},
		{"n", "n\n", portable.TreeBeside, 1},
		{"next-upper", "NEXT\n", portable.TreeBeside, 1},
		{"o", "o\n", portable.TreeOverwrite, 1},
		{"overwrite", " overwrite \n", portable.TreeOverwrite, 1},
		{"y-is-not-overwrite", "y\n\n", portable.TreeSkip, 2},
		{"unknown-then-n", "x\nn\n", portable.TreeBeside, 2},
		{"three-unknown-is-skip", "x\ny\nz\nn\n", portable.TreeSkip, 3},
		{"end-of-input-is-skip", "", portable.TreeSkip, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tty := &rw{in: strings.NewReader(tc.input)}
			got, have := askTreeOn(tty, "solo", "/home/u/work/solo", "/home/u")
			if got != tc.want || !have {
				t.Fatalf("askTreeOn = %v, %v, want %v, true", got, have, tc.want)
			}
			if n := strings.Count(tty.out.String(), "tree solo: ~/work/solo already exists."); n != tc.asked {
				t.Errorf("asked %d times, want %d:\n%s", n, tc.asked, tty.out.String())
			}
			if !strings.Contains(tty.out.String(), "as solo.imported,") {
				t.Errorf("prompt does not name the beside folder:\n%s", tty.out.String())
			}
		})
	}
}
