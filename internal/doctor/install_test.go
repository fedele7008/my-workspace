package doctor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
	"my-workspace/internal/install"
)

// installChecks are the checks of the Install section.
func installChecks(cs []Check) []Check {
	var out []Check
	for _, c := range cs {
		if c.Section == "Install" {
			out = append(out, c)
		}
	}
	return out
}

func sha256Hex(body string) string {
	h := sha256.Sum256([]byte(body))
	return hex.EncodeToString(h[:])
}

// installed writes a core and add-on repo under the fixture's home, puts the
// core's folder on PATH and records both at version "test" (the fixture's core
// version).
func (f *fixture) installed() (core, repo string) {
	f.t.Helper()
	core = filepath.Join(f.home, ".local", "bin", "my-workspace")
	repo = filepath.Join(f.vars["MW_ADDON_DIR"], "my-workspace-repo")
	f.write(core, "#!/bin/sh\necho core\n", 0o755)
	f.write(repo, "#!/bin/sh\necho repo\n", 0o755)
	f.vars["PATH"] = f.bin + ":" + filepath.Dir(core)
	f.record(func(r *install.Record) {
		r.Core = &install.Component{Version: "test", Path: core, SHA256: sha256Hex("#!/bin/sh\necho core\n"), Source: install.SourceSelf}
		r.Addons = map[string]install.Component{
			"repo": {Version: "test", Path: repo, SHA256: sha256Hex("#!/bin/sh\necho repo\n"), Source: install.SourceEmbedded},
		}
	})
	return core, repo
}

func (f *fixture) record(fn func(*install.Record)) {
	f.t.Helper()
	if err := install.UpdateRecord(f.vars["MW_STATE_DIR"], func(r *install.Record) error { fn(r); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

func TestInstallSectionNoRecord(t *testing.T) {
	f := newFixture(t)
	cs := installChecks(f.run())
	if len(cs) != 1 || cs[0].Status != OK || cs[0].Message != "no install record (installed by hand or with an older version)" {
		t.Fatalf("checks = %+v", cs)
	}
}

func TestInstallSectionHealthy(t *testing.T) {
	f := newFixture(t)
	f.installed()
	cs := installChecks(f.run())
	if len(cs) == 0 {
		t.Fatal("no Install checks")
	}
	for _, c := range cs {
		if c.Status != OK {
			t.Errorf("not ok: %+v", c)
		}
	}
	if _, ok := find(cs, "core test at ~/.local/bin/my-workspace"); !ok {
		t.Errorf("no core line: %+v", cs)
	}
	if _, ok := find(cs, "add-on repo test at ~/addons/my-workspace-repo"); !ok {
		t.Errorf("no add-on line: %+v", cs)
	}
}

func TestInstallSectionProblems(t *testing.T) {
	t.Run("add-on missing", func(t *testing.T) {
		f := newFixture(t)
		_, repo := f.installed()
		if err := os.Remove(repo); err != nil {
			t.Fatal(err)
		}
		c, ok := find(installChecks(f.run()), "add-on repo")
		if !ok || c.Status != Error || c.Fix != "my-workspace addons install repo" || !strings.Contains(c.Message, "missing") {
			t.Errorf("check = %+v", c)
		}
	})
	t.Run("add-on changed", func(t *testing.T) {
		f := newFixture(t)
		_, repo := f.installed()
		f.write(repo, "#!/bin/sh\necho other\n", 0o755)
		c, ok := find(installChecks(f.run()), "add-on repo")
		if !ok || c.Status != Warn || c.Fix != "my-workspace addons install repo" || !strings.Contains(c.Message, "changed since it was installed") {
			t.Errorf("check = %+v", c)
		}
	})
	t.Run("core changed", func(t *testing.T) {
		f := newFixture(t)
		core, _ := f.installed()
		f.write(core, "#!/bin/sh\necho other\n", 0o755)
		c, ok := find(installChecks(f.run()), "changed since it was installed")
		if !ok || c.Status != Warn || c.Fix != "my-workspace install" {
			t.Errorf("check = %+v", c)
		}
	})
	t.Run("core version", func(t *testing.T) {
		f := newFixture(t)
		f.installed()
		f.record(func(r *install.Record) { r.Core.Version = "0.1.0" })
		c, ok := find(installChecks(f.run()), "installed.yaml records 0.1.0")
		if !ok || c.Status != Warn || c.Fix != "my-workspace install" || !strings.Contains(c.Message, "test") {
			t.Errorf("check = %+v", c)
		}
	})
	t.Run("newer schema", func(t *testing.T) {
		f := newFixture(t)
		f.write(install.RecordPath(f.vars["MW_STATE_DIR"]), "schema: 99\n", 0o600)
		cs := installChecks(f.run())
		if len(cs) != 1 || cs[0].Status != Warn || !strings.Contains(cs[0].Message, "installed.yaml") || cs[0].Fix == "" {
			t.Errorf("checks = %+v", cs)
		}
	})
	t.Run("not on PATH", func(t *testing.T) {
		f := newFixture(t)
		core, _ := f.installed()
		f.vars["PATH"] = f.bin
		f.vars["SHELL"] = "/usr/bin/fish"
		c, ok := find(installChecks(f.run()), "not on PATH")
		want := install.PathLine(dialect.Fish, filepath.Dir(core), f.home)
		if !ok || c.Status != Warn || c.Fix != want || want == "" {
			t.Errorf("check = %+v, want fix %q", c, want)
		}
	})
	t.Run("core missing", func(t *testing.T) {
		f := newFixture(t)
		core, _ := f.installed()
		if err := os.Remove(core); err != nil {
			t.Fatal(err)
		}
		c, ok := find(installChecks(f.run()), "missing")
		if !ok || c.Status != Error || c.Fix != "my-workspace install" {
			t.Errorf("check = %+v", c)
		}
	})
}

func TestInstallSectionJSON(t *testing.T) {
	f := newFixture(t)
	f.installed()
	var b bytes.Buffer
	if err := RenderJSON(&b, f.run()); err != nil {
		t.Fatal(err)
	}
	var got []Check
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range got {
		if c.Section == "Install" {
			n++
		}
	}
	if n == 0 {
		t.Errorf("no Install section in %s", b.String())
	}
}
