package portable

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/bundle"
)

// pendingSecretBundle writes a bundle with a payload file holding a secret, for the
// add-ons named.
func pendingSecretBundle(t *testing.T, secret string, addons ...string) string {
	t.Helper()
	entries := []bundle.Entry{{Path: "core/config.yaml", Data: []byte("schema: 1\n")}}
	m := bundle.Manifest{Created: importNow, Source: bundle.Source{User: "alice", Host: "old", Home: "/home/alice"}}
	for _, a := range addons {
		entries = append(entries, bundle.Entry{Path: "addons/" + a + "/data.txt", Data: []byte("token=" + secret)})
		m.Addons = append(m.Addons, bundle.Addon{Name: a, Version: "0.0.1", PayloadSchema: 1, Files: []string{"data.txt"}})
	}
	var buf bytes.Buffer
	if err := bundle.Write(&buf, importPassword, m, entries); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "ws.mwbundle")
	if err := os.WriteFile(f, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func entryFor(addon string) PendingEntry {
	return PendingEntry{Addon: addon, Created: importNow, Source: "alice@old", Reason: "not installed"}
}

// TestPending pins the pending store (D-17, T-03-43): one entry and one copy per
// add-on and bundle however often the data is kept, the copy private and
// encrypted, the index free of anything from the payload, and a damaged index
// refused instead of followed.
func TestPending(t *testing.T) {
	const secret = "s3cr3t-payload-value"

	t.Run("keeping twice leaves one entry and one private copy", func(t *testing.T) {
		state := t.TempDir()
		path := pendingSecretBundle(t, secret, "notes")
		for range 2 {
			if err := AddPending(state, path, entryFor("notes")); err != nil {
				t.Fatal(err)
			}
		}
		list, err := ListPending(state)
		if err != nil || len(list) != 1 {
			t.Fatalf("ListPending = %+v, %v; want one entry", list, err)
		}
		e := list[0]
		if e.Addon != "notes" || e.Source != "alice@old" || e.Reason != "not installed" || !e.Created.Equal(importNow) {
			t.Errorf("entry = %+v", e)
		}
		dir := PendingDir(state)
		var copies []string
		for _, n := range names(t, dir) {
			if strings.HasSuffix(n, bundle.Ext) {
				copies = append(copies, n)
			}
		}
		if len(copies) != 1 || copies[0] != e.Bundle {
			t.Fatalf("copies = %v, want only %s", copies, e.Bundle)
		}
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Errorf("pending dir mode = %v, want 0700", fi.Mode().Perm())
		}
		for _, n := range []string{e.Bundle, pendingIndexName} {
			if fi, _ := os.Stat(filepath.Join(dir, n)); fi.Mode().Perm() != 0o600 {
				t.Errorf("%s mode = %v, want 0600", n, fi.Mode().Perm())
			}
		}
		orig, _ := os.ReadFile(path)
		kept, _ := os.ReadFile(filepath.Join(dir, e.Bundle))
		if !bytes.Equal(orig, kept) {
			t.Errorf("the kept copy is not the original encrypted bundle")
		}
	})

	t.Run("the index and the copy hold no payload value", func(t *testing.T) {
		state := t.TempDir()
		path := pendingSecretBundle(t, secret, "notes", "other")
		if err := AddPending(state, path, entryFor("notes")); err != nil {
			t.Fatal(err)
		}
		if err := AddPending(state, path, entryFor("other")); err != nil {
			t.Fatal(err)
		}
		list, _ := ListPending(state)
		if len(list) != 2 || list[0].Bundle != list[1].Bundle {
			t.Fatalf("entries = %+v, want two entries naming one bundle", list)
		}
		_ = filepath.WalkDir(PendingDir(state), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, _ := os.ReadFile(p)
			if bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte("token=")) {
				t.Errorf("%s holds the payload in the clear", p)
			}
			return nil
		})
		var idx struct {
			Version int `json:"version"`
			Entries []map[string]any
		}
		raw, _ := os.ReadFile(PendingIndexPath(state))
		if err := json.Unmarshal(raw, &idx); err != nil || idx.Version != 1 {
			t.Fatalf("index = %s (%v)", raw, err)
		}
		if !strings.Contains(string(raw), `"addon": "notes"`) {
			t.Errorf("index lacks the two-space `\"addon\": \"notes\"` key: %s", raw)
		}
		for _, e := range idx.Entries {
			if len(e) != 5 {
				t.Errorf("entry has keys %v, want addon, bundle, created, source, reason", e)
			}
		}
	})

	t.Run("a missing folder is no entries", func(t *testing.T) {
		list, err := ListPending(filepath.Join(t.TempDir(), "absent"))
		if err != nil || len(list) != 0 {
			t.Fatalf("ListPending = %v, %v; want none", list, err)
		}
	})

	t.Run("an index that names a path outside the folder is refused", func(t *testing.T) {
		state := t.TempDir()
		if err := os.MkdirAll(PendingDir(state), 0o700); err != nil {
			t.Fatal(err)
		}
		bad := `{"version":1,"entries":[{"addon":"notes","bundle":"../../etc/passwd","created":"2026-11-22T10:00:00Z","source":"a@b","reason":"x"}]}`
		if err := os.WriteFile(PendingIndexPath(state), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ListPending(state); err == nil || !strings.Contains(err.Error(), "entry 1 is not valid") {
			t.Fatalf("ListPending err = %v, want entry 1 refused", err)
		}
	})
}

