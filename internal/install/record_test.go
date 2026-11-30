package install

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRecordRoundTrip (D-18): what UpdateRecord writes LoadRecord reads back
// equal; the file is 0600 and starts with the do-not-edit comment.
func TestRecordRoundTrip(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	at := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	core := Component{
		Version: "1.2.0", Path: "/home/u/.local/bin/my-workspace", SHA256: shaA,
		Source: SourceSelf, InstalledAt: at, Protocol: 1, OS: "linux", Arch: "amd64",
	}
	addons := map[string]Component{
		"repo": {Version: "1.2.0", Path: "/home/u/.local/lib/my-workspace/addons/my-workspace-repo",
			SHA256: shaB, Source: SourceEmbedded, InstalledAt: at, Protocol: 1},
		"rbt": {Version: "1.2.0-rc.1", Path: "/home/u/.local/lib/my-workspace/addons/my-workspace-rbt",
			SHA256: shaA, Source: "https://h.example/r/{version}", InstalledAt: at.Add(time.Hour), Protocol: 1},
	}
	if err := UpdateRecord(state, func(r *Record) error {
		c := core
		r.Core = &c
		r.Addons = map[string]Component{}
		for k, v := range addons {
			r.Addons[k] = v
		}
		return nil
	}); err != nil {
		t.Fatalf("UpdateRecord: %v", err)
	}
	got, err := LoadRecord(state)
	if err != nil {
		t.Fatalf("LoadRecord: %v", err)
	}
	want := Record{Schema: 1, Core: &core, Addons: addons}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LoadRecord = %+v\nwant %+v", got, want)
	}
	if RecordPath(state) != filepath.Join(state, "installed.yaml") {
		t.Errorf("RecordPath = %q", RecordPath(state))
	}
	fi, err := os.Stat(RecordPath(state))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %v, want 0600", fi.Mode().Perm())
	}
	body, _ := os.ReadFile(RecordPath(state))
	first, _, _ := strings.Cut(string(body), "\n")
	if !strings.HasPrefix(first, "#") || !strings.Contains(first, "do not edit") {
		t.Errorf("first line = %q, want the do-not-edit comment", first)
	}
	if !strings.Contains(string(body), "schema: 1\n") {
		t.Errorf("record has no schema key:\n%s", body)
	}
}

// TestRecordMissing: no record yet is normal (a hand install) and reads as an
// empty schema-1 record.
func TestRecordMissing(t *testing.T) {
	got, err := LoadRecord(t.TempDir())
	if err != nil {
		t.Fatalf("LoadRecord(empty dir): %v", err)
	}
	if !reflect.DeepEqual(got, Record{Schema: 1}) {
		t.Errorf("LoadRecord(empty dir) = %+v, want Record{Schema: 1}", got)
	}
	got, err = LoadRecord(filepath.Join(t.TempDir(), "absent"))
	if err != nil || !reflect.DeepEqual(got, Record{Schema: 1}) {
		t.Errorf("LoadRecord(absent dir) = %+v, %v", got, err)
	}
}

// TestRecordNewerSchema (D-19): a newer schema is refused by both LoadRecord
// and UpdateRecord, and UpdateRecord leaves the file alone.
func TestRecordNewerSchema(t *testing.T) {
	state := t.TempDir()
	body := "schema: 2\ncore:\n  version: 9.0.0\n"
	if err := os.WriteFile(RecordPath(state), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadRecord(state)
	if err == nil || !strings.Contains(err.Error(), "installed.yaml") || !strings.Contains(err.Error(), "newer") {
		t.Errorf("LoadRecord(schema 2) err = %v, want one naming installed.yaml and newer", err)
	}
	called := false
	err = UpdateRecord(state, func(*Record) error { called = true; return nil })
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("UpdateRecord(schema 2) err = %v, want a refusal", err)
	}
	if called {
		t.Error("UpdateRecord ran fn on a newer record")
	}
	if got, _ := os.ReadFile(RecordPath(state)); string(got) != body {
		t.Errorf("record overwritten: %q", got)
	}
}

