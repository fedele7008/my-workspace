package repoaddon

import (
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestFormFullScreen drives the real full-screen (non line mode) form on a pty:
// it draws the prefilled values on the terminal, Enter through every field
// submits them, and Esc on another run cancels.
func TestFormFullScreen(t *testing.T) {
	run := func(t *testing.T, keys func(master *os.File, drawn func(string) bool, press func(key string) bool)) (Profile, error) {
		t.Helper()
		master, slave, err := pty.Open()
		if err != nil {
			t.Skipf("no pty: %v", err)
		}
		defer master.Close()
		defer slave.Close()
		_ = pty.Setsize(master, &pty.Winsize{Rows: 40, Cols: 120})
		t.Setenv("TERM", "xterm-256color")
		var mu sync.Mutex
		var buf strings.Builder
		screen := func() string { mu.Lock(); defer mu.Unlock(); return buf.String() }
		got := make(chan struct{}, 64)
		go func() {
			b := make([]byte, 4096)
			for {
				n, err := master.Read(b)
				if n > 0 {
					mu.Lock()
					buf.Write(b[:n])
					mu.Unlock()
					select {
					case got <- struct{}{}:
					default:
					}
				}
				if err != nil {
					return
				}
			}
		}()
		p := fullProfile()
		done := make(chan error, 1)
		go func() { done <- profileForm(slave, "Register ~/work/prod-7.2", &p, allFields) }()
		drawn := func(s string) bool {
			deadline := time.After(10 * time.Second)
			for {
				if strings.Contains(screen(), s) {
					return true
				}
				select {
				case <-got:
				case <-deadline:
					return false
				}
			}
		}
		// press sends one key and waits until the form has answered it with new
		// output, so a key is never sent before the form read the previous one
		// (no fixed sleeps; false means the form did not redraw within 5 s).
		press := func(key string) bool {
			before := len(screen())
			_, _ = io.WriteString(master, key)
			deadline := time.After(5 * time.Second)
			for len(screen()) <= before {
				select {
				case <-got:
				case <-deadline:
					return false
				}
			}
			return true
		}
		keys(master, drawn, press)
		select {
		case err := <-done:
			return p, err
		case <-time.After(15 * time.Second):
			t.Fatalf("form did not finish; screen so far:\n%q", screen())
			return p, nil
		}
	}

	t.Run("enter keeps the prefilled values", func(t *testing.T) {
		p, err := run(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			if !drawn("release/7.2") {
				t.Error("the prefilled ref was never drawn on the terminal")
			}
			for i := range allFields {
				// The last Enter submits and closes the form: it may leave no
				// further output to wait for.
				if !press("\r") && i < len(allFields)-1 {
					t.Errorf("the form did not react to Enter on field %d", i+1)
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if p != fullProfile() {
			t.Errorf("answers = %+v, want the prefilled profile", p)
		}
	})
	t.Run("esc cancels", func(t *testing.T) {
		_, err := run(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			// Tab moves to the next field: once the form has redrawn for it, it is
			// certainly reading keys, and Esc cannot be lost.
			if !press("\t") {
				t.Error("the form did not react to Tab")
			}
			_, _ = io.WriteString(m, "\x1b")
		})
		if !errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want ErrFormCancelled", err)
		}
	})
}