// resumeOpts is a Resume of h's home with a runner that records which add-ons ran.
func resumeOpts(t *testing.T, h *importHome, ran *[]string) ImportOptions {
	return ImportOptions{
		Password: importPassword, Getenv: h.getenv, Stderr: &bytes.Buffer{}, Now: func() time.Time { return importNow },
		Run: fakeRun(t, h, nil, map[string]string{
			"a": `{"schema":1,"changes":[{"action":"add","kind":"x","subject":"a1"}]}`,
			"b": `{"schema":1,"changes":[{"action":"add","kind":"x","subject":"b1"}]}`,
		}, ran),
	}
}

// TestPendingResume: an import that could not take an add-on's data keeps it;
// resume applies the add-ons that are ready, lists the others as still pending,
// removes an applied entry, and removes the kept bundle only once no entry needs
// it.
func TestPendingResume(t *testing.T) {
	h := newImportHome(t)
	cfg := "schema: 1\naddons:\n  a:\n    enabled: true\n  b:\n    enabled: true\n"
	path := goodBundle(t, cfg, "a", "b")

	// Neither is installed: both are kept.
	var stderr bytes.Buffer
	var ran []string
	if _, err := Import(ImportOptions{
		Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &stderr, Now: func() time.Time { return importNow },
		Run: fakeRun(t, h, nil, nil, &ran),
	}); err != nil {
		t.Fatalf("Import: %v\n%s", err, stderr.String())
	}
	if len(ran) != 0 || !strings.Contains(stderr.String(), "add-on a is not installed; its data is kept for later: install it, then run my-workspace import --resume") {
		t.Fatalf("import ran %v and said:\n%s", ran, stderr.String())
	}
	state := h.path(".local/state/my-workspace")
	list, err := ListPending(state)
	if err != nil || len(list) != 2 {
		t.Fatalf("pending = %+v, %v; want a and b", list, err)
	}
	bundleFile := filepath.Join(PendingDir(state), list[0].Bundle)

	// Only a is installed now: it is applied, b stays, the copy stays for b.
	h.install(t, "a")
	opts := resumeOpts(t, h, &ran)
	var out bytes.Buffer
	opts.Stderr = &out
	sum, err := Resume(opts)
	if err != nil || sum.Failed != 0 || sum.Failures != 0 {
		t.Fatalf("Resume = %+v, %v\n%s", sum, err, out.String())
	}
	if strings.Join(ran, ",") != "a" {
		t.Errorf("ran %v, want only a", ran)
	}
	for _, want := range []string{"import --resume: a: 1 added", "import --resume: still pending: b (not installed)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
	if list, _ = ListPending(state); len(list) != 1 || list[0].Addon != "b" {
		t.Errorf("pending after the first resume = %+v, want only b", list)
	}
	if !h.exists(".local/state/my-workspace/pending/" + filepath.Base(bundleFile)) {
		t.Errorf("the kept bundle was removed while b still needs it")
	}

	// A dry run applies nothing and removes nothing.
	ran = nil
	h.install(t, "b")
	dry := resumeOpts(t, h, &ran)
	dry.DryRun = true
	if _, err := Resume(dry); err != nil {
		t.Fatal(err)
	}
	if list, _ = ListPending(state); len(list) != 1 {
		t.Errorf("a dry run changed the pending list: %+v", list)
	}

	// b is installed: applied, and the last entry takes the copy with it.
	ran = nil
	out.Reset()
	opts = resumeOpts(t, h, &ran)
	opts.Stderr = &out
	if _, err := Resume(opts); err != nil {
		t.Fatalf("Resume: %v\n%s", err, out.String())
	}
	if strings.Join(ran, ",") != "b" {
		t.Errorf("ran %v, want only b", ran)
	}
	if list, _ = ListPending(state); len(list) != 0 {
		t.Errorf("pending = %+v, want none", list)
	}
	if h.exists(".local/state/my-workspace/pending/" + filepath.Base(bundleFile)) {
		t.Errorf("the kept bundle is still there after its last entry was applied")
	}

	// Nothing pending: no password needed, and it says so.
	out.Reset()
	opts = resumeOpts(t, h, &ran)
	opts.Password, opts.Stderr = "", &out
	if _, err := Resume(opts); err != nil || !strings.Contains(out.String(), "import --resume: nothing pending") {
		t.Fatalf("Resume with nothing pending: %v\n%s", err, out.String())
	}
}

// TestPendingResumeWrongPassword: a wrong password is reported, the entries stay
// and the run exits with a failure instead of dropping anything.
func TestPendingResumeWrongPassword(t *testing.T) {
	h := newImportHome(t)
	path := goodBundle(t, "schema: 1\naddons:\n  a:\n    enabled: true\n", "a")
	if _, err := Import(ImportOptions{
		Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &bytes.Buffer{}, Now: func() time.Time { return importNow },
		Run: func(*exec.Cmd, func()) (int, error) { return 0, nil },
	}); err != nil {
		t.Fatal(err)
	}
	h.install(t, "a")
	var ran []string
	opts := resumeOpts(t, h, &ran)
	opts.Password = "not the password"
	var out bytes.Buffer
	opts.Stderr = &out
	sum, err := Resume(opts)
	if err != nil || sum.Failures == 0 || len(ran) != 0 {
		t.Fatalf("Resume = %+v, %v, ran %v\n%s", sum, err, ran, out.String())
	}
	if !strings.Contains(out.String(), "wrong password") || !strings.Contains(out.String(), "still pending: a") {
		t.Errorf("report:\n%s", out.String())
	}
	if list, _ := ListPending(h.path(".local/state/my-workspace")); len(list) != 1 {
		t.Errorf("pending = %+v, want the entry kept", list)
	}
}
