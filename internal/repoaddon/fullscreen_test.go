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
	run := func(t *testing.T, keys func(master *os.File, drawn func(string) bool)) (Profile, error) {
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
		keys(master, drawn)
		select {
		case err := <-done:
			return p, err
		case <-time.After(15 * time.Second):
			t.Fatalf("form did not finish; screen so far:\n%q", screen())
			return p, nil
		}
	}

	t.Run("enter keeps the prefilled values", func(t *testing.T) {
		p, err := run(t, func(m *os.File, drawn func(string) bool) {
			if !drawn("release/7.2") {
				t.Error("the prefilled ref was never drawn on the terminal")
			}
			for range allFields {
				_, _ = io.WriteString(m, "\r")
				time.Sleep(50 * time.Millisecond)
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
		_, err := run(t, func(m *os.File, drawn func(string) bool) {
			drawn("release/7.2")
			time.Sleep(100 * time.Millisecond)
			_, _ = io.WriteString(m, "\x1b")
		})
		if !errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want ErrFormCancelled", err)
		}
	})
}
