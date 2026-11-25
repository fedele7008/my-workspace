//go:build unix

package addon

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

var renamedReq = protocol.EventRequest{Schema: 1, Event: protocol.EventRepoRenamed, Data: []byte(`{"old":"p72","new":"p72b"}`)}

// TestRunEvent: the request reaches the handler on stdin with the verb and the
// event as arguments, and every way the call can go wrong ends in one error that
// names the rule and never repeats what the add-on printed.
func TestRunEvent(t *testing.T) {
	t.Run("the request is on stdin and the answer is decoded", func(t *testing.T) {
		exe := script(t, `[ "$1" = __event ] && [ "$2" = repo.renamed ] || exit 9
cat >/dev/null
printf '{"ok":true,"warnings":["one"]}\n'`)
		ans, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err != nil || !ans.OK || len(ans.Warnings) != 1 || ans.Warnings[0] != "one" {
			t.Fatalf("ans = %+v, err = %v", ans, err)
		}
	})

	t.Run("the handler gets the exact request JSON", func(t *testing.T) {
		exe := script(t, `read line; printf '{"ok":false,"message":%s}\n' "$(printf '%s' "$line" | sed 's/\\/\\\\/g; s/"/\\"/g; s/^/"/; s/$/"/')"`)
		ans, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err != nil || ans.OK {
			t.Fatalf("ans = %+v, err = %v", ans, err)
		}
		want := `{"schema":1,"event":"repo.renamed","data":{"old":"p72","new":"p72b"}}`
		if ans.Message != want {
			t.Errorf("handler read %q, want %q", ans.Message, want)
		}
	})

	t.Run("a handler that sleeps is killed at the timeout", func(t *testing.T) {
		exe := script(t, "sleep 5")
		start := time.Now()
		_, err := RunEvent(exe, baseEnv, renamedReq, 300*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "timed out after") {
			t.Fatalf("err = %v, want a timeout", err)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("RunEvent returned after %s, want about the 300ms timeout", d)
		}
	})

	t.Run("70 KiB of output is larger than 64 KiB", func(t *testing.T) {
		exe := script(t, `head -c 71680 /dev/zero | tr '\0' 'a'`)
		_, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err == nil || err.Error() != "answer larger than 64 KiB" {
			t.Fatalf("err = %v, want `answer larger than 64 KiB`", err)
		}
	})

	t.Run("two JSON values are not an answer", func(t *testing.T) {
		exe := script(t, `printf '{"ok":true}\n{"ok":true}\n'`)
		_, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err == nil || err.Error() != "answer is not JSON" {
			t.Fatalf("err = %v, want `answer is not JSON`", err)
		}
	})

	t.Run("text and silence are not an answer", func(t *testing.T) {
		for name, body := range map[string]string{"text": `echo hello`, "silence": `:`} {
			exe := script(t, body)
			if _, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second); err == nil || err.Error() != "answer is not JSON" {
				t.Errorf("%s: err = %v, want `answer is not JSON`", name, err)
			}
		}
	})

	t.Run("a failing exit status names the status and nothing else", func(t *testing.T) {
		exe := script(t, `echo SECRET-TEXT; echo SECRET-ERR >&2; exit 3`)
		_, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err == nil || err.Error() != "exit status 3" {
			t.Fatalf("err = %v, want `exit status 3`", err)
		}
	})

	t.Run("control characters are removed from message and warnings", func(t *testing.T) {
		exe := script(t, `printf '{"ok":false,"message":"bad\\u001b[31m red","warnings":["w\\u001b]0;title\\u0007x","line\\nbreak"]}\n'`)
		ans, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range append([]string{ans.Message}, ans.Warnings...) {
			if strings.ContainsAny(s, "\x1b\x07\n") {
				t.Errorf("%q still has a control character", s)
			}
		}
		if ans.Message != "bad[31m red" {
			t.Errorf("message = %q", ans.Message)
		}
	})

	t.Run("30 warnings keep 20", func(t *testing.T) {
		var items []string
		for i := 0; i < 30; i++ {
			items = append(items, fmt.Sprintf(`"w%d"`, i))
		}
		exe := script(t, `printf '{"ok":true,"warnings":[`+strings.Join(items, ",")+`]}\n'`)
		ans, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err != nil || len(ans.Warnings) != protocol.EventMaxWarnings || ans.Warnings[19] != "w19" {
			t.Fatalf("got %d warnings (last %q), err %v", len(ans.Warnings), ans.Warnings[len(ans.Warnings)-1], err)
		}
	})

	t.Run("a message and a warning are cut at 500 runes", func(t *testing.T) {
		long := strings.Repeat("é", 800)
		exe := script(t, `printf '{"ok":false,"message":"`+long+`","warnings":["`+long+`"]}\n'`)
		ans, err := RunEvent(exe, baseEnv, renamedReq, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if n := len([]rune(ans.Message)); n != 500 {
			t.Errorf("message has %d runes, want 500", n)
		}
		if n := len([]rune(ans.Warnings[0])); n != 500 {
			t.Errorf("warning has %d runes, want 500", n)
		}
	})

	t.Run("a request above 4 KiB is refused before anything runs", func(t *testing.T) {
		exe := script(t, `echo ran > "$0.ran"; echo '{"ok":true}'`)
		big := protocol.EventRequest{Schema: 1, Event: protocol.EventRepoRenamed, Data: []byte(`{"old":"` + strings.Repeat("a", 5000) + `"}`)}
		if _, err := RunEvent(exe, baseEnv, big, 2*time.Second); err == nil || !strings.Contains(err.Error(), "larger than 4 KiB") {
			t.Fatalf("err = %v, want it to name the 4 KiB limit", err)
		}
		if _, err := os.Stat(exe + ".ran"); err == nil {
			t.Errorf("the handler ran although the request was refused")
		}
	})
}

// TestParseManifestEvents: events entries are names in the capability charset,
// each listed once; an absent list is the old behaviour.
func TestParseManifestEvents(t *testing.T) {
	manifest := func(events string) string {
		return `{"protocol":1,"name":"rbt","version":"1","commands":[{"id":"go","default_name":"rb"}],"events":` + events + `}`
	}
	for _, tc := range []struct{ name, in, want string }{
		{name: "one event", in: manifest(`["repo.renamed"]`)},
		{name: "two events", in: manifest(`["repo.renamed","repo.moved"]`)},
		{name: "empty list", in: manifest(`[]`)},
		{name: "no dot", in: manifest(`["renamed"]`), want: "events[0]"},
		{name: "uppercase", in: manifest(`["repo.Renamed"]`), want: "events[0]"},
		{name: "empty string", in: manifest(`[""]`), want: "events[0]"},
		{name: "space", in: manifest(`["repo.re named"]`), want: "events[0]"},
		{name: "second entry bad", in: manifest(`["repo.renamed","x"]`), want: "events[1]"},
		{name: "duplicate", in: manifest(`["repo.renamed","repo.renamed"]`), want: "events[1]"},
	} {
		m, err := ParseManifest([]byte(tc.in), "rbt")
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: err = %v, want valid", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: err = %v, want it to name %s", tc.name, err, tc.want)
		case tc.want == "" && tc.name == "two events" && len(m.Events) != 2:
			t.Errorf("%s: Events = %v", tc.name, m.Events)
		}
	}
	if m, err := ParseManifest([]byte(okManifest), "example"); err != nil || len(m.Events) != 0 {
		t.Errorf("no events: %v, %v", m.Events, err)
	}
}
