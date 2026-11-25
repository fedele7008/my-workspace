package rbtaddon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// fakeCore is a stand-in `my-workspace` whose `query` answers with body on stdout
// and exits with code.
func fakeCore(t *testing.T, code int, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "my-workspace")
	script := fmt.Sprintf("#!/bin/sh\ncat >/dev/null\nprintf '%%s' '%s'\nexit %d\n", body, code)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestCurrentRepo: the repo is whatever the core's repo.resolve says; any failure
// is a note and never an error (RBT-06 context, D-25).
func TestCurrentRepo(t *testing.T) {
	cases := []struct {
		name     string
		core     func(*testing.T) string
		wantKey  string
		wantNote string
	}{
		{"found: the alias names it", func(t *testing.T) string {
			return fakeCore(t, 0, `{"found":true,"profile":{"alias":"p72","dir":"prod-7.2"}}`)
		}, "p72", ""},
		{"found without an alias: the directory names it", func(t *testing.T) string {
			return fakeCore(t, 0, `{"found":true,"profile":{"dir":"prod-7.2"}}`)
		}, "prod-7.2", ""},
		{"not inside a registered repo: nothing and no note", func(t *testing.T) string {
			return fakeCore(t, 0, `{"found":false}`)
		}, "", ""},
		{"the repo add-on is not enabled", func(t *testing.T) string { return fakeCore(t, 127, ``) }, "", noteRepoOff},
		{"the provider failed", func(t *testing.T) string { return fakeCore(t, 69, ``) }, "", "repo.resolve failed: "},
		{"no core to ask (started by hand)", func(t *testing.T) string { return "" }, "", noteRepoOff},
		{"an answer that is not JSON", func(t *testing.T) string { return fakeCore(t, 0, `nope`) }, "", "repo.resolve failed: "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{Ctx: addonsdk.Context{Core: tc.core(t)}}
			repo, note := a.currentRepo()
			if got := repoKey(repo); got != tc.wantKey {
				t.Errorf("repo key = %q, want %q", got, tc.wantKey)
			}
			if !strings.HasPrefix(note, tc.wantNote) || (tc.wantNote == "" && note != "") {
				t.Errorf("note = %q, want %q", note, tc.wantNote)
			}
		})
	}
	if got := repoKey(nil); got != "" {
		t.Errorf("repoKey(nil) = %q", got)
	}
	if got := repoKey(&protocol.RepoProfile{Alias: "a", Dir: "d"}); got != "a" {
		t.Errorf("repoKey = %q, want the alias", got)
	}
}
