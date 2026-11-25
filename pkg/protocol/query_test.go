package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestRepoListWire pins the repo.list answer's JSON keys: they are a protocol-1
// shape and never change, and there is no remote among them (T-04-07).
func TestRepoListWire(t *testing.T) {
	b, err := json.Marshal(RepoListResponse{
		Profiles: []RepoListEntry{{Alias: "p72", Dir: "prod-7.2", Project: "prod", Version: "7.2", Path: "/h/work/prod-7.2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"profiles":[{"alias":"p72","dir":"prod-7.2","project":"prod","version":"7.2","path":"/h/work/prod-7.2"}],"truncated":false}`
	if string(b) != want {
		t.Errorf("wire = %s, want %s", b, want)
	}
	if strings.Contains(string(b), "remote") {
		t.Errorf("wire %s carries a remote", b)
	}
	// An empty list is [], never null: a consumer ranges over it.
	e, _ := json.Marshal(RepoListResponse{Profiles: []RepoListEntry{}})
	if string(e) != `{"profiles":[],"truncated":false}` {
		t.Errorf("empty wire = %s", e)
	}
}
