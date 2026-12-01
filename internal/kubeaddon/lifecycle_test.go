package kubeaddon

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// lcWorld is one machine for the lifecycle tests: a temp home with the
// add-on's config dir, state dir and a backup folder. Nothing touches the
// developer's HOME, ~/.kube or kubeconfig.
type lcWorld struct {
	home, cfg, state, backup string
	ctx                      addonsdk.Context
}

func newLCWorld(t *testing.T) *lcWorld {
	t.Helper()
	home := t.TempDir()
	w := &lcWorld{
		home:   home,
		cfg:    filepath.Join(home, ".config", "my-workspace"),
		state:  filepath.Join(home, ".local", "state", "my-workspace"),
		backup: filepath.Join(t.TempDir(), "backups"),
	}
	for _, d := range []string{w.cfg, w.state} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.ctx = addonsdk.Context{Addon: "kube", AddonConfig: filepath.Join(w.cfg, "kube.yaml"), ConfigDir: w.cfg, StateDir: w.state}
	return w
}

func (w *lcWorld) reg() string { return w.ctx.AddonConfig }

// withNames gives w's context the command names the core passes (kube, kc,
// kubectl), so messages name the user's commands.
func (w *lcWorld) withNames(t *testing.T) {
	t.Helper()
	t.Setenv(protocol.EnvCommandNames, `{"kube":"kube","switch":"kc","kubectl":"kubectl"}`)
	ctx := addonsdk.FromEnv()
	ctx.Addon, ctx.AddonConfig, ctx.ConfigDir, ctx.StateDir = w.ctx.Addon, w.ctx.AddonConfig, w.ctx.ConfigDir, w.ctx.StateDir
	w.ctx = ctx
}

