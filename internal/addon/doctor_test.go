//go:build unix

package addon

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"my-workspace/pkg/protocol"
)

// TestRunDoctor (DOC-02, D-21, T-03-38): the __doctor answer of an add-on is
// untrusted text for the user's terminal. Every failure is one error that names
// its cause, and a hostile answer is bounded and cleaned.
func TestRunDoctor(t *testing.T) {
	const timeout = 300 * time.Millisecond

	t.Run("a good answer keeps its order", func(t *testing.T) {
		exe := script(t, `[ "$1" = __doctor ] || exit 9`+"\n"+
			`printf '%s\n' '{"checks":[{"status":"warn","message":"b","fix":"do b"},{"status":"ok","message":"a"}]}'`)
		got, err := RunDoctor(exe, baseEnv, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		want := []protocol.DoctorCheck{{Status: "warn", Message: "b", Fix: "do b"}, {Status: "ok", Message: "a"}}
		if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("checks = %+v, want %+v", got, want)
		}
	})

	t.Run("an empty answer is no checks", func(t *testing.T) {
		exe := script(t, `printf '{"checks":[]}'`)
		got, err := RunDoctor(exe, baseEnv, 2*time.Second)
		if err != nil || len(got) != 0 {
			t.Fatalf("checks = %+v, err = %v", got, err)
		}
	})

	failures := []struct{ name, body, want string }{
		{"hang", `sleep 30`, "timed out after"},
		{"exit status", `exit 3`, "exit status 3"},
		{"not json", `echo "not json"`, "answer is not JSON"},
		{"two values", `printf '{"checks":[]} {"checks":[]}'`, "answer is not JSON"},
		{"trailing garbage", `printf '{"checks":[]} x'`, "answer is not JSON"},
		{"too large", `head -c 71680 /dev/zero | tr '\0' 'a'`, "answer larger than 64 KiB"},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			exe := script(t, tc.body)
			start := time.Now()
			got, err := RunDoctor(exe, baseEnv, timeout)
			if err == nil || !strings.Contains(err.Error(), tc.want) || got != nil {
				t.Fatalf("checks = %+v, err = %v, want an error containing %q", got, err, tc.want)
			}
			if time.Since(start) > 5*time.Second {
				t.Errorf("the call took %s; the timeout is %s", time.Since(start), timeout)
			}
		})
	}

	t.Run("the failure never repeats add-on text", func(t *testing.T) {
		exe := script(t, `echo "SECRET-TEXT" >&2; echo "SECRET-TEXT"; exit 4`)
		_, err := RunDoctor(exe, baseEnv, 2*time.Second)
		if err == nil || strings.Contains(err.Error(), "SECRET-TEXT") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("300 checks give 200 and the warning", func(t *testing.T) {
		exe := script(t, `i=0; printf '{"checks":['; while [ $i -lt 300 ]; do [ $i -gt 0 ] && printf ','; printf '{"status":"ok","message":"c%d"}' $i; i=$((i+1)); done; printf ']}'`)
		got, err := RunDoctor(exe, baseEnv, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != protocol.DoctorMaxChecks+1 {
			t.Fatalf("len = %d, want 201", len(got))
		}
		if got[199].Message != "c199" {
			t.Errorf("check 200 = %+v, want c199 (the first 200 are kept)", got[199])
		}
		last := got[200]
		if last.Status != "warn" || last.Message != "more than 200 checks; the rest were dropped" || last.Fix != "" {
			t.Errorf("last = %+v, want the more-than-200 warning without a fix", last)
		}
	})

	t.Run("a long message and fix are cut at 500 runes", func(t *testing.T) {
		long := strings.Repeat("é", 600)
		exe := script(t, `printf '{"checks":[{"status":"warn","message":"`+long+`","fix":"`+long+`"}]}'`)
		got, err := RunDoctor(exe, baseEnv, 2*time.Second)
		if err != nil || len(got) != 1 {
			t.Fatalf("checks = %+v, err = %v", got, err)
		}
		want := strings.Repeat("é", 500) + "…"
		if got[0].Message != want || got[0].Fix != want {
			t.Errorf("message has %d runes, fix %d; want 500 runes plus an ellipsis", utf8.RuneCountInString(got[0].Message), utf8.RuneCountInString(got[0].Fix))
		}
		short := strings.Repeat("é", 500)
		exe = script(t, `printf '{"checks":[{"status":"ok","message":"`+short+`"}]}'`)
		got, err = RunDoctor(exe, baseEnv, 2*time.Second)
		if err != nil || got[0].Message != short {
			t.Errorf("a message of exactly 500 runes was changed: %d runes, err = %v", utf8.RuneCountInString(got[0].Message), err)
		}
	})

	t.Run("an unknown status becomes an error that names it", func(t *testing.T) {
		exe := script(t, `printf '{"checks":[{"status":"fatal","message":"boom","fix":"f"},{"status":"","message":"empty"}]}'`)
		got, err := RunDoctor(exe, baseEnv, 2*time.Second)
		if err != nil || len(got) != 2 {
			t.Fatalf("checks = %+v, err = %v", got, err)
		}
		if got[0].Status != "error" || got[0].Message != "invalid status fatal: boom" || got[0].Fix != "f" {
			t.Errorf("check 1 = %+v", got[0])
		}
		if got[1].Status != "error" || got[1].Message != "invalid status : empty" {
			t.Errorf("check 2 = %+v", got[1])
		}
	})

	t.Run("terminal control bytes are removed", func(t *testing.T) {
		exe := script(t, `printf '{"checks":[{"status":"warn\\u001b[31m","message":"a\\u001b[31mred\\u0007","fix":"x\\u001b]0;t\\u0007y"}]}'`)
		got, err := RunDoctor(exe, baseEnv, 2*time.Second)
		if err != nil || len(got) != 1 {
			t.Fatalf("checks = %+v, err = %v", got, err)
		}
		for _, s := range []string{got[0].Status, got[0].Message, got[0].Fix} {
			if strings.ContainsAny(s, "\x1b\x07") {
				t.Errorf("%q still carries a control byte", s)
			}
		}
	})
}
