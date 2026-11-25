package rbtaddon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestParsePosted: the new review request is read from the lines rbt 0.6 prints
// after a post (RESEARCH F8): `Review request #N posted.` and the review's URL on
// a line of its own. The server is the URL part before `/r/<id>/`.
func TestParsePosted(t *testing.T) {
	cases := []struct {
		name       string
		out        string
		id         int
		url, serv  string
		wantParsed bool
	}{
		{"the four lines of a real post", "Review request #4567 posted.\n\nhttps://rb.test/r/4567/\nhttps://rb.test/r/4567/diff/\n",
			4567, "https://rb.test/r/4567/", "https://rb.test", true},
		{"a Review Board installed under a path", "Review request #9 posted.\n\nhttps://h/s/site/r/9/\n",
			9, "https://h/s/site/r/9/", "https://h/s/site", true},
		{"two posted lines: the last one", "Review request #1 posted.\nhttps://a.test/r/1/\nReview request #2 posted.\nhttps://b.test/r/2/\n",
			2, "https://b.test/r/2/", "https://b.test", true},
		{"CRLF line endings", "Review request #12 posted.\r\n\r\nhttp://rb.test:8080/r/12/\r\n",
			12, "http://rb.test:8080/r/12/", "http://rb.test:8080", true},
		{"output before the lines is fine", "Uploading diff...\nwarning: x\nReview request #3 posted.\n\nhttps://rb.test/r/3/\n",
			3, "https://rb.test/r/3/", "https://rb.test", true},
		{"a prompt rbt wrote without a newline before the line", "\n==> HTTP Authentication Required\nUsername: Review request #4567 posted.\r\n\r\nhttps://rb.test/r/4567/\r\n",
			4567, "https://rb.test/r/4567/", "https://rb.test", true},
		{"a posted line quoted in the middle of a sentence", "see Review request #5 posted.\n\nhttps://rb.test/r/5/\n", 0, "", "", false},
		{"a posted line without a URL", "Review request #5 posted.\n", 0, "", "", false},
		{"a URL for another request", "Review request #5 posted.\n\nhttps://rb.test/r/6/\n", 0, "", "", false},
		{"no final dot", "Review request #12 posted\n\nhttps://rb.test/r/12/\n", 0, "", "", false},
		{"a posted line that is only part of a line", "Review request #12 posted. ok\nhttps://rb.test/r/12/\n", 0, "", "", false},
		{"a URL that is not http", "Review request #5 posted.\n\nftp://rb.test/r/5/\n", 0, "", "", false},
		{"nothing to read", "ok\n", 0, "", "", false},
		{"empty", "", 0, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, url, server, ok := parsePosted([]byte(tc.out))
			if ok != tc.wantParsed || id != tc.id || url != tc.url || server != tc.serv {
				t.Errorf("parsePosted = (%d, %q, %q, %v), want (%d, %q, %q, %v)", id, url, server, ok, tc.id, tc.url, tc.serv, tc.wantParsed)
			}
		})
	}
}

// script writes an executable sh script and returns its path.
func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rbt")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// sink replaces where a child's stdout is copied to and restores it.
func sink(t *testing.T, w interface {
	Write([]byte) (int, error)
}) {
	t.Helper()
	old := childStdout
	childStdout = w
	t.Cleanup(func() { childStdout = old })
}

// failWriter is a stdout whose reader went away: every write fails.
type failWriter struct{ n int }

func (f *failWriter) Write(p []byte) (int, error) { f.n++; return 0, errors.New("broken pipe") }

