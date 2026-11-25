package portable

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"filippo.io/age"

	"my-workspace/internal/bundle"
	"my-workspace/pkg/protocol"
)

const importPassword = "correct-horse-battery"

var importNow = time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)

// importHome is a fresh home with an add-on folder, and the Getenv that points the
// core at it.
type importHome struct {
	dir    string
	getenv func(string) string
}

func newImportHome(t *testing.T) *importHome {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "addons"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"HOME": dir, "PATH": "/usr/bin:/bin", "USER": "bob",
		"MW_ADDON_DIR": filepath.Join(dir, "addons"),
	}
	return &importHome{dir: dir, getenv: func(k string) string { return env[k] }}
}

// install writes an add-on that answers the handshake with an import hook.
func (h *importHome) install(t *testing.T, name string) {
	t.Helper()
	script := "#!/bin/sh\ncase \"$1\" in\n  __manifest)\n    printf '%s\\n' '{\"protocol\":1,\"name\":\"" + name +
		"\",\"version\":\"0.0.1\",\"commands\":[{\"id\":\"x\",\"default_name\":\"" + name + "x\"}],\"lifecycle\":[\"import\"]}'\n    ;;\nesac\n"
	p := filepath.Join(h.dir, "addons", "my-workspace-"+name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (h *importHome) path(rel string) string { return filepath.Join(h.dir, rel) }

func (h *importHome) write(t *testing.T, rel, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.path(rel)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.path(rel), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h *importHome) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(h.path(rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func (h *importHome) exists(rel string) bool {
	_, err := os.Lstat(h.path(rel))
	return err == nil
}

// goodBundle writes a bundle with the given config and one file per named add-on.
func goodBundle(t *testing.T, cfg string, addons ...string) string {
	t.Helper()
	entries := []bundle.Entry{{Path: "core/config.yaml", Data: []byte(cfg)}}
	m := bundle.Manifest{Created: importNow, Source: bundle.Source{User: "alice", Host: "old", Home: "/home/alice"}}
	for _, a := range addons {
		entries = append(entries, bundle.Entry{Path: "addons/" + a + "/data.txt", Data: []byte("data of " + a)})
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

// badSumBundle is a bundle whose manifest lists a wrong sha256 for config.yaml.
func badSumBundle(t *testing.T) string {
	t.Helper()
	cfg := []byte("schema: 1\n")
	m := bundle.Manifest{
		Format: 1, MinReader: 1, ToolVersion: "test", Protocol: 1, Created: importNow,
		Addons: []bundle.Addon{},
		Files:  []bundle.File{{Path: "core/config.yaml", Size: int64(len(cfg)), SHA256: hex.EncodeToString(make([]byte, sha256.Size))}},
	}
	mj, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rec, err := age.NewScryptRecipient(importPassword)
	if err != nil {
		t.Fatal(err)
	}
	rec.SetWorkFactor(bundle.WorkFactor)
	enc, err := age.Encrypt(&buf, rec)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(enc)
	tw := tar.NewWriter(gz)
	for _, e := range []struct {
		name string
		data []byte
	}{{"manifest.json", mj}, {"core/config.yaml", cfg}} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: 0o600, Size: int64(len(e.data)), ModTime: importNow}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []interface{ Close() error }{tw, gz, enc} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	f := filepath.Join(t.TempDir(), "bad.mwbundle")
	if err := os.WriteFile(f, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func exitCode(err error) int {
	var xe *ExitError
	if errors.As(err, &xe) {
		return xe.Code
	}
	return -1
}

// TestImportRefusals (D-06, T-03-10): a wrong password, a bundle whose checksums
// do not match and a missing file all end with exit 1 before anything is written:
// no config.yaml, no backup folder, no add-on call.
func TestImportRefusals(t *testing.T) {
	good := goodBundle(t, "schema: 1\naddons:\n  a:\n    enabled: true\n", "a")
	cases := []struct {
		name, path, password string
		want                 []string
	}{
		{"wrong password", good, "not the password", []string{"wrong password, or not a my-workspace bundle"}},
		{"checksum mismatch", badSumBundle(t), importPassword, []string{"checksum mismatch: core/config.yaml"}},
		{"missing file", filepath.Join(t.TempDir(), "nope.mwbundle"), importPassword, []string{"read "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newImportHome(t)
			h.install(t, "a")
			var stderr bytes.Buffer
			ran := false
			sum, err := Import(ImportOptions{
				Path: tc.path, Password: tc.password, Getenv: h.getenv, Stderr: &stderr, Now: func() time.Time { return importNow },
				Run: func(*exec.Cmd, func()) (int, error) { ran = true; return 0, nil },
			})
			if exitCode(err) != 1 {
				t.Fatalf("Import err = %v, want exit 1", err)
			}
			out := stderr.String() + err.Error()
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
			if ran || sum.Failed != 0 || sum.BackupDir != "" {
				t.Errorf("ran %v, summary %+v: nothing may run", ran, sum)
			}
			for _, rel := range []string{".config/my-workspace/config.yaml", ".local/state/my-workspace/backups"} {
				if h.exists(rel) {
					t.Errorf("%s was created by a refused import", rel)
				}
			}
		})
	}
}

// fakeRun stands in for the terminal-attached runner: it never starts the child.
// It lets the add-on named in results answer with an exit status and, when the
// status is 0, a result written the way an add-on writes it on descriptor 4.
func fakeRun(t *testing.T, h *importHome, status map[string]int, result map[string]string, ran *[]string) Runner {
	return func(child *exec.Cmd, afterStart func()) (int, error) {
		name := strings.TrimPrefix(filepath.Base(child.Path), "my-workspace-")
		*ran = append(*ran, name)
		if body, ok := result[name]; ok {
			if _, err := child.ExtraFiles[1].WriteString(body); err != nil {
				t.Fatal(err)
			}
		}
		if name == "b" { // the add-on that changed a file made a backup
			dir := filepath.Join(h.path(".local/state/my-workspace/backups/20261122T100000Z"), "b")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "old.yaml"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		afterStart()
		return status[name], nil
	}
}

// TestImportReport pins the report every later plan's tests match against: the
// config line, the per-add-on summary, the per-change format, warnings, the
// skipped add-ons with their reason, the failure of one add-on not stopping the
// next, and the backup folder line.
func TestImportReport(t *testing.T) {
	h := newImportHome(t)
	for _, n := range []string{"a", "b", "d"} {
		h.install(t, n)
	}
	path := goodBundle(t, "schema: 1\naddons:\n  a:\n    enabled: true\n  b:\n    enabled: true\n  d:\n    enabled: false\n", "a", "b", "d", "g")
	var stderr bytes.Buffer
	var ran []string
	res := `{"schema":1,"changes":[` +
		`{"action":"add","kind":"profile","subject":"p1"},` +
		`{"action":"add","kind":"profile","subject":"p2","note":"a note"},` +
		`{"action":"same","kind":"profile","subject":"p3"},` +
		`{"action":"keep","kind":"profile","subject":"p4"},` +
		`{"action":"clone","kind":"profile","subject":"p5","note":"from remote"},` +
		`{"action":"skip","kind":"profile","subject":"p6"},` +
		`{"action":"fail","kind":"profile","subject":"p7","note":"boom"}],` +
		`"warnings":["heads up\u001b[31m"]}`
	sum, err := Import(ImportOptions{
		Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &stderr, Now: func() time.Time { return importNow },
		Run: fakeRun(t, h, map[string]int{"a": 1}, map[string]string{"b": res}, &ran),
	})
	if err != nil {
		t.Fatalf("Import: %v\n%s", err, stderr.String())
	}
	out := stderr.String()
	for _, want := range []string{
		"import: config.yaml written from the bundle\n",
		"import: a: failed: exit status 1\n",
		"import: b: 2 added, 1 unchanged, 1 kept, 1 cloned, 1 skipped, 1 failed\n",
		"import: b: p2: added: a note\n",
		"import: b: p4: kept\n",
		"import: b: p5: cloned: from remote\n",
		"import: b: p6: skipped\n",
		"import: b: p7: failed: boom\n",
		"import: b: heads up[31m\n", // the escape character is stripped
		"import: add-on d is disabled in config.yaml; its data is kept for later: enable it in config.yaml, then run my-workspace import --resume\n",
		"import: add-on g is disabled in config.yaml; its data is kept for later: enable it in config.yaml, then run my-workspace import --resume\n",
		"import: backups in ~/.local/state/my-workspace/backups/20261122T100000Z\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"p1:", "p3:", "\x1b"} {
		if strings.Contains(out, not) {
			t.Errorf("report holds %q, which must not be printed:\n%s", not, out)
		}
	}
	if strings.Join(ran, ",") != "a,b" {
		t.Errorf("add-ons run = %v, want a then b (a's failure does not stop b; d and g are skipped)", ran)
	}
	if sum.Failed != 1 || !strings.HasSuffix(sum.BackupDir, "backups/20261122T100000Z") {
		t.Errorf("summary = %+v, want 1 failed and the backup folder", sum)
	}
}

// TestImportInterrupted: a pass-through that was ended by Ctrl-C or SIGTERM stops
// the whole import with that status; the next add-on is not started.
func TestImportInterrupted(t *testing.T) {
	for _, code := range []int{130, 143} {
		h := newImportHome(t)
		h.install(t, "a")
		h.install(t, "b")
		path := goodBundle(t, "schema: 1\naddons:\n  a:\n    enabled: true\n  b:\n    enabled: true\n", "a", "b")
		var stderr bytes.Buffer
		var ran []string
		_, err := Import(ImportOptions{
			Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &stderr, Now: func() time.Time { return importNow },
			Run: fakeRun(t, h, map[string]int{"a": code}, nil, &ran),
		})
		if exitCode(err) != code {
			t.Errorf("status %d: Import err = %v, want exit %d", code, err, code)
		}
		if strings.Join(ran, ",") != "a" {
			t.Errorf("status %d: add-ons run = %v, want only a", code, ran)
		}
		if !strings.Contains(stderr.String(), "import: a: interrupted") {
			t.Errorf("status %d: report lacks the interruption:\n%s", code, stderr.String())
		}
	}
}

// TestImportKeepsExistingConfig (D-13): a config.yaml already on the target wins.
// A key it does not have is added after a backup (its comment stays); a key it
// has with another value stays as the user wrote it and is reported by key path
// only; and the merged file decides which add-ons run.
func TestImportKeepsExistingConfig(t *testing.T) {
	t.Run("absent leaves are added", func(t *testing.T) {
		h := newImportHome(t)
		h.install(t, "a")
		const mine = "# mine\nschema: 1\n"
		h.write(t, ".config/my-workspace/config.yaml", mine)
		path := goodBundle(t, "schema: 1\naddons:\n  a:\n    enabled: true\n", "a")
		var stderr bytes.Buffer
		var ran []string
		if _, err := Import(ImportOptions{
			Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &stderr, Now: func() time.Time { return importNow },
			Run: fakeRun(t, h, nil, map[string]string{"a": `{"schema":1,"changes":[]}`}, &ran),
		}); err != nil {
			t.Fatalf("Import: %v\n%s", err, stderr.String())
		}
		got := h.read(t, ".config/my-workspace/config.yaml")
		if !strings.HasPrefix(got, "# mine\nschema: 1\n") || !strings.Contains(got, "addons:") || !strings.Contains(got, "enabled: true") {
			t.Errorf("config.yaml = %q, want the user's comment and line kept and the add-on added", got)
		}
		if saved := h.read(t, ".local/state/my-workspace/backups/20261122T100000Z/core/config.yaml"); saved != mine {
			t.Errorf("backup of config.yaml = %q, want the old file %q", saved, mine)
		}
		out := stderr.String()
		if !strings.Contains(out, "import: config.yaml: 1 added, 1 unchanged, 0 kept\n") {
			t.Errorf("report lacks the config summary:\n%s", out)
		}
		if strings.Join(ran, ",") != "a" {
			t.Errorf("ran %v, want a (the merged config enables it)", ran)
		}
	})

	t.Run("a different value is kept and named by path", func(t *testing.T) {
		h := newImportHome(t)
		h.install(t, "a")
		const mine = "# mine\nschema: 1\naddons:\n  a:\n    enabled: false\n    settings:\n      token: hunter2\n"
		h.write(t, ".config/my-workspace/config.yaml", mine)
		path := goodBundle(t, "schema: 1\naddons:\n  a:\n    enabled: true\n    settings:\n      token: other-secret\n", "a")
		var stderr bytes.Buffer
		var ran []string
		if _, err := Import(ImportOptions{
			Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &stderr, Now: func() time.Time { return importNow },
			Run: fakeRun(t, h, nil, nil, &ran),
		}); err != nil {
			t.Fatal(err)
		}
		if got := h.read(t, ".config/my-workspace/config.yaml"); got != mine {
			t.Errorf("config.yaml = %q, want it untouched", got)
		}
		out := stderr.String()
		for _, want := range []string{
			"import: config.yaml: 0 added, 1 unchanged, 2 kept\n",
			"import: config.yaml: kept your value of addons.a.enabled\n",
			"import: config.yaml: kept your value of addons.a.settings.token\n",
			"import: add-on a is disabled in config.yaml; its data is kept for later",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("report lacks %q:\n%s", want, out)
			}
		}
		for _, secret := range []string{"hunter2", "other-secret"} {
			if strings.Contains(out, secret) {
				t.Errorf("report names a value (%q), only key paths may be printed:\n%s", secret, out)
			}
		}
		if len(ran) != 0 {
			t.Errorf("ran %v; the target's config does not enable a", ran)
		}
		if strings.Contains(out, "nothing to change") {
			t.Errorf("data was kept for later, which is not `nothing to change`:\n%s", out)
		}
		if h.exists(".local/state/my-workspace/backups") {
			t.Errorf("an import that changed nothing made a backups folder")
		}
	})
}

// TestImportNeverDeletesBackups (D-16): a second import that changes something
// makes its own backups folder next to the first, and the first is left whole.
func TestImportNeverDeletesBackups(t *testing.T) {
	h := newImportHome(t)
	const mine = "# mine\nschema: 1\n"
	h.write(t, ".config/my-workspace/config.yaml", mine)
	run := func(cfg string) {
		t.Helper()
		var stderr bytes.Buffer
		if _, err := Import(ImportOptions{
			Path: goodBundle(t, cfg), Password: importPassword, Getenv: h.getenv, Stderr: &stderr,
			Now: func() time.Time { return importNow }, Run: func(*exec.Cmd, func()) (int, error) { return 0, nil },
		}); err != nil {
			t.Fatalf("Import: %v\n%s", err, stderr.String())
		}
	}
	run("schema: 1\ncore:\n  addon_timeout: 3s\n")
	first := h.read(t, ".local/state/my-workspace/backups/20261122T100000Z/core/config.yaml")
	if first != mine {
		t.Fatalf("first backup = %q, want the original file", first)
	}
	changed := h.read(t, ".config/my-workspace/config.yaml")
	run("schema: 1\ncore:\n  addon_timeout: 3s\n  entry_name: go\n")
	if h.read(t, ".local/state/my-workspace/backups/20261122T100000Z/core/config.yaml") != mine {
		t.Errorf("the first backup was changed or removed by the second import")
	}
	if second := h.read(t, ".local/state/my-workspace/backups/20261122T100000Z-2/core/config.yaml"); second != changed {
		t.Errorf("second backup = %q, want the file as the first import left it", second)
	}
}

// TestImportRefusesNewerConfig: a bundled config.yaml this core cannot read is
// refused before it is put in the config folder, where it would break every shell.
func TestImportRefusesNewerConfig(t *testing.T) {
	h := newImportHome(t)
	path := goodBundle(t, "schema: 99\n")
	_, err := Import(ImportOptions{
		Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &bytes.Buffer{},
		Run: func(*exec.Cmd, func()) (int, error) { return 0, nil },
	})
	if exitCode(err) != 78 {
		t.Fatalf("Import err = %v, want exit 78", err)
	}
	if h.exists(".config/my-workspace/config.yaml") {
		t.Errorf("config.yaml was written")
	}
}

// treeRun is a Runner for an add-on that answers with the given result and whose
// request is kept in req.
func treeRun(t *testing.T, answer string, req *protocol.ImportRequest) Runner {
	return func(child *exec.Cmd, afterStart func()) (int, error) {
		fd, err := syscall.Dup(int(child.ExtraFiles[0].Fd()))
		if err != nil {
			t.Fatal(err)
		}
		in := os.NewFile(uintptr(fd), "request")
		defer in.Close()
		if _, err := child.ExtraFiles[1].WriteString(answer); err != nil {
			t.Fatal(err)
		}
		afterStart()
		body, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, req); err != nil {
			t.Fatalf("request: %v\n%s", err, body)
		}
		return 0, nil
	}
}

// targetAnswer is an __import answer that places the tree id at path.
func targetAnswer(id, path string) string {
	b, _ := json.Marshal(protocol.ImportResult{Schema: 1, Changes: []protocol.Change{}, Trees: []protocol.TreeTarget{{ID: id, Path: path}}})
	return string(b)
}

// TestImportTrees (D-21): the add-on is told which trees the bundle carries, the
// core restores each where the add-on says, an existing folder is left alone, a
// dry run writes nothing, and a second import is a no-op.
func TestImportTrees(t *testing.T) {
	good := tarOf(t, dirEnt("src/", 0o755), fileEnt("src/a.txt", 0o644, "from the bundle"))
	run := func(t *testing.T, h *importHome, path string, mod func(*ImportOptions), answer string, req *protocol.ImportRequest) (Summary, string, error) {
		t.Helper()
		var stderr bytes.Buffer
		o := ImportOptions{
			Path: path, Password: importPassword, Getenv: h.getenv, Stderr: &stderr, Now: func() time.Time { return importNow },
			Yes: true, Run: treeRun(t, answer, req),
		}
		if mod != nil {
			mod(&o)
		}
		sum, err := Import(o)
		return sum, stderr.String(), err
	}

	t.Run("restore-then-second-import-is-a-no-op", func(t *testing.T) {
		h := newImportHome(t)
		h.install(t, "repo")
		path, _ := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		answer := targetAnswer("solo", h.path("work/solo"))
		var req protocol.ImportRequest
		sum, out, err := run(t, h, path, nil, answer, &req)
		if err != nil || sum.Failures != 0 || sum.Failed != 0 {
			t.Fatalf("Import = %+v, %v\n%s", sum, err, out)
		}
		if len(req.Trees) != 1 || req.Trees[0] != "solo" {
			t.Errorf("request trees = %v, want [solo]", req.Trees)
		}
		if !strings.Contains(out, "import: tree solo: restored to ~/work/solo\n") || strings.Contains(out, "nothing to change") {
			t.Errorf("report:\n%s", out)
		}
		if got := h.read(t, "work/solo/src/a.txt"); got != "from the bundle" {
			t.Errorf("restored file = %q", got)
		}
		h.write(t, "work/solo/mine.txt", "added by the user after the import")
		before := dirText(t, h.path("work/solo"))

		req = protocol.ImportRequest{}
		_, out, err = run(t, h, path, nil, answer, &req)
		if err != nil {
			t.Fatalf("second Import: %v\n%s", err, out)
		}
		if !strings.Contains(out, "tree solo: ~/work/solo: folder exists — tree not restored") || !strings.Contains(out, "import: nothing to change") {
			t.Errorf("second import report:\n%s", out)
		}
		if dirText(t, h.path("work/solo")) != before {
			t.Errorf("the second import changed the folder")
		}
		if l := leftovers(t, h.path("work")); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("dry-run-writes-nothing", func(t *testing.T) {
		h := newImportHome(t)
		h.install(t, "repo")
		path, _ := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		var req protocol.ImportRequest
		_, out, err := run(t, h, path, func(o *ImportOptions) { o.DryRun = true }, targetAnswer("solo", h.path("work/solo")), &req)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		if !req.DryRun || len(req.Trees) != 1 {
			t.Errorf("request = %+v, want a dry run naming the tree", req)
		}
		if !strings.Contains(out, "import (dry run): tree solo: would restore to ~/work/solo") || strings.Contains(out, "nothing to change") {
			t.Errorf("report:\n%s", out)
		}
		if h.exists("work") {
			t.Errorf("a dry run created the work folder")
		}
	})

	t.Run("a-target-the-core-did-not-ask-for-or-a-relative-one-is-dropped", func(t *testing.T) {
		h := newImportHome(t)
		h.install(t, "repo")
		path, _ := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		var req protocol.ImportRequest
		answer := `{"schema":1,"changes":[],"trees":[{"id":"other","path":"` + h.path("work/other") + `"},{"id":"solo","path":"work/../solo"}]}`
		_, out, err := run(t, h, path, nil, answer, &req)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		for _, want := range []string{"tree other: the add-on named a folder for a tree it was not asked about", "not an absolute, clean path", "tree solo: not restored: add-on repo named no folder for it"} {
			if !strings.Contains(out, want) {
				t.Errorf("report lacks %q:\n%s", want, out)
			}
		}
		if h.exists("work") || h.exists("solo") {
			t.Errorf("a tree was restored from a target that was not valid")
		}
		if strings.Contains(out, "nothing to change") {
			t.Errorf("an import that left a tree undone said nothing changed:\n%s", out)
		}
	})

	t.Run("a-hostile-tree-fails-and-is-counted", func(t *testing.T) {
		h := newImportHome(t)
		h.install(t, "repo")
		evil := tarOf(t, fileEnt("../escaped", 0o644, "evil"))
		path, _ := treeBundle(t, []string{"evil"}, map[string][]byte{"evil": evil})
		var req protocol.ImportRequest
		sum, out, err := run(t, h, path, nil, targetAnswer("evil", h.path("work/evil")), &req)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		if sum.Failures != 1 || !strings.Contains(out, "tree evil: ~/work/evil: failed: ") || !strings.Contains(out, "failed: tree evil") {
			t.Errorf("summary %+v, report:\n%s", sum, out)
		}
		if h.exists("work/evil") || h.exists("work/escaped") {
			t.Errorf("hostile entries reached the disk")
		}
	})

	t.Run("add-on-that-cannot-take-its-data-keeps-a-slim-copy", func(t *testing.T) {
		h := newImportHome(t) // the repo add-on is not installed
		path, _ := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		var req protocol.ImportRequest
		_, out, err := run(t, h, path, nil, "", &req)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		for _, want := range []string{
			"add-on repo is not installed; its data is kept for later",
			"tree solo: not restored: add-on repo did not take its data; import the bundle again once it does",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("report lacks %q:\n%s", want, out)
			}
		}
		state := h.path(".local/state/my-workspace")
		list, err := ListPending(state)
		if err != nil || len(list) != 1 {
			t.Fatalf("pending = %+v, %v", list, err)
		}
		raw, err := os.ReadFile(filepath.Join(PendingDir(state), list[0].Bundle))
		if err != nil {
			t.Fatal(err)
		}
		kept, err := bundle.Read(bytes.NewReader(raw), importPassword)
		if err != nil || len(kept.Bad) != 0 || kept.Manifest.Format != 1 || len(kept.Manifest.Trees) != 0 {
			t.Fatalf("kept copy: %v, %+v, want a format 1 bundle without trees", err, kept)
		}
		if h.exists("work") {
			t.Errorf("a tree was restored although its add-on did not run")
		}

		// The kept copy still applies once the add-on is installed.
		h.install(t, "repo")
		var ran []string
		var resumed bytes.Buffer
		opts := resumeOpts(t, h, &ran)
		opts.Stderr = &resumed
		if _, err := Resume(opts); err != nil || len(ran) == 0 {
			t.Fatalf("Resume = %v, ran %v\n%s", err, ran, resumed.String())
		}
	})
}

// installWrapping writes an add-on like install, with a manifest that says it
// wraps the given commands.
func (h *importHome) installWrapping(t *testing.T, name string, wraps ...string) {
	t.Helper()
	var ws []string
	for _, w := range wraps {
		ws = append(ws, `{"command":"`+w+`"}`)
	}
	script := "#!/bin/sh\ncase \"$1\" in\n  __manifest)\n    printf '%s\\n' '{\"protocol\":1,\"name\":\"" + name +
		"\",\"version\":\"0.0.1\",\"commands\":[{\"id\":\"x\",\"default_name\":\"" + name + "x\"}],\"wraps\":[" + strings.Join(ws, ",") +
		"],\"lifecycle\":[\"import\"]}'\n    ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(h.dir, "addons", "my-workspace-"+name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// withPath is the home's Getenv with PATH replaced.
func (h *importHome) withPath(pathEnv string) func(string) string {
	return func(k string) string {
		if k == "PATH" {
			return pathEnv
		}
		return h.getenv(k)
	}
}

// binDir makes a folder holding an executable called name and returns it.
func (h *importHome) binDir(t *testing.T, name string) string {
	t.Helper()
	dir := h.path("bin")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestImportWrapGuard (D-30): an import never switches on a wrapper for a command
// the new machine does not have. The add-on still takes its data; its enabled key,
// when this import is what added it, is left false with a hint; a target that
// already had a value wins; PATH with the command changes nothing; a dry run says
// what it would do and writes nothing.
func TestImportWrapGuard(t *testing.T) {
	const bundled = "# from the bundle\nschema: 1\naddons:\n  w:\n    enabled: true\n"
	const hint = "w: left disabled — it wraps mwwrapped, which is not on PATH here; install mwwrapped, then run: my-workspace addons enable w\n"
	run := func(t *testing.T, h *importHome, getenv func(string) string, dry bool) (string, []string, Summary, error) {
		t.Helper()
		var stderr bytes.Buffer
		var ran []string
		sum, err := Import(ImportOptions{
			Path: goodBundle(t, bundled, "w"), Password: importPassword, Getenv: getenv, Stderr: &stderr, DryRun: dry,
			Now: func() time.Time { return importNow }, Run: fakeRun(t, h, nil, map[string]string{"w": `{"schema":1,"changes":[]}`}, &ran),
		})
		return stderr.String(), ran, sum, err
	}
	const cfgPath = ".config/my-workspace/config.yaml"

	t.Run("fresh target, command missing", func(t *testing.T) {
		h := newImportHome(t)
		h.installWrapping(t, "w", "mwwrapped")
		out, ran, sum, err := run(t, h, h.getenv, false)
		if err != nil || sum.Failures != 0 || sum.Failed != 0 {
			t.Fatalf("Import: %v, summary %+v\n%s", err, sum, out)
		}
		if strings.Join(ran, ",") != "w" {
			t.Errorf("add-ons run = %v, want w to take its data", ran)
		}
		if !strings.Contains(out, "import: "+hint) {
			t.Errorf("report lacks the left-disabled line:\n%s", out)
		}
		cfg := h.read(t, cfgPath)
		if !strings.Contains(cfg, "# from the bundle") || !strings.Contains(cfg, "enabled: false") || strings.Contains(cfg, "enabled: true") {
			t.Errorf("config.yaml = %q, want enabled flipped to false and the comment kept", cfg)
		}
	})
	t.Run("existing config without the add-on", func(t *testing.T) {
		h := newImportHome(t)
		h.installWrapping(t, "w", "mwwrapped")
		h.write(t, cfgPath, "# mine\nschema: 1\n")
		out, _, _, err := run(t, h, h.getenv, false)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		if !strings.Contains(out, "import: "+hint) {
			t.Errorf("report lacks the left-disabled line:\n%s", out)
		}
		cfg := h.read(t, cfgPath)
		if !strings.Contains(cfg, "# mine") || !strings.Contains(cfg, "enabled: false") {
			t.Errorf("config.yaml = %q, want the user's comment and enabled: false", cfg)
		}
		matches, _ := filepath.Glob(h.path(".local/state/my-workspace/backups/*/core/config.yaml"))
		if len(matches) != 1 {
			t.Fatalf("backup copies of config.yaml = %v, want exactly one", matches)
		}
		if b, _ := os.ReadFile(matches[0]); string(b) != "# mine\nschema: 1\n" {
			t.Errorf("the backup holds %q, want the config as it was before the import", b)
		}
	})
	t.Run("target already enabled it", func(t *testing.T) {
		h := newImportHome(t)
		h.installWrapping(t, "w", "mwwrapped")
		const mine = "schema: 1\naddons:\n  w:\n    enabled: true\n"
		h.write(t, cfgPath, mine)
		out, ran, _, err := run(t, h, h.getenv, false)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		if strings.Contains(out, "left disabled") || h.read(t, cfgPath) != mine {
			t.Errorf("the target's own choice must stay as it is:\n%s\n%s", out, h.read(t, cfgPath))
		}
		if strings.Join(ran, ",") != "w" {
			t.Errorf("add-ons run = %v, want w", ran)
		}
	})
	t.Run("target had it off", func(t *testing.T) {
		h := newImportHome(t)
		h.installWrapping(t, "w", "mwwrapped")
		const mine = "schema: 1\naddons:\n  w:\n    enabled: false\n"
		h.write(t, cfgPath, mine)
		out, _, _, err := run(t, h, h.getenv, false)
		if err != nil || strings.Contains(out, "left disabled") || h.read(t, cfgPath) != mine {
			t.Errorf("err %v; nothing may change here:\n%s\n%s", err, out, h.read(t, cfgPath))
		}
	})
	t.Run("command on PATH", func(t *testing.T) {
		h := newImportHome(t)
		h.installWrapping(t, "w", "mwwrapped")
		out, _, _, err := run(t, h, h.withPath(h.binDir(t, "mwwrapped")+":/usr/bin:/bin"), false)
		if err != nil || strings.Contains(out, "left disabled") {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		if cfg := h.read(t, cfgPath); !strings.Contains(cfg, "enabled: true") {
			t.Errorf("config.yaml = %q, want enabled: true", cfg)
		}
	})
	t.Run("several commands, one missing", func(t *testing.T) {
		h := newImportHome(t)
		h.installWrapping(t, "w", "mwwrapped", "mwother")
		dir := h.binDir(t, "mwwrapped")
		out, _, _, err := run(t, h, h.withPath(dir+":/usr/bin:/bin"), false)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		want := "w: left disabled — it wraps mwother, which is not on PATH here; install mwother, then run: my-workspace addons enable w\n"
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		h := newImportHome(t)
		h.installWrapping(t, "w", "mwwrapped")
		const mine = "# mine\nschema: 1\n"
		h.write(t, cfgPath, mine)
		out, _, _, err := run(t, h, h.getenv, true)
		if err != nil {
			t.Fatalf("Import: %v\n%s", err, out)
		}
		if want := "import (dry run): would leave w disabled — it wraps mwwrapped, which is not on PATH here; install mwwrapped, then run: my-workspace addons enable w\n"; !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
		if h.read(t, cfgPath) != mine || h.exists(".local/state/my-workspace/backups") {
			t.Errorf("a dry run wrote something: config %q", h.read(t, cfgPath))
		}
	})
	t.Run("add-on not installed", func(t *testing.T) {
		h := newImportHome(t)
		out, ran, _, err := run(t, h, h.getenv, false)
		if err != nil || len(ran) != 0 || strings.Contains(out, "left disabled") {
			t.Fatalf("err %v, ran %v:\n%s", err, ran, out)
		}
		if cfg := h.read(t, cfgPath); !strings.Contains(cfg, "enabled: true") {
			t.Errorf("config.yaml = %q: without a manifest the guard has nothing to go on", cfg)
		}
	})
}
