package cli

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"my-workspace/internal/ttyio"
)

// TestMain keeps every test in this package off the developer's real terminal:
// the terminal prompts (the bundle password, the hook confirmation) answer "no
// terminal" unless a test replaces them.
func TestMain(m *testing.M) {
	readTerminalPassword = func(string) (string, error) { return "", ttyio.ErrNoTTY }
	confirmApply = func(string) (bool, bool) { return false, false }
	os.Exit(m.Run())
}

// passwordScript replaces the terminal prompt with a script of answers and
// records the prompts it was asked; once the answers run out it fails.
type passwordScript struct {
	answers []string
	asked   []string
}

func (s *passwordScript) read(prompt string) (string, error) {
	s.asked = append(s.asked, prompt)
	if len(s.asked) > len(s.answers) {
		return "", errors.New("script exhausted")
	}
	return s.answers[len(s.asked)-1], nil
}

func passwordWithScript(t *testing.T, answers ...string) *passwordScript {
	t.Helper()
	s := &passwordScript{answers: answers}
	old := readTerminalPassword
	readTerminalPassword = s.read
	t.Cleanup(func() { readTerminalPassword = old })
	return s
}

// TestBundlePasswordEnv (D-10, A5): MW_BUNDLE_PASSWORD is read once and gone from
// the process environment afterwards; on export it is held to the 12-character
// minimum, counted in runes; import and inspect accept any non-empty value.
func TestBundlePasswordEnv(t *testing.T) {
	t.Run("consumed", func(t *testing.T) {
		t.Setenv("MW_BUNDLE_PASSWORD", "correct-horse-battery")
		pw, err := bundlePassword(&bytes.Buffer{}, true)
		if err != nil || pw != "correct-horse-battery" {
			t.Fatalf("bundlePassword = %q, %v", pw, err)
		}
		if v, ok := os.LookupEnv("MW_BUNDLE_PASSWORD"); ok {
			t.Errorf("MW_BUNDLE_PASSWORD still set to %q", v)
		}
	})
	t.Run("short-on-export", func(t *testing.T) {
		t.Setenv("MW_BUNDLE_PASSWORD", "elevenchars") // 11 runes
		pw, err := bundlePassword(&bytes.Buffer{}, true)
		var xe *exitError
		if pw != "" || !errors.As(err, &xe) || xe.code != 1 || !strings.Contains(xe.msg, "12 characters") {
			t.Fatalf("bundlePassword = %q, %v; want exit 1 naming the 12-character minimum", pw, err)
		}
		if strings.Contains(xe.msg, "elevenchars") {
			t.Errorf("the message carries the password: %q", xe.msg)
		}
		if _, ok := os.LookupEnv("MW_BUNDLE_PASSWORD"); ok {
			t.Errorf("MW_BUNDLE_PASSWORD still set after a refusal")
		}
	})
	t.Run("multibyte-counts-runes", func(t *testing.T) {
		// 12 runes, 24 bytes: long enough by characters.
		t.Setenv("MW_BUNDLE_PASSWORD", "비밀번호비밀번호비밀번호")
		if pw, err := bundlePassword(&bytes.Buffer{}, true); err != nil || pw == "" {
			t.Fatalf("bundlePassword = %q, %v; want it accepted", pw, err)
		}
	})
	t.Run("short-is-fine-on-import", func(t *testing.T) {
		t.Setenv("MW_BUNDLE_PASSWORD", "x")
		if pw, err := bundlePassword(&bytes.Buffer{}, false); err != nil || pw != "x" {
			t.Fatalf("bundlePassword = %q, %v; want any non-empty value accepted", pw, err)
		}
	})
}

