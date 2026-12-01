package ttyio

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// failingTerm is a terminal whose reads fail.
type failingTerm struct{ confirmTerm }

func (f *failingTerm) Read([]byte) (int, error) { return 0, errors.New("read error") }

// TestTypedName (D-13, T-05-03): only the exact name, with nothing but its line
// ending, confirms; the banner goes to the terminal alone; no terminal is told
// apart from a cancel.
func TestTypedName(t *testing.T) {
	const banner = "\n  PRODUCTION  prod-eu\n  Type the cluster name to run it, or press Enter to cancel:\n  > "
	for _, c := range []struct {
		name, keys string
		ok         bool
	}{
		{"exact", "prod-eu\n", true},
		{"exact crlf", "prod-eu\r\n", true},
		{"trailing space", "prod-eu \n", false},
		{"leading space", " prod-eu\n", false},
		{"other case", "PROD-EU\n", false},
		{"prefix", "prod\n", false},
		{"longer", "prod-eu2\n", false},
		{"empty line", "\n", false},
		{"y", "y\n", false},
		{"end of input", "", false},
		{"no newline", "prod-eu", false},
		{"line longer than the cap", strings.Repeat("p", confirmMaxLine+10) + "\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			term := confirmWith(t, c.keys)
			ok, have := TypedName(banner, "prod-eu")
			if ok != c.ok || !have {
				t.Errorf("TypedName(%q) = %v, %v; want %v, true", c.keys, ok, have, c.ok)
			}
			if got := term.out.String(); got != banner {
				t.Errorf("terminal output = %q, want just the banner", got)
			}
			if !term.closed {
				t.Error("the terminal was not closed")
			}
		})
	}

	t.Run("empty want never confirms", func(t *testing.T) {
		confirmWith(t, "\n")
		if ok, have := TypedName(banner, ""); ok || !have {
			t.Errorf("TypedName with an empty want = %v, %v; want false, true", ok, have)
		}
	})

	t.Run("read error", func(t *testing.T) {
		term := &failingTerm{}
		old := confirmTTY
		confirmTTY = func() (io.ReadWriteCloser, error) { return term, nil }
		t.Cleanup(func() { confirmTTY = old })
		if ok, have := TypedName(banner, "prod-eu"); ok || !have {
			t.Errorf("TypedName on a read error = %v, %v; want false, true", ok, have)
		}
	})

	t.Run("no terminal", func(t *testing.T) {
		old := confirmTTY
		confirmTTY = func() (io.ReadWriteCloser, error) { return nil, errors.New("no /dev/tty") }
		t.Cleanup(func() { confirmTTY = old })
		if ok, have := TypedName(banner, "prod-eu"); ok || have {
			t.Errorf("TypedName without a terminal = %v, %v; want false, false", ok, have)
		}
	})
}
