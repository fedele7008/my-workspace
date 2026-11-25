package rbtaddon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func readState(t *testing.T, dir string) State {
	t.Helper()
	b, err := os.ReadFile(statePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("state.json is not JSON: %v\n%s", err, b)
	}
	return s
}

func writeState(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(statePath(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath(dir), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestState (D-16, T-04-34): state.json holds the repos whose link offer was
// declined. It is machine-local, lives under the state directory, is read leniently
// (a missing, corrupt or newer file is an empty state and a warning, never a
// failure) and is written under a lock; a file from a newer version is never
// overwritten.
func TestState(t *testing.T) {
	now := time.Date(2026, 11, 25, 9, 30, 0, 0, time.UTC)

	t.Run("the path is <state>/rbt/state.json", func(t *testing.T) {
		if got, want := statePath("/s"), filepath.Join("/s", "rbt", "state.json"); got != want {
			t.Errorf("statePath = %q, want %q", got, want)
		}
	})

	t.Run("a missing file is an empty state and no error", func(t *testing.T) {
		s, err := LoadState(t.TempDir())
		if err != nil || len(s.DeclinedLinks) != 0 || s.Version != 1 {
			t.Errorf("LoadState = %+v, %v", s, err)
		}
		if s.DeclinedLinks == nil {
			t.Error("DeclinedLinks is nil; callers write into it")
		}
	})

	t.Run("no state directory is an empty state and no error", func(t *testing.T) {
		if s, err := LoadState(""); err != nil || len(s.DeclinedLinks) != 0 {
			t.Errorf("LoadState(\"\") = %+v, %v", s, err)
		}
		if err := DeclineLink("", "p72", now); err == nil || !strings.Contains(err.Error(), "MW_STATE_DIR") {
			t.Errorf("DeclineLink with no state dir: %v, want an error naming MW_STATE_DIR", err)
		}
	})

	t.Run("a corrupt file is an empty state and an error; a decline replaces it", func(t *testing.T) {
		dir := t.TempDir()
		writeState(t, dir, "{not json")
		s, err := LoadState(dir)
		if err == nil || !strings.Contains(err.Error(), "state.json") || len(s.DeclinedLinks) != 0 {
			t.Errorf("LoadState = %+v, %v, want an empty state and an error naming state.json", s, err)
		}
		if err := DeclineLink(dir, "p72", now); err != nil {
			t.Fatalf("DeclineLink over a corrupt file: %v", err)
		}
		if got := readState(t, dir); got.Version != 1 || !got.DeclinedLinks["p72"].Equal(now) {
			t.Errorf("state after = %+v", got)
		}
	})

	t.Run("a newer version is an empty state, an error, and is never overwritten", func(t *testing.T) {
		dir := t.TempDir()
		const newer = `{"version":2,"declined_links":{"p72":"2026-01-01T00:00:00Z"},"future":true}`
		writeState(t, dir, newer)
		s, err := LoadState(dir)
		if err == nil || !strings.Contains(err.Error(), "newer") || len(s.DeclinedLinks) != 0 {
			t.Errorf("LoadState = %+v, %v, want an empty state and an error saying newer", s, err)
		}
		if err := DeclineLink(dir, "p73", now); err == nil || !strings.Contains(err.Error(), "newer") {
			t.Errorf("DeclineLink over a newer file: %v, want the newer-version error", err)
		}
		if err := ForgetDeclines(dir, []string{"p72"}); err == nil {
			t.Error("ForgetDeclines over a newer file succeeded")
		}
		if b, _ := os.ReadFile(statePath(dir)); string(b) != newer {
			t.Errorf("the newer file was rewritten: %s", b)
		}
	})

	t.Run("declining twice keeps one entry", func(t *testing.T) {
		dir := t.TempDir()
		if err := DeclineLink(dir, "p72", now); err != nil {
			t.Fatal(err)
		}
		first, _ := os.ReadFile(statePath(dir))
		if err := DeclineLink(dir, "p72", now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if again, _ := os.ReadFile(statePath(dir)); string(again) != string(first) {
			t.Errorf("a second decline rewrote the file:\n%s\nwas:\n%s", again, first)
		}
		s, err := LoadState(dir)
		if err != nil || len(s.DeclinedLinks) != 1 || !s.DeclinedLinks["p72"].Equal(now) {
			t.Errorf("LoadState = %+v, %v", s, err)
		}
	})

	t.Run("concurrent declines for different repos both land", func(t *testing.T) {
		dir := t.TempDir()
		var wg sync.WaitGroup
		keys := []string{"p72", "p73", "notes", "other", "more"}
		errs := make([]error, len(keys))
		for i, k := range keys {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = DeclineLink(dir, k, now)
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("DeclineLink(%s): %v", keys[i], err)
			}
		}
		s, err := LoadState(dir)
		if err != nil || len(s.DeclinedLinks) != len(keys) {
			t.Errorf("LoadState = %+v, %v, want all %d repos", s, err, len(keys))
		}
	})

	t.Run("the file is private to the user", func(t *testing.T) {
		dir := t.TempDir()
		if err := DeclineLink(dir, "p72", now); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(statePath(dir))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("state.json: %v, %v, want mode 0600", fi, err)
		}
	})

	t.Run("ForgetDeclines drops the named repos and leaves the rest", func(t *testing.T) {
		dir := t.TempDir()
		for _, k := range []string{"p72", "p73", "notes"} {
			if err := DeclineLink(dir, k, now); err != nil {
				t.Fatal(err)
			}
		}
		if err := ForgetDeclines(dir, []string{"p72", "nosuch", "notes"}); err != nil {
			t.Fatal(err)
		}
		s, _ := LoadState(dir)
		if len(s.DeclinedLinks) != 1 || s.DeclinedLinks["p73"].IsZero() {
			t.Errorf("declines = %v, want only p73", s.DeclinedLinks)
		}
	})

	t.Run("forgetting from no file creates none", func(t *testing.T) {
		dir := t.TempDir()
		if err := ForgetDeclines(dir, []string{"p72"}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(statePath(dir)); !os.IsNotExist(err) {
			t.Errorf("state.json exists after forgetting from nothing (err %v)", err)
		}
		if err := ForgetDeclines("", []string{"p72"}); err != nil {
			t.Errorf("no state directory: %v", err)
		}
	})
}