// TestBundlePasswordTerminal (D-10): the terminal path of export asks twice,
// refuses a short entry and two different entries, and gives up after three
// rounds; import and inspect ask once. No message carries a typed value.
func TestBundlePasswordTerminal(t *testing.T) {
	const good = "correct-horse-battery"
	unsetEnv := func(t *testing.T) { t.Setenv("MW_BUNDLE_PASSWORD", ""); os.Unsetenv("MW_BUNDLE_PASSWORD") }

	t.Run("export-twice", func(t *testing.T) {
		unsetEnv(t)
		s := passwordWithScript(t, good, good)
		pw, err := bundlePassword(&bytes.Buffer{}, true)
		if err != nil || pw != good {
			t.Fatalf("bundlePassword = %q, %v", pw, err)
		}
		if want := []string{"Bundle password: ", "Repeat password: "}; !slices.Equal(s.asked, want) {
			t.Errorf("prompts = %q, want %q", s.asked, want)
		}
	})
	t.Run("export-short-then-good", func(t *testing.T) {
		unsetEnv(t)
		passwordWithScript(t, "short", good, good)
		var stderr bytes.Buffer
		pw, err := bundlePassword(&stderr, true)
		if err != nil || pw != good {
			t.Fatalf("bundlePassword = %q, %v", pw, err)
		}
		if got := stderr.String(); got != "password too short (at least 12 characters); try again\n" {
			t.Errorf("stderr = %q", got)
		}
	})
	t.Run("export-differ-then-good", func(t *testing.T) {
		unsetEnv(t)
		passwordWithScript(t, good, good+"x", good, good)
		var stderr bytes.Buffer
		pw, err := bundlePassword(&stderr, true)
		if err != nil || pw != good {
			t.Fatalf("bundlePassword = %q, %v", pw, err)
		}
		if got := stderr.String(); got != "passwords differ; try again\n" {
			t.Errorf("stderr = %q", got)
		}
	})
	t.Run("export-gives-up", func(t *testing.T) {
		unsetEnv(t)
		s := passwordWithScript(t, "a", "b", "c")
		var stderr bytes.Buffer
		pw, err := bundlePassword(&stderr, true)
		var xe *exitError
		if pw != "" || !errors.As(err, &xe) || xe.code != 1 || xe.msg != "no password confirmed; nothing was written" {
			t.Fatalf("bundlePassword = %q, %v; want exit 1 no password confirmed", pw, err)
		}
		if len(s.asked) != passwordAttempts {
			t.Errorf("asked %d times, want %d", len(s.asked), passwordAttempts)
		}
		for _, secret := range []string{"a", "b", "c"} {
			if strings.Contains(stderr.String()+xe.msg, " "+secret+" ") {
				t.Errorf("a message carries the entry %q", secret)
			}
		}
	})
	t.Run("import-once", func(t *testing.T) {
		unsetEnv(t)
		s := passwordWithScript(t, "x")
		pw, err := bundlePassword(&bytes.Buffer{}, false)
		if err != nil || pw != "x" {
			t.Fatalf("bundlePassword = %q, %v; want a short password accepted", pw, err)
		}
		if want := []string{"Bundle password: "}; !slices.Equal(s.asked, want) {
			t.Errorf("prompts = %q, want %q", s.asked, want)
		}
	})
	t.Run("import-empty-then-good", func(t *testing.T) {
		unsetEnv(t)
		passwordWithScript(t, "", "pw")
		var stderr bytes.Buffer
		pw, err := bundlePassword(&stderr, false)
		if err != nil || pw != "pw" {
			t.Fatalf("bundlePassword = %q, %v", pw, err)
		}
		if got := stderr.String(); got != "empty password; try again\n" {
			t.Errorf("stderr = %q", got)
		}
	})
	t.Run("import-gives-up", func(t *testing.T) {
		unsetEnv(t)
		passwordWithScript(t, "", "", "")
		_, err := bundlePassword(&bytes.Buffer{}, false)
		var xe *exitError
		if !errors.As(err, &xe) || xe.code != 1 {
			t.Fatalf("err = %v, want exit 1", err)
		}
	})
	t.Run("no-terminal-is-75", func(t *testing.T) {
		unsetEnv(t)
		old := readTerminalPassword
		readTerminalPassword = func(string) (string, error) { return "", ttyio.ErrNoTTY }
		t.Cleanup(func() { readTerminalPassword = old })
		for _, confirm := range []bool{true, false} {
			_, err := bundlePassword(&bytes.Buffer{}, confirm)
			var xe *exitError
			if !errors.As(err, &xe) || xe.code != 75 || xe.msg != "no bundle password: set MW_BUNDLE_PASSWORD, or run on a terminal" {
				t.Errorf("confirm=%v: err = %v, want exit 75 with the documented message", confirm, err)
			}
		}
	})
	t.Run("read-failure-is-1", func(t *testing.T) {
		unsetEnv(t)
		passwordWithScript(t) // exhausted at once: "script exhausted"
		_, err := bundlePassword(&bytes.Buffer{}, false)
		var xe *exitError
		if !errors.As(err, &xe) || xe.code != 1 {
			t.Fatalf("err = %v, want exit 1", err)
		}
	})
}