// TestRecordMalformed: broken YAML (or no schema) is an error naming the file,
// and UpdateRecord does not overwrite it.
func TestRecordMalformed(t *testing.T) {
	for name, body := range map[string]string{
		"broken yaml": "schema: [1\ncore: {\n",
		"no schema":   "core:\n  version: 1.0.0\n",
		"wrong type":  "schema: 1\naddons: [a, b]\n",
	} {
		t.Run(name, func(t *testing.T) {
			state := t.TempDir()
			if err := os.WriteFile(RecordPath(state), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadRecord(state)
			if err == nil || !strings.Contains(err.Error(), RecordPath(state)) {
				t.Errorf("LoadRecord err = %v, want one naming %s", err, RecordPath(state))
			}
			err = UpdateRecord(state, func(r *Record) error {
				r.Addons = map[string]Component{"x": {Version: "1"}}
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), RecordPath(state)) {
				t.Errorf("UpdateRecord err = %v, want one naming %s", err, RecordPath(state))
			}
			if got, _ := os.ReadFile(RecordPath(state)); string(got) != body {
				t.Errorf("record overwritten: %q", got)
			}
		})
	}
}

// TestCleanSource (T-04.2-07): a recorded or printed source never carries
// credentials; paths get dir: or file: and are absolute.
func TestCleanSource(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ in, want string }{
		{"https://u:p@h.example/r/{version}?token=x#f", "https://h.example/r/{version}"},
		{"https://h.example/r/v{version}", "https://h.example/r/v{version}"},
		{"https://token@h.example:8443/a%20b/c", "https://h.example:8443/a%20b/c"},
		{"http://127.0.0.1:8080/rel?x=1", "http://127.0.0.1:8080/rel"},
		{"HTTPS://h.example/x#frag", "https://h.example/x"},
		{"https://h.example", "https://h.example"},
		{"/srv/rel", "dir:/srv/rel"},
		{"/srv/rel/", "dir:/srv/rel"},
		{"/srv/rel.tar.gz", "file:/srv/rel.tar.gz"},
		{"/srv/rel.tgz", "file:/srv/rel.tgz"},
		{"rel/dir", "dir:" + filepath.Join(wd, "rel/dir")},
		{"self", "self"},
		{"embedded", "embedded"},
		{"dir:/srv/rel", "dir:/srv/rel"},
		{"file:/srv/rel.tar.gz", "file:/srv/rel.tar.gz"},
	}
	for _, c := range cases {
		if got := CleanSource(c.in); got != c.want {
			t.Errorf("CleanSource(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// A URL that does not parse never comes back with its secret.
	for _, in := range []string{"https://u:s3cret#x@h.example/r", "https://u:s3cret@h.example:bad/r"} {
		if got := CleanSource(in); strings.Contains(got, "s3cret") {
			t.Errorf("CleanSource(%q) = %q, leaks the password", in, got)
		}
	}
}

// TestUpdateRecordConcurrent: concurrent UpdateRecord calls each adding one
// add-on all land (the UpdateFile lock serialises the read-modify-write).
func TestUpdateRecordConcurrent(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	const n = 16
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("a%02d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- UpdateRecord(state, func(r *Record) error {
				if r.Addons == nil {
					r.Addons = map[string]Component{}
				}
				r.Addons[name] = Component{Version: "1.0.0", Path: "/x/my-workspace-" + name, Source: SourceEmbedded}
				return nil
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("UpdateRecord: %v", err)
		}
	}
	rec, err := LoadRecord(state)
	if err != nil {
		t.Fatalf("LoadRecord: %v", err)
	}
	var names []string
	for k := range rec.Addons {
		names = append(names, k)
	}
	sort.Strings(names)
	if len(names) != n {
		t.Fatalf("record lists %d add-ons, want %d: %v", len(names), n, names)
	}
	for i, k := range names {
		if want := fmt.Sprintf("a%02d", i+1); k != want {
			t.Errorf("add-on %d = %q, want %q", i, k, want)
		}
	}
}