// TestRunChild: the child keeps the add-on's stdin and stderr; its stdout is
// copied through unchanged while the last 64 KiB are kept to read the new review
// request from (tee), or is the add-on's own (no tee); the status is the child's,
// 128 plus the signal for a signal death; a stdout nobody reads never stops the
// reads (T-04-29).
func TestRunChild(t *testing.T) {
	const keep = 64 * 1024
	t.Run("a long output is copied whole and only the last 64 KiB are kept", func(t *testing.T) {
		var out bytes.Buffer
		sink(t, &out)
		// 200 KiB of numbered lines, so the tail is recognisably the end.
		rbt := script(t, `awk 'BEGIN { for (i = 0; i < 25600; i++) printf "line%06d\n", i }'`)
		code, tail, err := runChild(rbt, []string{"rbt", "post"}, os.Environ(), true)
		if err != nil || code != 0 {
			t.Fatalf("code = %d, err = %v", code, err)
		}
		if out.Len() != 25600*11 {
			t.Errorf("copied %d bytes, want %d", out.Len(), 25600*11)
		}
		if len(tail) != keep {
			t.Fatalf("tail is %d bytes, want %d", len(tail), keep)
		}
		if !bytes.Equal(tail, out.Bytes()[out.Len()-keep:]) {
			t.Errorf("the tail is not the last %d bytes of the output", keep)
		}
	})
	t.Run("a stdout file that is not a terminal keeps the pipe", func(t *testing.T) {
		f, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		sink(t, f)
		rbt := script(t, `if [ -t 1 ]; then echo tty; else echo not-tty; fi
echo first
echo second`)
		code, tail, err := runChild(rbt, []string{"rbt", "post"}, os.Environ(), true)
		if err != nil || code != 0 {
			t.Fatalf("code = %d, err = %v", code, err)
		}
		const want = "not-tty\nfirst\nsecond\n"
		got, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("the file holds %q, want %q (LF-only: no pseudo-terminal for a file)", got, want)
		}
		if string(tail) != want {
			t.Errorf("tail = %q, want %q", tail, want)
		}
	})
	t.Run("a short output is kept whole", func(t *testing.T) {
		var out bytes.Buffer
		sink(t, &out)
		rbt := script(t, `printf 'Review request #7 posted.\n\nhttps://rb.test/r/7/\n'`)
		_, tail, err := runChild(rbt, []string{"rbt", "post"}, os.Environ(), true)
		if err != nil {
			t.Fatal(err)
		}
		if string(tail) != out.String() || !strings.Contains(string(tail), "#7 posted.") {
			t.Errorf("tail = %q, copied = %q", tail, out.String())
		}
	})
	t.Run("without tee the stdout is the add-on's and nothing is kept", func(t *testing.T) {
		var out bytes.Buffer
		sink(t, &out)
		rbt := script(t, `echo hello`)
		code, tail, err := runChild(rbt, []string{"rbt", "status"}, os.Environ(), false)
		if err != nil || code != 0 || len(tail) != 0 || out.String() != "hello\n" {
			t.Errorf("code = %d, err = %v, tail = %q, stdout = %q", code, err, tail, out.String())
		}
	})
	t.Run("the status is the child's", func(t *testing.T) {
		sink(t, &bytes.Buffer{})
		for _, tee := range []bool{true, false} {
			rbt := script(t, `echo out; exit 3`)
			code, _, err := runChild(rbt, []string{"rbt", "post"}, os.Environ(), tee)
			if err != nil || code != 3 {
				t.Errorf("tee %v: code = %d, err = %v, want 3", tee, code, err)
			}
		}
	})
	t.Run("killed by a signal is 128 plus the signal", func(t *testing.T) {
		sink(t, &bytes.Buffer{})
		for _, tee := range []bool{true, false} {
			rbt := script(t, `kill -TERM $$`)
			code, _, err := runChild(rbt, []string{"rbt", "post"}, os.Environ(), tee)
			if err != nil || code != 143 {
				t.Errorf("tee %v: code = %d, err = %v, want 143", tee, code, err)
			}
		}
	})
	t.Run("a stdout nobody reads never stops the reads", func(t *testing.T) {
		w := &failWriter{}
		sink(t, w)
		rbt := script(t, `awk 'BEGIN { for (i = 0; i < 25600; i++) printf "line%06d\n", i }'; echo tail-end`)
		code, tail, err := runChild(rbt, []string{"rbt", "post"}, os.Environ(), true)
		if err != nil || code != 0 {
			t.Fatalf("code = %d, err = %v", code, err)
		}
		if !strings.HasSuffix(string(tail), "tail-end\n") || len(tail) != keep {
			t.Errorf("the tail (%d bytes) does not end with the last line: the reads stopped after the failed write", len(tail))
		}
	})
	t.Run("the environment: unbuffered python for tee, the user's encoding kept, the wrapper marker always", func(t *testing.T) {
		probe := `printf '%s|%s|%s' "$PYTHONUNBUFFERED" "$PYTHONIOENCODING" "$MW_RBT_WRAP_ACTIVE"`
		for _, tc := range []struct {
			name string
			tee  bool
			env  []string
			want string
		}{
			{"tee, nothing set", true, []string{"PATH=/usr/bin:/bin"}, "1|utf-8|1"},
			{"tee, the user set an encoding", true, []string{"PATH=/usr/bin:/bin", "PYTHONIOENCODING=latin-1"}, "1|latin-1|1"},
			{"tee, the user set it empty", true, []string{"PATH=/usr/bin:/bin", "PYTHONIOENCODING="}, "1|utf-8|1"},
			{"tee, the user turned buffering off by another value", true, []string{"PATH=/usr/bin:/bin", "PYTHONUNBUFFERED=yes"}, "1|utf-8|1"},
			{"no tee: only the marker", false, []string{"PATH=/usr/bin:/bin"}, "||1"},
		} {
			var out bytes.Buffer
			sink(t, &out)
			rbt := script(t, probe)
			if _, _, err := runChild(rbt, []string{"rbt", "x"}, tc.env, tc.tee); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.want {
				t.Errorf("%s: child saw %q, want %q", tc.name, out.String(), tc.want)
			}
		}
	})
	t.Run("a program that cannot start is an error, not a status", func(t *testing.T) {
		sink(t, &bytes.Buffer{})
		if _, _, err := runChild(filepath.Join(t.TempDir(), "missing"), []string{"rbt"}, os.Environ(), true); err == nil {
			t.Error("a missing program started")
		}
	})
}
