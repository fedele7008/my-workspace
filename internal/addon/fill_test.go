//go:build unix

package addon

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"my-workspace/pkg/protocol"
)

// TestRunFill (D-32, T-04.4-19): the __fill call carries one request on stdin
// and decodes one answer; every failure is one error naming its cause, and the
// problems an add-on returns are bounded and cleaned for the terminal.
func TestRunFill(t *testing.T) {
	req := protocol.FillRequest{Schema: 1, File: "profiles", Path: "/c/repo.yaml"}

	t.Run("the request goes in on stdin and the answer comes back", func(t *testing.T) {
		exe := script(t, `[ "$1" = __fill ] || exit 9`+"\n"+
			`req=$(cat)`+"\n"+
			`printf '%s' "$req" | grep -q '"schema":1' || exit 7`+"\n"+
			`printf '%s' "$req" | grep -q '"file":"profiles"' || exit 8`+"\n"+
			`printf '%s' "$req" | grep -q '"path":"/c/repo.yaml"' || exit 6`+"\n"+
			`printf '%s\n' '{"changed":true}'`)
		got, err := RunFill(exe, baseEnv, req, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Changed || len(got.Problems) != 0 {
			t.Fatalf("answer = %+v", got)
		}
	})

	t.Run("unchanged", func(t *testing.T) {
		exe := script(t, `printf '{"changed":false}'`)
		got, err := RunFill(exe, baseEnv, req, 2*time.Second)
		if err != nil || got.Changed {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
	})

	failures := []struct{ name, body, want string }{
		{"hang", `sleep 30`, "timed out after"},
		{"exit status", `exit 3`, "exit status 3"},
		{"not json", `echo "not json"`, "answer is not JSON"},
		{"two values", `printf '{"changed":true} {"changed":true}'`, "answer is not one JSON value"},
		{"too large", `head -c 71680 /dev/zero | tr '\0' 'a'`, "answer larger than 64 KiB"},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			exe := script(t, tc.body)
			start := time.Now()
			got, err := RunFill(exe, baseEnv, req, 300*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), tc.want) || got.Changed || got.Problems != nil {
				t.Fatalf("answer = %+v, err = %v, want an error containing %q", got, err, tc.want)
			}
			if time.Since(start) > 5*time.Second {
				t.Errorf("the call took %s", time.Since(start))
			}
		})
	}

	t.Run("the failure never repeats add-on text", func(t *testing.T) {
		exe := script(t, `echo "SECRET-TEXT" >&2; echo "SECRET-TEXT"; exit 4`)
		_, err := RunFill(exe, baseEnv, req, 2*time.Second)
		if err == nil || strings.Contains(err.Error(), "SECRET-TEXT") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("problems are capped and cleaned", func(t *testing.T) {
		exe := script(t, `i=0; printf '%s' '{"changed":false,"problems":["\u001b[31mred\u0007", "`+strings.Repeat("x", 900)+`"'; while [ $i -lt 80 ]; do printf ',"p%d"' $i; i=$((i+1)); done; printf ']}'`)
		got, err := RunFill(exe, baseEnv, req, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Problems) != protocol.ValidateMaxProblems {
			t.Fatalf("len = %d, want %d", len(got.Problems), protocol.ValidateMaxProblems)
		}
		if strings.ContainsAny(got.Problems[0], "\x1b\x07") || !strings.Contains(got.Problems[0], "red") {
			t.Errorf("problem 0 not cleaned: %q", got.Problems[0])
		}
		// Cut at 500 runes plus the ellipsis that marks the cut, like __validate.
		if n := utf8.RuneCountInString(got.Problems[1]); n != 501 || !strings.HasSuffix(got.Problems[1], "…") {
			t.Errorf("problem 1 has %d runes, want 500 and an ellipsis", n)
		}
	})
}
