//go:build unix

package addon

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"my-workspace/pkg/protocol"
)

// TestRunComplete (FB-03, D-09, D-10, T-03.2-24..26): the __complete answer of an
// add-on is untrusted text that becomes words in the user's command line. Every
// failure is one error that names its cause, and a hostile answer is bounded and
// cleaned.
func TestRunComplete(t *testing.T) {
	const timeout = 400 * time.Millisecond

	t.Run("the call is __complete <cmd-id> -- words", func(t *testing.T) {
		exe := script(t, `[ "$1" = __complete ] && [ "$2" = jump ] && [ "$3" = -- ] && [ "$4" = "a b" ] && [ "$5" = p ] || exit 9`+"\n"+
			`printf '%s\n' '{"candidates":[{"value":"p72","description":"prod 7.2"}],"no_space":true}'`)
		got, err := RunComplete(exe, baseEnv, "jump", []string{"a b", "p"}, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		want := protocol.CompleteCandidate{Value: "p72", Description: "prod 7.2"}
		if len(got.Candidates) != 1 || got.Candidates[0] != want || !got.NoSpace {
			t.Fatalf("answer = %+v", got)
		}
	})

	t.Run("no candidates is an empty answer", func(t *testing.T) {
		exe := script(t, `printf '{"candidates":[]}'`)
		got, err := RunComplete(exe, baseEnv, "jump", nil, 2*time.Second)
		if err != nil || len(got.Candidates) != 0 {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
	})

	failures := []struct{ name, body, want string }{
		{"hang", `sleep 2`, "timed out after"},
		{"exit status", `exit 3`, "exit status 3"},
		{"not json", `echo "not json"`, "answer is not JSON"},
		{"two values", `printf '{"candidates":[]} {"candidates":[]}'`, "answer is not JSON"},
		{"trailing garbage", `printf '{"candidates":[]} x'`, "answer is not JSON"},
		{"too large", `head -c 307200 /dev/zero | tr '\0' 'a'`, "answer larger than 256 KiB"},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			exe := script(t, tc.body)
			start := time.Now()
			got, err := RunComplete(exe, baseEnv, "jump", nil, timeout)
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(got.Candidates) != 0 {
				t.Fatalf("answer = %+v, err = %v, want an error containing %q", got, err, tc.want)
			}
			// The deadline is the whole bound: a sleeping add-on is killed with its group.
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("the call took %s; the timeout is %s", d, timeout)
			}
		})
	}

	t.Run("the failure never repeats add-on text", func(t *testing.T) {
		exe := script(t, `echo "SECRET-TEXT" >&2; echo "SECRET-TEXT"; exit 4`)
		_, err := RunComplete(exe, baseEnv, "jump", nil, 2*time.Second)
		if err == nil || strings.Contains(err.Error(), "SECRET-TEXT") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("1500 candidates keep 1000", func(t *testing.T) {
		exe := script(t, `i=0; printf '{"candidates":['; while [ $i -lt 1500 ]; do [ $i -gt 0 ] && printf ','; printf '{"value":"c%d"}' $i; i=$((i+1)); done; printf ']}'`)
		got, err := RunComplete(exe, baseEnv, "jump", nil, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Candidates) != protocol.CompleteMaxCandidates {
			t.Fatalf("len = %d, want %d", len(got.Candidates), protocol.CompleteMaxCandidates)
		}
		if got.Candidates[0].Value != "c0" || got.Candidates[999].Value != "c999" {
			t.Errorf("first/last = %q/%q, want the first thousand in order", got.Candidates[0].Value, got.Candidates[999].Value)
		}
	})

	t.Run("a value that could drive the line is dropped", func(t *testing.T) {
		long := strings.Repeat("a", protocol.CompleteMaxField+1)
		fit := strings.Repeat("b", protocol.CompleteMaxField)
		exe := script(t, fmt.Sprintf(`printf '%%s\n' '{"candidates":[`+
			`{"value":"ok1"},`+
			`{"value":"esc\u001b[31mred"},`+
			`{"value":"tab\there"},`+
			`{"value":"line\nbreak"},`+
			`{"value":"cr\rx"},`+
			`{"value":""},`+
			`{"value":"%s"},`+
			`{"value":"%s"},`+
			`{"value":"bell\u0007"},`+
			`{"value":"ok2"}]}'`, long, fit))
		got, err := RunComplete(exe, baseEnv, "jump", nil, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var values []string
		for _, c := range got.Candidates {
			values = append(values, c.Value)
		}
		want := []string{"ok1", fit, "ok2"}
		if strings.Join(values, "|") != strings.Join(want, "|") {
			t.Fatalf("values = %q, want %q", values, want)
		}
	})

	t.Run("a hostile shell-looking value is data and is kept verbatim", func(t *testing.T) {
		// Quoting it is the shell stub's job (printf %q); the core must not mangle it.
		exe := script(t, `printf '%s\n' '{"candidates":[{"value":"$(touch x)"},{"value":"a`+"`b`"+`;c"}]}'`)
		got, err := RunComplete(exe, baseEnv, "jump", nil, 2*time.Second)
		if err != nil || len(got.Candidates) != 2 || got.Candidates[0].Value != "$(touch x)" || got.Candidates[1].Value != "a`b`;c" {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
	})

	t.Run("a description is cleaned, flattened and cut", func(t *testing.T) {
		long := strings.Repeat("d", 300)
		exe := script(t, fmt.Sprintf(`printf '%%s\n' '{"candidates":[`+
			`{"value":"a","description":"x\u001b[31my\tz\nw"},`+
			`{"value":"b","description":"%s"}]}'`, long))
		got, err := RunComplete(exe, baseEnv, "jump", nil, 2*time.Second)
		if err != nil || len(got.Candidates) != 2 {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
		if d := got.Candidates[0].Description; strings.ContainsAny(d, "\x1b\t\n") || !strings.Contains(d, "y z w") {
			t.Errorf("description = %q, want the escape gone and tab and newline turned into spaces", d)
		}
		if d := got.Candidates[1].Description; utf8.RuneCountInString(d) > protocol.CompleteMaxField+1 || !strings.HasSuffix(d, "…") {
			t.Errorf("long description has %d runes, want a cut at %d plus an ellipsis", utf8.RuneCountInString(d), protocol.CompleteMaxField)
		}
	})
}