func (w *lcWorld) put(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// copyOf writes an owned copy for cluster name and returns its path.
func (w *lcWorld) copyOf(t *testing.T, name string) string {
	t.Helper()
	return w.put(t, copyPath(w.cfg, name), []byte(kubeconfigBody(name, name)))
}

func (w *lcWorld) export(t *testing.T) (protocol.ExportResult, error) {
	t.Helper()
	return Export(w.ctx, protocol.ExportRequest{Schema: 1, Home: w.home})
}

func (w *lcWorld) importReq(files []protocol.PayloadFile, dry bool) protocol.ImportRequest {
	return protocol.ImportRequest{
		Schema: 1, PayloadSchema: payloadSchema, DryRun: dry, Yes: true,
		Target: protocol.Party{Home: w.home}, BackupDir: w.backup, Files: files,
	}
}

func (w *lcWorld) imp(t *testing.T, files []protocol.PayloadFile, dry bool) (protocol.ImportResult, error) {
	t.Helper()
	return Import(w.ctx, w.importReq(files, dry))
}

func slurpFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// tree lists every file and symlink under dirs with its mode and content, so
// a test can see that nothing was written. Lock files (and the folders that
// only hold them) are left out: taking a lock is not a change.
func tree(t *testing.T, dirs ...string) string {
	t.Helper()
	var b strings.Builder
	for _, d := range dirs {
		err := filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() || strings.HasSuffix(p, ".lock") {
				return nil
			}
			fi, err := e.Info()
			if err != nil {
				return err
			}
			b.WriteString(p + " " + fi.Mode().String())
			if fi.Mode().IsRegular() {
				data, _ := os.ReadFile(p)
				b.WriteString(" " + string(data))
			}
			b.WriteString("\n")
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	return b.String()
}

func fileOf(res protocol.ExportResult, path string) (protocol.PayloadFile, bool) {
	for _, f := range res.Files {
		if f.Path == path {
			return f, true
		}
	}
	return protocol.PayloadFile{}, false
}

func changeOf(res protocol.ImportResult, kind, subject string) (protocol.Change, bool) {
	for _, c := range res.Changes {
		if c.Kind == kind && c.Subject == subject {
			return c, true
		}
	}
	return protocol.Change{}, false
}

// copiedRegistry is a kube.yaml with n copied clusters c0..c(n-1).
func copiedRegistry(w *lcWorld, n int) string {
	var b strings.Builder
	b.WriteString("schema: 1\nclusters:\n")
	for i := range n {
		name := "c" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		b.WriteString("  - name: " + name + "\n    kubeconfig: " + copyPath(w.cfg, name) + "\n    context: " + name + "\n    copied: true\n")
	}
	return b.String()
}

// TestExportCarriesRegistryAndCopies (D-20): kube.yaml travels with pointed
// paths home-relative; each owned copy travels 0600 and is declared a
// kubeconfig secret; a pointed file is not sent.
func TestExportCarriesRegistryAndCopies(t *testing.T) {
	w := newLCWorld(t)
	cp := w.copyOf(t, "prod-eu")
	dev := w.put(t, filepath.Join(w.home, "kc", "dev-us.yaml"), []byte(kubeconfigBody("dev-us", "dev-us")))
	w.put(t, w.reg(), []byte("schema: 1\nclusters:\n"+
		"  - name: prod-eu\n    kubeconfig: "+cp+"\n    context: prod-eu\n    copied: true\n"+
		"  - name: dev-us # the US dev cluster\n    kubeconfig: "+dev+"\n    context: dev-us\n    production: false\n    color: yellow\n    policy:\n      delete: block\n"))
	res, err := w.export(t)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if res.PayloadSchema != payloadSchema || res.Summary != "2 clusters, 1 copied kubeconfig (encrypted)" {
		t.Errorf("schema %d summary %q", res.PayloadSchema, res.Summary)
	}
	reg, ok := fileOf(res, "kube.yaml")
	if !ok || reg.Mode != 0o600 {
		t.Fatalf("kube.yaml missing or mode %o: %+v", reg.Mode, res.Files)
	}
	for _, want := range []string{"kubeconfig: ~/kc/dev-us.yaml", "kubeconfig: ~/.config/my-workspace/kube/prod-eu.yaml",
		"copied: true", "production: false", "color: yellow", "delete: block", "# the US dev cluster"} {
		if !strings.Contains(string(reg.Data), want) {
			t.Errorf("payload kube.yaml lacks %q:\n%s", want, reg.Data)
		}
	}
	got, ok := fileOf(res, "kube/prod-eu.yaml")
	if !ok || got.Mode != 0o600 || string(got.Data) != kubeconfigBody("prod-eu", "prod-eu") {
		t.Errorf("copy payload = %+v, %v", got, ok)
	}
	if _, ok := fileOf(res, "kube/dev-us.yaml"); ok || len(res.Files) != 2 {
		t.Errorf("files = %d, a pointed kubeconfig must not travel", len(res.Files))
	}
	want := []protocol.SecretRef{{File: "kube/prod-eu.yaml", Where: "file", Kind: "kubeconfig", Subject: "prod-eu kubeconfig"}}
	if !slices.Equal(res.Secrets, want) {
		t.Errorf("secrets = %+v, want %+v", res.Secrets, want)
	}
	if res.View == nil || len(res.View.Rows) != 2 || res.View.Rows[1][3] != "path only" {
		t.Errorf("view = %+v", res.View)
	}
}

// TestExportPointedNeverOpened: a pointed kubeconfig that cannot be read, or
// is not there, still exports; only its path travels.
func TestExportPointedNeverOpened(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode-000 file; the never-opened check needs a normal user")
	}
	w := newLCWorld(t)
	locked := w.put(t, filepath.Join(w.home, "kc", "locked.yaml"), []byte(kubeconfigBody("locked", "locked")))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	w.put(t, w.reg(), []byte("schema: 1\nclusters:\n"+
		"  - name: locked\n    kubeconfig: "+locked+"\n    context: locked\n"+
		"  - name: gone\n    kubeconfig: /nonexistent/gone.yaml\n    context: gone\n"))
	res, err := w.export(t)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(res.Files) != 1 || len(res.Secrets) != 0 {
		t.Errorf("files %d secrets %d, want only kube.yaml", len(res.Files), len(res.Secrets))
	}
	reg, _ := fileOf(res, "kube.yaml")
	if !strings.Contains(string(reg.Data), "kubeconfig: ~/kc/locked.yaml") || !strings.Contains(string(reg.Data), "kubeconfig: /nonexistent/gone.yaml") {
		t.Errorf("payload kube.yaml:\n%s", reg.Data)
	}
}

// TestExportLimits (Pitfall 8): too many copies, one copy over 8 MiB, or a
// total over 16 MiB fail with the limit named; nothing is cut short.
func TestExportLimits(t *testing.T) {
	t.Run("count", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reg(), []byte(copiedRegistry(w, protocol.ExportMaxFiles)))
		_, err := w.export(t)
		if err == nil || err.Error() != "64 copied kubeconfigs exceed the bundle limit of 63" {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("count at the limit", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reg(), []byte(copiedRegistry(w, protocol.ExportMaxFiles-1)))
		for _, c := range mustLoad(t, w).Clusters {
			w.copyOf(t, c.Name)
		}
		res, err := w.export(t)
		if err != nil || len(res.Files) != protocol.ExportMaxFiles {
			t.Fatalf("files %d err %v", len(res.Files), err)
		}
	})
	sized := func(t *testing.T, sizes ...int64) error {
		w := newLCWorld(t)
		w.put(t, w.reg(), []byte(copiedRegistry(w, len(sizes))))
		for i, c := range mustLoad(t, w).Clusters {
			p := w.copyOf(t, c.Name)
			if err := os.Truncate(p, sizes[i]); err != nil {
				t.Fatal(err)
			}
		}
		_, err := w.export(t)
		return err
	}
	t.Run("one file", func(t *testing.T) {
		err := sized(t, 9<<20)
		if err == nil || !strings.Contains(err.Error(), "8 MiB per file") || !strings.Contains(err.Error(), "caa") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("total", func(t *testing.T) {
		err := sized(t, 6<<20, 6<<20, 6<<20)
		if err == nil || !strings.Contains(err.Error(), "16 MiB in total") {
			t.Fatalf("err = %v", err)
		}
	})
}

func mustLoad(t *testing.T, w *lcWorld) Registry {
	t.Helper()
	r, err := LoadRegistry(w.reg())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestExportRefuses: a broken kube.yaml, a copied entry outside <config>/kube
// and a copy that is a symlink fail the export; a missing copy is a warning.
func TestExportRefuses(t *testing.T) {
	t.Run("broken registry", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reg(), []byte("schema: 1\nclusters:\n  - name: Bad Name\n"))
		if _, err := w.export(t); err == nil || !strings.Contains(err.Error(), "kube.yaml line") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("copy outside", func(t *testing.T) {
		w := newLCWorld(t)
		p := w.put(t, filepath.Join(w.home, "elsewhere.yaml"), []byte(kubeconfigBody("x", "x")))
		w.put(t, w.reg(), []byte("schema: 1\nclusters:\n  - name: x\n    kubeconfig: "+p+"\n    context: x\n    copied: true\n"))
		if _, err := w.export(t); err == nil || !strings.Contains(err.Error(), "marked copied") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("copy is a symlink", func(t *testing.T) {
		w := newLCWorld(t)
		target := w.put(t, filepath.Join(w.home, "secret.yaml"), []byte(kubeconfigBody("x", "x")))
		if err := os.MkdirAll(copiesDir(w.cfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, copyPath(w.cfg, "x")); err != nil {
			t.Fatal(err)
		}
		w.put(t, w.reg(), []byte(copiedRegistry(w, 0)+"  - name: x\n    kubeconfig: "+copyPath(w.cfg, "x")+"\n    context: x\n    copied: true\n"))
		if _, err := w.export(t); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing copy", func(t *testing.T) {
		w := newLCWorld(t)
		w.put(t, w.reg(), []byte(copiedRegistry(w, 1)))
		res, err := w.export(t)
		if err != nil || len(res.Files) != 1 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "caa: its copied kubeconfig is missing") {
			t.Fatalf("files %d warnings %q err %v", len(res.Files), res.Warnings, err)
		}
	})
	t.Run("no registry", func(t *testing.T) {
		w := newLCWorld(t)
		res, err := w.export(t)
		if err != nil || len(res.Files) != 0 || res.Summary != "0 clusters, 0 copied kubeconfigs (encrypted)" {
			t.Fatalf("res %+v err %v", res, err)
		}
	})
}

// exported is the bundle of a home A with prod-eu (owned copy) and dev-us
// (pointed, production: false, yellow, a policy), plus a global policy.
func exported(t *testing.T) []protocol.PayloadFile {
	t.Helper()
	a := newLCWorld(t)
	cp := a.copyOf(t, "prod-eu")
	dev := a.put(t, filepath.Join(a.home, "kc", "dev-us.yaml"), []byte(kubeconfigBody("dev-us", "dev-us")))
	a.put(t, a.reg(), []byte("schema: 1\npolicy:\n  drain: block\nclusters:\n"+
		"  - name: prod-eu\n    kubeconfig: "+cp+"\n    context: prod-eu\n    copied: true\n"+
		"  - name: dev-us\n    kubeconfig: "+dev+"\n    context: dev-us\n    production: false\n    color: yellow\n    policy:\n      delete: block\n"))
	res, err := a.export(t)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	return res.Files
}

// TestImportRoundTrip (D-20): a fresh home gets both clusters as exported,
// the copy 0600 in a 0700 folder, the missing pointed file flagged with the
// fix, the prompt index written; a second import changes nothing.
func TestImportRoundTrip(t *testing.T) {
	files := exported(t)
	b := newLCWorld(t)
	res, err := b.imp(t, files, false)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	for _, want := range []struct{ kind, subject, action string }{
		{"policy", "policy drain", "add"}, {"cluster", "prod-eu", "add"},
		{"kubeconfig", "prod-eu kubeconfig", "add"}, {"cluster", "dev-us", "add"},
	} {
		if c, ok := changeOf(res, want.kind, want.subject); !ok || c.Action != want.action {
			t.Errorf("%s %s: %+v, want %s", want.kind, want.subject, c, want.action)
		}
	}
	wantWarn := []string{"dev-us: ~/kc/dev-us.yaml is missing", "dev-us: fix with: kube add dev-us NEWPATH",
		"dev-us: imported as production until its file is checked here",
		"dev-us: once it is right: kube prod off dev-us"}
	if !slices.Equal(res.Warnings, wantWarn) {
		t.Errorf("warnings = %q, want %q", res.Warnings, wantWarn)
	}
	for _, w := range res.Warnings {
		if len("import: kube: "+w) > 80 {
			t.Errorf("warning over 80 columns: %q", w)
		}
	}
	if got := slurpFile(t, copyPath(b.cfg, "prod-eu")); got != kubeconfigBody("prod-eu", "prod-eu") {
		t.Errorf("copy = %q", got)
	}
	wantMode(t, copiesDir(b.cfg), 0o700)
	wantMode(t, copyPath(b.cfg, "prod-eu"), 0o600)
	wantMode(t, b.reg(), 0o600)
	r := mustLoad(t, b)
	if c, _ := findCluster(r, "prod-eu"); c.Kubeconfig != copyPath(b.cfg, "prod-eu") || !c.Copied || c.Production != nil {
		t.Errorf("prod-eu = %+v", c)
	}
	if c, _ := findCluster(r, "dev-us"); c.Kubeconfig != filepath.Join(b.home, "kc", "dev-us.yaml") || !c.IsProduction() || c.Color != "yellow" || c.Policy["delete"] != "block" {
		t.Errorf("dev-us = %+v", c)
	}
	if r.Policy["drain"] != "block" {
		t.Errorf("global policy = %v", r.Policy)
	}
	idx := slurpFile(t, promptIndexPath(b.state))
	if !strings.Contains(idx, "prod-eu\t1\t-\t0\t"+copyPath(b.cfg, "prod-eu")+"\n") || !strings.Contains(idx, "dev-us\t1\tyellow\t0\t") {
		t.Errorf("prompt index:\n%s", idx)
	}

	before := tree(t, b.cfg, b.state)
	res, err = b.imp(t, files, false)
	if err != nil {
		t.Fatalf("second Import: %v", err)
	}
	for _, c := range res.Changes {
		// dev-us was imported as production (its file is missing here), so
		// the bundle's production: false now differs from the local entry.
		if c.Action != "same" && (c.Subject != "dev-us" || c.Note != "kept local entry; differs in production") {
			t.Errorf("second import: %+v", c)
		}
	}
	if after := tree(t, b.cfg, b.state); after != before {
		t.Errorf("second import changed files:\n%s\nwant\n%s", after, before)
	}
}

// TestImportRefusesPaths (T-05-46): a payload path other than kube.yaml or
// kube/<valid-name>.yaml, or a copy no copied entry owns, refuses the whole
// import before anything is written.
func TestImportRefusesPaths(t *testing.T) {
	files := exported(t)
	kc := []byte(kubeconfigBody("x", "x"))
	for _, bad := range []string{"../x", "kube/../../x", "kube/../../x.yaml", "kube/Bad Name.yaml", "/etc/passwd",
		"/abs/kube/x.yaml", "kube/ghost.yaml", "kube/dev-us.yaml", "kube/sub/x.yaml", "other.yaml", "kube.yaml"} {
		t.Run(bad, func(t *testing.T) {
			b := newLCWorld(t)
			before := tree(t, b.cfg, b.state)
			in := append(slices.Clone(files), protocol.PayloadFile{Path: bad, Mode: 0o600, Data: kc})
			_, err := b.imp(t, in, false)
			if err == nil || !strings.Contains(err.Error(), "refusing the bundle") {
				t.Fatalf("err = %v", err)
			}
			if after := tree(t, b.cfg, b.state); after != before {
				t.Errorf("files changed:\n%s", after)
			}
		})
	}
	t.Run("copy that is not a kubeconfig", func(t *testing.T) {
		b := newLCWorld(t)
		in := slices.Clone(files)
		for i := range in {
			if in[i].Path == "kube/prod-eu.yaml" {
				in[i].Data = []byte("clusters: [unclosed\n")
			}
		}
		if _, err := b.imp(t, in, false); err == nil || !strings.Contains(err.Error(), "not a kubeconfig") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("newer payload schema", func(t *testing.T) {
		b := newLCWorld(t)
		req := b.importReq(files, false)
		req.PayloadSchema = payloadSchema + 1
		if _, err := Import(b.ctx, req); err == nil || !strings.Contains(err.Error(), "schema 2") {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestImportNeverOverwrites (T-05-47): an existing kubeconfig file under
// <config>/kube is never overwritten; a local entry is kept and reported.
func TestImportNeverOverwrites(t *testing.T) {
	files := exported(t)
	t.Run("existing entry and edited copy", func(t *testing.T) {
		b := newLCWorld(t)
		if _, err := b.imp(t, files, false); err != nil {
			t.Fatal(err)
		}
		edited := kubeconfigBody("prod-eu", "prod-eu") + "# my edit\n"
		b.put(t, copyPath(b.cfg, "prod-eu"), []byte(edited))
		res, err := b.imp(t, files, false)
		if err != nil {
			t.Fatal(err)
		}
		if c, _ := changeOf(res, "kubeconfig", "prod-eu kubeconfig"); c.Action != "keep" || c.Note != noteDiffers {
			t.Errorf("change = %+v", c)
		}
		if got := slurpFile(t, copyPath(b.cfg, "prod-eu")); got != edited {
			t.Errorf("copy overwritten: %q", got)
		}
	})
	t.Run("local entry differs", func(t *testing.T) {
		b := newLCWorld(t)
		mine := b.put(t, filepath.Join(b.home, "mine.yaml"), []byte(kubeconfigBody("prod-eu", "prod-eu")))
		b.put(t, b.reg(), []byte("schema: 1\nclusters:\n  - name: prod-eu\n    kubeconfig: "+mine+"\n    context: prod-eu\n"))
		res, err := b.imp(t, files, false)
		if err != nil {
			t.Fatal(err)
		}
		if c, _ := changeOf(res, "cluster", "prod-eu"); c.Action != "keep" || c.Note != "kept local entry; differs in kubeconfig, copied" {
			t.Errorf("cluster change = %+v", c)
		}
		if c, _ := changeOf(res, "kubeconfig", "prod-eu kubeconfig"); c.Action != "keep" || c.Note != "your entry has its own file" {
			t.Errorf("kubeconfig change = %+v", c)
		}
		if _, err := os.Lstat(copyPath(b.cfg, "prod-eu")); err == nil {
			t.Error("the bundle's copy was written for an entry that does not own it")
		}
		if c, _ := findCluster(mustLoad(t, b), "prod-eu"); c.Kubeconfig != mine || c.Copied {
			t.Errorf("local entry changed: %+v", c)
		}
		if !slices.Equal(res.BackedUp, []string{"kube.yaml"}) || slurpFile(t, filepath.Join(b.backup, "kube.yaml")) == "" {
			t.Errorf("backed up %q", res.BackedUp)
		}
	})
	t.Run("stray file at a new copy's name", func(t *testing.T) {
		b := newLCWorld(t)
		b.put(t, copyPath(b.cfg, "prod-eu"), []byte("not mine: the user put this here\n"))
		res, err := b.imp(t, files, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := slurpFile(t, copyPath(b.cfg, "prod-eu")); got != "not mine: the user put this here\n" {
			t.Errorf("stray file overwritten: %q", got)
		}
		if c, _ := changeOf(res, "cluster", "prod-eu"); c.Action != "skip" {
			t.Errorf("cluster change = %+v, want skip", c)
		}
		if _, ok := findCluster(mustLoad(t, b), "prod-eu"); ok {
			t.Error("prod-eu registered over a file that is not its copy")
		}
		if !slices.ContainsFunc(res.Warnings, func(w string) bool { return strings.Contains(w, "prod-eu: kube/prod-eu.yaml is not its copy") }) {
			t.Errorf("warnings = %q", res.Warnings)
		}
	})
	t.Run("symlink at a new copy's name", func(t *testing.T) {
		b := newLCWorld(t)
		target := filepath.Join(b.home, "target.yaml")
		if err := os.MkdirAll(copiesDir(b.cfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, copyPath(b.cfg, "prod-eu")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.imp(t, files, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Errorf("the import wrote through a symlink: %v", err)
		}
	})
	t.Run("importCopy race", func(t *testing.T) {
		b := newLCWorld(t)
		b.put(t, copyPath(b.cfg, "x"), []byte("first\n"))
		written, err := importCopy(b.cfg, "x", []byte("second\n"))
		if err != nil || written || slurpFile(t, copyPath(b.cfg, "x")) != "first\n" {
			t.Errorf("written %v err %v", written, err)
		}
	})
}

// TestImportProductionKept: an absent production key stays absent (which is
// production) and an explicit false stays false (KUBE-01).
func TestImportProductionKept(t *testing.T) {
	b := newLCWorld(t)
	b.put(t, filepath.Join(b.home, "kc", "off.yaml"), []byte(kubeconfigBody("off", "off")))
	payload := "schema: 1\nclusters:\n" +
		"  - name: plain\n    kubeconfig: ~/kc/plain.yaml\n    context: plain\n" +
		"  - name: off\n    kubeconfig: ~/kc/off.yaml\n    context: off\n    server: https://api.off.example.test\n    production: false\n" +
		"  - name: on\n    kubeconfig: /srv/kc/on.yaml\n    context: on\n    production: true\n"
	if _, err := b.imp(t, []protocol.PayloadFile{{Path: "kube.yaml", Mode: 0o600, Data: []byte(payload)}}, false); err != nil {
		t.Fatal(err)
	}
	r := mustLoad(t, b)
	plain, _ := findCluster(r, "plain")
	off, _ := findCluster(r, "off")
	on, _ := findCluster(r, "on")
	if plain.Production != nil || !plain.IsProduction() || off.IsProduction() || on.Production == nil || !*on.Production {
		t.Errorf("plain %v off %v on %v", plain.Production, off.Production, on.Production)
	}
	if plain.Kubeconfig != filepath.Join(b.home, "kc", "plain.yaml") || on.Kubeconfig != "/srv/kc/on.yaml" {
		t.Errorf("paths %q %q", plain.Kubeconfig, on.Kubeconfig)
	}
	if strings.Count(slurpFile(t, b.reg()), "production:") != 2 {
		t.Errorf("kube.yaml:\n%s", slurpFile(t, b.reg()))
	}
}

// TestImportDryRun: a dry run reports what a real run would do and writes
// nothing, not even a backup.
func TestImportDryRun(t *testing.T) {
	files := exported(t)
	b := newLCWorld(t)
	b.put(t, b.reg(), []byte("schema: 1\nclusters:\n  - name: mine\n    kubeconfig: /k/mine.yaml\n    context: mine\n"))
	before := tree(t, b.cfg, b.state, filepath.Dir(b.backup))
	res, err := b.imp(t, files, true)
	if err != nil {
		t.Fatal(err)
	}
	if after := tree(t, b.cfg, b.state, filepath.Dir(b.backup)); after != before {
		t.Errorf("dry run wrote:\n%s\nwant\n%s", after, before)
	}
	for _, d := range []string{copiesDir(b.cfg), b.backup, filepath.Join(b.state, "kube")} {
		if _, err := os.Lstat(d); !os.IsNotExist(err) {
			t.Errorf("dry run made %s: %v", d, err)
		}
	}
	if c, _ := changeOf(res, "kubeconfig", "prod-eu kubeconfig"); c.Action != "add" {
		t.Errorf("copy change = %+v", c)
	}
	if c, _ := changeOf(res, "cluster", "dev-us"); c.Action != "add" {
		t.Errorf("dev-us change = %+v", c)
	}
	if !slices.Equal(res.BackedUp, []string{"kube.yaml"}) || len(res.Warnings) != 4 {
		t.Errorf("backed up %q warnings %q", res.BackedUp, res.Warnings)
	}
	real, err := b.imp(t, files, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(real.Changes, res.Changes) {
		t.Errorf("real run %+v\ndry run %+v", real.Changes, res.Changes)
	}
}

// TestImportFailureLeavesNothing: when kube.yaml cannot be changed (no backup
// folder, a broken local file) no copy is left behind and kube.yaml is as it
// was.
func TestImportFailureLeavesNothing(t *testing.T) {
	files := exported(t)
	t.Run("no backup folder", func(t *testing.T) {
		b := newLCWorld(t)
		b.backup = ""
		before := tree(t, b.cfg, b.state)
		if _, err := b.imp(t, files, false); err == nil {
			t.Fatal("import without a backup folder changed files")
		}
		if after := tree(t, b.cfg, b.state); after != before {
			t.Errorf("files changed:\n%s", after)
		}
		if _, err := os.Lstat(copiesDir(b.cfg)); !os.IsNotExist(err) {
			t.Errorf("the copies folder was made: %v", err)
		}
	})
	t.Run("broken local kube.yaml", func(t *testing.T) {
		b := newLCWorld(t)
		b.put(t, b.reg(), []byte("schema: 1\nclusters: [unclosed\n"))
		before := tree(t, b.cfg)
		if _, err := b.imp(t, files, false); err == nil {
			t.Fatal("import into a broken kube.yaml succeeded")
		}
		if after := tree(t, b.cfg); after != before {
			t.Errorf("files changed:\n%s", after)
		}
	})
}

// TestImportPolicyMerge: a global policy key this machine lacks is added, one
// it has is kept.
func TestImportPolicyMerge(t *testing.T) {
	files := exported(t)
	b := newLCWorld(t)
	b.put(t, b.reg(), []byte("schema: 1\npolicy:\n  drain: warn\n"))
	res, err := b.imp(t, files, false)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := changeOf(res, "policy", "policy drain"); c.Action != "keep" || c.Note != "kept your warn; bundle had block" {
		t.Errorf("change = %+v", c)
	}
	if mustLoad(t, b).Policy["drain"] != "warn" {
		t.Error("local policy overwritten")
	}
	if !bytes.Contains([]byte(slurpFile(t, b.reg())), []byte("name: dev-us")) {
		t.Error("clusters not imported")
	}
}

// TestImportRefusesGlobalConfig (B-CR-01): a new pointed entry whose path is
// ~/.kube/config on this machine is skipped with a warning, since kc --global
// turns that path into a link to another cluster's file; the rest of the
// bundle is imported.
func TestImportRefusesGlobalConfig(t *testing.T) {
	b := newLCWorld(t)
	b.withNames(t)
	writeRealConfig(t, b.home, kubeconfigBody("mine", "mine"), 0o600)
	payload := "schema: 1\nclusters:\n" +
		"  - name: mine\n    kubeconfig: ~/.kube/config\n    context: mine\n    server: https://api.mine.example.test\n    production: false\n" +
		"  - name: other\n    kubeconfig: ~/kc/other.yaml\n    context: other\n"
	res, err := b.imp(t, []protocol.PayloadFile{{Path: "kube.yaml", Mode: 0o600, Data: []byte(payload)}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := changeOf(res, "cluster", "mine"); c.Action != "skip" || c.Note != "it is ~/.kube/config, which kc --global replaces" {
		t.Errorf("mine change = %+v", c)
	}
	if c, _ := changeOf(res, "cluster", "other"); c.Action != "add" {
		t.Errorf("other change = %+v", c)
	}
	r := mustLoad(t, b)
	if _, ok := findCluster(r, "mine"); ok {
		t.Error("~/.kube/config was registered")
	}
	want := "mine: register a copy: kube add mine ~/.kube/config --copy"
	if !slices.Contains(res.Warnings, want) {
		t.Errorf("warnings = %q, want %q", res.Warnings, want)
	}
	for _, w := range res.Warnings {
		if len("import: kube: "+w) > 80 {
			t.Errorf("warning over 80 columns: %q", w)
		}
	}
}

// TestImportPolicyNeverRelaxes (B-WR-02): a bundle policy key this machine
// lacks is added only when it is as strict as what the guard does here now
// (the local global map, then the built-in table), for every call it would
// decide; a weaker one is skipped and reported. The same holds for the
// policy of a cluster the bundle adds.
func TestImportPolicyNeverRelaxes(t *testing.T) {
	b := newLCWorld(t)
	b.put(t, b.reg(), []byte("schema: 1\npolicy:\n  rollout: block\n"))
	payload := "schema: 1\npolicy:\n" +
		"  delete: allow\n  exec: warn\n  drain: block\n  port-forward: warn\n  get: confirm\n" +
		"  rollout restart: confirm\n  set: confirm\n  set image: allow\n" +
		"clusters:\n" +
		"  - name: lab\n    kubeconfig: ~/kc/lab.yaml\n    context: lab\n" +
		"    policy:\n      scale: allow\n      cordon: block\n"
	res, err := b.imp(t, []protocol.PayloadFile{{Path: "kube.yaml", Mode: 0o600, Data: []byte(payload)}}, false)
	if err != nil {
		t.Fatal(err)
	}
	for subject, action := range map[string]string{
		"policy delete": "skip", "policy exec": "skip", "policy drain": "add",
		"policy port-forward": "add", "policy get": "add",
		"policy rollout restart": "skip", "policy set": "add", "policy set image": "skip",
		"lab policy scale": "skip",
	} {
		if c, ok := changeOf(res, "policy", subject); !ok || c.Action != action {
			t.Errorf("%s: %+v, want %s", subject, c, action)
		}
	}
	if c, _ := changeOf(res, "policy", "policy delete"); c.Note != "weaker than confirm here; add it by hand if meant" {
		t.Errorf("note = %q", c.Note)
	}
	r := mustLoad(t, b)
	want := map[string]string{"rollout": "block", "drain": "block", "port-forward": "warn", "get": "confirm", "set": "confirm"}
	if len(r.Policy) != len(want) {
		t.Errorf("global policy = %v, want %v", r.Policy, want)
	}
	for k, v := range want {
		if r.Policy[k] != v {
			t.Errorf("global policy %s = %q, want %q", k, r.Policy[k], v)
		}
	}
	if lab, _ := findCluster(r, "lab"); len(lab.Policy) != 1 || lab.Policy["cordon"] != "block" {
		t.Errorf("lab policy = %v, want only cordon: block", lab.Policy)
	}
	wantWarn := []string{"some policy keys were not imported: they relax the guard here",
		"add them by hand if you mean them: my-workspace config edit kube"}
	for _, w := range wantWarn {
		if !slices.Contains(res.Warnings, w) {
			t.Errorf("warnings = %q, want %q", res.Warnings, w)
		}
	}
	for _, w := range res.Warnings {
		if len("import: kube: "+w) > 80 {
			t.Errorf("warning over 80 columns: %q", w)
		}
	}
}

// TestImportNonProdChecked (B-WR-03): a new pointed entry marked not
// production keeps that mark only when its file here selects the recorded
// server for its context; otherwise (missing file, another server, no such
// context, no recorded server, not a kubeconfig) it is imported as
// production with the prod off hint. A copied entry carries its own bytes.
func TestImportNonProdChecked(t *testing.T) {
	b := newLCWorld(t)
	b.withNames(t)
	b.put(t, filepath.Join(b.home, "kc", "same.yaml"), []byte(kubeconfigBody("same", "same")))
	b.put(t, filepath.Join(b.home, "kc", "moved.yaml"), []byte(strings.ReplaceAll(kubeconfigBody("moved", "moved"), "api.moved", "api.prod")))
	b.put(t, filepath.Join(b.home, "kc", "noctx.yaml"), []byte(kubeconfigBody("other", "other")))
	b.put(t, filepath.Join(b.home, "kc", "noserver.yaml"), []byte(kubeconfigBody("noserver", "noserver")))
	b.put(t, filepath.Join(b.home, "kc", "junk.yaml"), []byte("clusters: [unclosed\n"))
	entry := func(name, server string) string {
		e := "  - name: " + name + "\n    kubeconfig: ~/kc/" + name + ".yaml\n    context: " + name + "\n"
		if server != "" {
			e += "    server: " + server + "\n"
		}
		return e + "    production: false\n"
	}
	payload := "schema: 1\nclusters:\n" +
		entry("same", "https://api.same.example.test") +
		entry("moved", "https://api.moved.example.test") +
		entry("noctx", "https://api.noctx.example.test") +
		entry("noserver", "") +
		entry("junk", "https://api.junk.example.test") +
		entry("gone", "https://api.gone.example.test")
	res, err := b.imp(t, []protocol.PayloadFile{{Path: "kube.yaml", Mode: 0o600, Data: []byte(payload)}}, false)
	if err != nil {
		t.Fatal(err)
	}
	r := mustLoad(t, b)
	for name, prod := range map[string]bool{"same": false, "moved": true, "noctx": true, "noserver": true, "junk": true, "gone": true} {
		c, ok := findCluster(r, name)
		if !ok || c.IsProduction() != prod {
			t.Errorf("%s: found %v production %v, want %v", name, ok, c.IsProduction(), prod)
		}
		ch, _ := changeOf(res, "cluster", name)
		if wantNote := map[bool]string{true: "imported as production", false: ""}[prod]; ch.Action != "add" || ch.Note != wantNote {
			t.Errorf("%s change = %+v", name, ch)
		}
	}
	for _, want := range []string{
		"moved: imported as production: its file here has another server",
		"moved: once it is right: kube prod off moved",
		"gone: imported as production until its file is checked here",
		"gone: once it is right: kube prod off gone",
	} {
		if !slices.Contains(res.Warnings, want) {
			t.Errorf("warnings lack %q:\n%q", want, res.Warnings)
		}
	}
	for _, w := range res.Warnings {
		if len("import: kube: "+w) > 80 {
			t.Errorf("warning over 80 columns: %q", w)
		}
	}
	if strings.Count(slurpFile(t, b.reg()), "production: false") != 1 {
		t.Errorf("kube.yaml:\n%s", slurpFile(t, b.reg()))
	}
}

// TestImportCopyRace (B-IN-01): when a new copied entry's copy cannot be
// written because a file took its name after the merge looked, the import
// fails and leaves nothing: no entry labels a file the bundle never saw, and
// the copies it did write are removed.
func TestImportCopyRace(t *testing.T) {
	files := exported(t)
	b := newLCWorld(t)
	old := importCopyFn
	t.Cleanup(func() { importCopyFn = old })
	importCopyFn = func(cfgDir, name string, data []byte) (bool, error) {
		b.put(t, copyPath(cfgDir, name), []byte("someone else's file\n"))
		return false, nil
	}
	_, err := b.imp(t, files, false)
	if err == nil || !strings.Contains(err.Error(), "prod-eu's copy appeared meanwhile; import again") {
		t.Fatalf("err = %v", err)
	}
	if got := slurpFile(t, b.reg()); got != "" {
		t.Errorf("kube.yaml written:\n%s", got)
	}
	if got := slurpFile(t, copyPath(b.cfg, "prod-eu")); got != "someone else's file\n" {
		t.Errorf("the other file changed: %q", got)
	}
}
