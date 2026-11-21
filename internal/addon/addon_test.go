package addon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "my-workspace-x")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

var baseEnv = []string{"PATH=/usr/bin:/bin"}

func TestHandshakeOK(t *testing.T) {
	exe := script(t, `printf '%s\n' '{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}]}'`)
	m, err := Handshake(exe, baseEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "x" || len(m.Commands) != 1 || m.Commands[0].DefaultName != "xa" {
		t.Fatalf("manifest = %+v", m)
	}
}

func TestHandshakeFailures(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"exit-code", `exit 3`, "exit status 3"},
		{"not-json", `echo hello`, "not valid JSON"},
		{"bad-protocol", `echo '{"protocol":2,"name":"x"}'`, "protocol 2 not supported"},
		{"oversize", `yes aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`, "larger than 64 KiB"},
		{"timeout", `sleep 5`, "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			_, err := Handshake(script(t, tc.body), baseEnv, 300*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if d := time.Since(start); d > 3*time.Second {
				t.Fatalf("handshake took %s; the deadline did not bound it", d)
			}
		})
	}
}

func TestHandshakeStdinIsEmpty(t *testing.T) {
	// An add-on that reads stdin must see EOF at once, never block on the
	// core's terminal.
	exe := script(t, `cat >/dev/null; printf '%s\n' '{"protocol":1,"name":"x","version":"1","commands":[{"id":"a","default_name":"xa"}]}'`)
	if _, err := Handshake(exe, baseEnv, 2*time.Second); err != nil {
		t.Fatal(err)
	}
}
