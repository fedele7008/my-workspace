//go:build unix

package addon

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"my-workspace/pkg/protocol"
)

// TestRunValidate (D-16, T-03.2-41, T-03.2-42): the __validate answer of an
// add-on is untrusted text for the user's terminal. Every failure is one error
// that names its cause, and a hostile answer is bounded and cleaned.
func TestRunValidate(t *testing.T) {
	req := protocol.ValidateRequest{Schema: 1, File: "profiles", Path: "/c/repo.yaml"}

	t.Run("the request goes in on stdin and the answer comes back", func(t *testing.T) {
		exe := script(t, `[ "$1" = __validate ] || exit 9`+"\n"+
			`grep -q '"file":"profiles"' || exit 8`+"\n"+
			`printf '%s\n' '{"ok":false,"problems":[{"line":4,"message":"bad key"}]}'`)
		got, err := RunValidate(exe, baseEnv, req, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if got.OK || len(got.Problems) != 1 || got.Problems[0] != (protocol.ValidateProblem{Line: 4, Message: "bad key"}) {
			t.Fatalf("answer = %+v", got)
		}
	})

	t.Run("ok without problems", func(t *testing.T) {
		exe := script(t, `printf '{"ok":true}'`)
		got, err := RunValidate(exe, baseEnv, req, 2*time.Second)
		if err != nil || !got.OK || len(got.Problems) != 0 {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
	})

	failures := []struct{ name, body, want string }{
		{"hang", `sleep 30`, "timed out after"},
		{"exit status", `exit 3`, "exit status 3"},
		{"not json", `echo "not json"`, "answer is not JSON"},
		{"two values", `printf '{"ok":true} {"ok":true}'`, "answer is not one JSON value"},
		{"too large", `head -c 71680 /dev/zero | tr '\0' 'a'`, "answer larger than 64 KiB"},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			exe := script(t, tc.body)
			start := time.Now()
			got, err := RunValidate(exe, baseEnv, req, 300*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), tc.want) || got.OK || got.Problems != nil {
				t.Fatalf("answer = %+v, err = %v, want an error containing %q", got, err, tc.want)
			}
			if time.Since(start) > 5*time.Second {
				t.Errorf("the call took %s", time.Since(start))
			}
		})
	}

	t.Run("the failure never repeats add-on text", func(t *testing.T) {
		exe := script(t, `echo "SECRET-TEXT" >&2; echo "SECRET-TEXT"; exit 4`)
		_, err := RunValidate(exe, baseEnv, req, 2*time.Second)
		if err == nil || strings.Contains(err.Error(), "SECRET-TEXT") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("80 problems keep 50", func(t *testing.T) {
		exe := script(t, `i=0; printf '{"ok":false,"problems":['; while [ $i -lt 80 ]; do [ $i -gt 0 ] && printf ','; printf '{"line":%d,"message":"p%d"}' $i $i; i=$((i+1)); done; printf ']}'`)
		got, err := RunValidate(exe, baseEnv, req, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Problems) != protocol.ValidateMaxProblems {
			t.Fatalf("len = %d, want %d", len(got.Problems), protocol.ValidateMaxProblems)
		}
		if got.Problems[49].Message != "p49" {
			t.Errorf("the first 50 must be kept in order, problem 50 = %+v", got.Problems[49])
		}
	})

	t.Run("a long message is cut at 500 runes", func(t *testing.T) {
		long := strings.Repeat("é", 600)
		exe := script(t, `printf '{"ok":false,"problems":[{"line":1,"message":"`+long+`"}]}'`)
		got, err := RunValidate(exe, baseEnv, req, 2*time.Second)
		if err != nil || len(got.Problems) != 1 {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
		if want := strings.Repeat("é", 500) + "…"; got.Problems[0].Message != want {
			t.Errorf("message has %d runes, want 500 plus an ellipsis", utf8.RuneCountInString(got.Problems[0].Message))
		}
	})

	t.Run("escape bytes are removed and a negative line becomes 0", func(t *testing.T) {
		exe := script(t, `printf '{"ok":false,"problems":[{"line":-5,"message":"a\\u001b[31mred\\u0007 x\\u001b]0;t\\u0007y"}]}'`)
		got, err := RunValidate(exe, baseEnv, req, 2*time.Second)
		if err != nil || len(got.Problems) != 1 {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
		if strings.ContainsAny(got.Problems[0].Message, "\x1b\x07") {
			t.Errorf("message %q still carries a control byte", got.Problems[0].Message)
		}
		if got.Problems[0].Line != 0 {
			t.Errorf("line = %d, want 0", got.Problems[0].Line)
		}
	})
}
