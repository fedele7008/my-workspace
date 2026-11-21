//go:build unix

package addon

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

func TestValidCapability(t *testing.T) {
	for _, ok := range []string{"repo.resolve", "a.b", "my-addon.do-it", "repo.a.b_c-d"} {
		if !ValidCapability(ok) {
			t.Errorf("ValidCapability(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "bad", ".x", "repo.", "Repo.x", "repo.X", "1repo.x", "repo.1x", "repo x.y", "repo.x y", "repo/x.y", "repo.x\n", "../x.y"} {
		if ValidCapability(bad) {
			t.Errorf("ValidCapability(%q) = true, want false", bad)
		}
	}
}

// TestRunQueryStdin: the request reaches the provider on stdin, and the answer
// is exactly one JSON value within the cap; every other outcome is an error that
// names its cause.
func TestRunQueryStdin(t *testing.T) {
	const timeout = 300 * time.Millisecond

	t.Run("request on stdin is the answer", func(t *testing.T) {
		exe := script(t, `[ "$1" = __query ] && [ "$2" = repo.resolve ] || exit 9`+"\ncat")
		req := []byte(`{"path":"/a b/c"}`)
		out, err := RunQuery(exe, baseEnv, "repo.resolve", req, 2*time.Second)
		if err != nil || string(out) != string(req) {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	})

	t.Run("a nil request is an empty stdin, not the terminal", func(t *testing.T) {
		exe := script(t, `cat >/dev/null; printf '{"n":1}\n'`)
		out, err := RunQuery(exe, baseEnv, "repo.resolve", nil, 2*time.Second)
		if err != nil || string(out) != `{"n":1}` {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	})

	t.Run("the environment is exactly the one passed", func(t *testing.T) {
		exe := script(t, `printf '"%s"\n' "$MW_QUERY_DEPTH"`)
		out, err := RunQuery(exe, append([]string{"PATH=/usr/bin:/bin"}, protocol.EnvQueryDepth+"=1"), "repo.resolve", []byte(`{}`), 2*time.Second)
		if err != nil || string(out) != `"1"` {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		exe := script(t, "echo $$ > '"+pidFile+"'\nsleep 30 &\nsleep 30")
		start := time.Now()
		_, err := RunQuery(exe, baseEnv, "repo.resolve", []byte(`{}`), timeout)
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("err = %v, want timed out", err)
		}
		if d := time.Since(start); d > timeout+time.Second {
			t.Fatalf("took %s, want at most timeout+1s", d)
		}
	})

	t.Run("oversize answer", func(t *testing.T) {
		exe := script(t, "head -c 71680 /dev/zero | tr '\\0' a")
		_, err := RunQuery(exe, baseEnv, "repo.resolve", []byte(`{}`), 5*time.Second)
		if err == nil || !strings.Contains(err.Error(), "larger than 64 KiB") {
			t.Fatalf("err = %v, want larger than 64 KiB", err)
		}
	})

	t.Run("an answer of exactly the cap is accepted", func(t *testing.T) {
		// A JSON string of 64 KiB including its two quotes and the newline.
		exe := script(t, `printf '"'; head -c 65533 /dev/zero | tr '\0' a; printf '"\n'`)
		out, err := RunQuery(exe, baseEnv, "repo.resolve", []byte(`{}`), 5*time.Second)
		if err != nil || len(out) != 65535 {
			t.Fatalf("len(out) = %d, err = %v", len(out), err)
		}
	})

	for _, tc := range []struct{ name, body string }{
		{"not json", `echo not json`},
		{"two json values", `printf '{"a":1}\n{"b":2}\n'`},
		{"two values on one line", `printf '1 2\n'`},
		{"trailing garbage", `printf '{"a":1} x\n'`},
		{"empty answer", `exit 0`},
		{"truncated json", `printf '{"a":'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := RunQuery(script(t, tc.body), baseEnv, "repo.resolve", []byte(`{}`), 2*time.Second)
			if err == nil || !strings.Contains(err.Error(), "not JSON") {
				t.Fatalf("err = %v, want not JSON", err)
			}
		})
	}

	t.Run("exit status", func(t *testing.T) {
		out, err := RunQuery(script(t, "echo '{}'\nexit 3"), baseEnv, "repo.resolve", []byte(`{}`), 2*time.Second)
		if err == nil || !strings.Contains(err.Error(), "exit status 3") {
			t.Fatalf("err = %v, want exit status 3", err)
		}
		if out != nil {
			t.Fatalf("out = %q, want no answer from a failed provider", out)
		}
	})

	t.Run("stderr is discarded, never part of the answer or the error", func(t *testing.T) {
		exe := script(t, `echo 'secret diagnostics' >&2; echo '{"ok":true}'; exit 0`)
		out, err := RunQuery(exe, baseEnv, "repo.resolve", []byte(`{}`), 2*time.Second)
		if err != nil || string(out) != `{"ok":true}` {
			t.Fatalf("out = %q, err = %v", out, err)
		}
		exe = script(t, `echo 'secret diagnostics' >&2; exit 4`)
		if _, err := RunQuery(exe, baseEnv, "repo.resolve", []byte(`{}`), 2*time.Second); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("err = %v, want an error without the provider's stderr", err)
		}
	})

	t.Run("a missing executable", func(t *testing.T) {
		if _, err := RunQuery(filepath.Join(t.TempDir(), "nope"), baseEnv, "repo.resolve", []byte(`{}`), time.Second); err == nil {
			t.Fatal("err = nil, want an exec failure")
		}
	})
}
