package portable

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"my-workspace/internal/bundle"
	"my-workspace/internal/paths"
)

// binContents builds the bundle contents of a bundle that carries programs, with
// the manifest's size and sha256 record of each (what bundle.Read returns).
func binContents(goos, goarch string, progs map[string]string) *bundle.Contents {
	c := &bundle.Contents{Files: map[string][]byte{}}
	b := &bundle.Binaries{OS: goos, Arch: goarch}
	for entry, body := range progs {
		sum := sha256.Sum256([]byte(body))
		c.Files[entry] = []byte(body)
		c.Manifest.Files = append(c.Manifest.Files, bundle.File{Path: entry, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])})
		b.Files = append(b.Files, entry)
	}
	c.Manifest.Binaries = b
	return c
}

func results(rs []BinaryResult) map[string]BinaryResult {
	m := map[string]BinaryResult{}
	for _, r := range rs {
		m[r.Name] = r
	}
	return m
}

// TestInstallBinaries pins the install rules of D-04 and D-24: nothing for
// another OS or CPU, nothing whose checksum does not match, nothing over an
// installed program, mode 0755, no temporary file left, and nothing at all with a
// dry run.
func TestInstallBinaries(t *testing.T) {
	progs := map[string]string{
		"bin/my-workspace":      "core bytes",
		"bin/my-workspace-repo": "repo bytes",
	}
	setup := func(t *testing.T) (home string, dirs paths.Dirs) {
		home = t.TempDir()
		return home, paths.Dirs{Addon: filepath.Join(home, "addons")}
	}

	t.Run("no programs in the bundle", func(t *testing.T) {
		home, dirs := setup(t)
		got, err := InstallBinaries(&bundle.Contents{}, dirs, home, false)
		if err != nil || got != nil {
			t.Fatalf("InstallBinaries = %v, %v; want nil, nil", got, err)
		}
	})

	t.Run("another cpu or os installs nothing", func(t *testing.T) {
		for _, tc := range [][2]string{{runtime.GOOS, "riscv64"}, {"plan9", runtime.GOARCH}} {
			home, dirs := setup(t)
			got, err := InstallBinaries(binContents(tc[0], tc[1], progs), dirs, home, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Action != "refuse" || got[0].Name != "" {
				t.Fatalf("results = %+v, want one refusal for the whole bundle", got)
			}
			want := "the bundle's programs are for " + tc[0] + "/" + tc[1] + "; this machine is " + runtime.GOOS + "/" + runtime.GOARCH +
				"; install my-workspace and its add-ons for this machine instead"
			if got[0].Note != want {
				t.Errorf("note = %q, want %q", got[0].Note, want)
			}
			for _, rel := range []string{"addons", ".local"} {
				if _, err := os.Lstat(filepath.Join(home, rel)); err == nil {
					t.Errorf("%s was created for programs of another platform", rel)
				}
			}
		}
	})

	t.Run("a program that does not match the manifest is refused and not written", func(t *testing.T) {
		home, dirs := setup(t)
		c := binContents(runtime.GOOS, runtime.GOARCH, progs)
		c.Files["bin/my-workspace-repo"] = []byte("tampered!!")
		got, err := InstallBinaries(c, dirs, home, false)
		if err != nil {
			t.Fatal(err)
		}
		r := results(got)
		if r["my-workspace-repo"].Action != "refuse" || r["my-workspace-repo"].Note != "checksum mismatch" {
			t.Errorf("repo result = %+v, want refuse: checksum mismatch", r["my-workspace-repo"])
		}
		if r["my-workspace"].Action != "install" {
			t.Errorf("core result = %+v; a good program is still installed", r["my-workspace"])
		}
		if _, err := os.Lstat(filepath.Join(dirs.Addon, "my-workspace-repo")); err == nil {
			t.Errorf("the tampered program was written")
		}
	})

	t.Run("an absent program is installed with mode 0755 and no temporary file", func(t *testing.T) {
		home, dirs := setup(t)
		got, err := InstallBinaries(binContents(runtime.GOOS, runtime.GOARCH, progs), dirs, home, false)
		if err != nil {
			t.Fatal(err)
		}
		r := results(got)
		if r["my-workspace"].Action != "install" || r["my-workspace-repo"].Action != "install" {
			t.Fatalf("results = %+v, want two installs", got)
		}
		for path, want := range map[string]string{
			filepath.Join(dirs.Addon, "my-workspace-repo"):       "repo bytes",
			filepath.Join(home, ".local", "bin", "my-workspace"): "core bytes",
		} {
			data, err := os.ReadFile(path)
			if err != nil || string(data) != want {
				t.Errorf("%s = %q, %v; want %q", path, data, err, want)
			}
			if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o755 {
				t.Errorf("%s mode = %v, want 0755", path, fi.Mode().Perm())
			}
			if n := names(t, filepath.Dir(path)); len(n) != 1 {
				t.Errorf("%s holds %v, want only the program (no temporary file)", filepath.Dir(path), n)
			}
		}
	})

	t.Run("an installed program is never replaced", func(t *testing.T) {
		home, dirs := setup(t)
		if err := os.MkdirAll(dirs.Addon, 0o755); err != nil {
			t.Fatal(err)
		}
		repo := filepath.Join(dirs.Addon, "my-workspace-repo")
		core := filepath.Join(home, ".local", "bin", "my-workspace")
		if err := os.MkdirAll(filepath.Dir(core), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(repo, []byte("my own repo"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(core, []byte("core bytes"), 0o700); err != nil { // equal to the bundle's
			t.Fatal(err)
		}
		got, err := InstallBinaries(binContents(runtime.GOOS, runtime.GOARCH, progs), dirs, home, false)
		if err != nil {
			t.Fatal(err)
		}
		r := results(got)
		if r["my-workspace-repo"].Action != "keep" || r["my-workspace-repo"].Note != "kept your installed my-workspace-repo (differs from the bundle)" {
			t.Errorf("repo result = %+v, want keep with the note", r["my-workspace-repo"])
		}
		if r["my-workspace"].Action != "same" {
			t.Errorf("core result = %+v, want same", r["my-workspace"])
		}
		for path, want := range map[string]string{repo: "my own repo", core: "core bytes"} {
			data, _ := os.ReadFile(path)
			fi, _ := os.Stat(path)
			if string(data) != want || fi.Mode().Perm() != 0o700 {
				t.Errorf("%s = %q mode %v; it must be untouched", path, data, fi.Mode().Perm())
			}
			if n := names(t, filepath.Dir(path)); len(n) != 1 {
				t.Errorf("%s holds %v, want no temporary file", filepath.Dir(path), n)
			}
		}
	})

	t.Run("a dangling link in the way is kept, not written through", func(t *testing.T) {
		home, dirs := setup(t)
		if err := os.MkdirAll(dirs.Addon, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dirs.Addon, "my-workspace-repo")
		if err := os.Symlink(filepath.Join(home, "nowhere"), link); err != nil {
			t.Fatal(err)
		}
		got, err := InstallBinaries(binContents(runtime.GOOS, runtime.GOARCH, progs), dirs, home, false)
		if err != nil {
			t.Fatal(err)
		}
		if results(got)["my-workspace-repo"].Action != "keep" {
			t.Errorf("results = %+v, want keep for the link", got)
		}
		if _, err := os.Stat(filepath.Join(home, "nowhere")); err == nil {
			t.Errorf("the program was written through the link")
		}
	})

	t.Run("a dry run reports and writes nothing", func(t *testing.T) {
		home, dirs := setup(t)
		got, err := InstallBinaries(binContents(runtime.GOOS, runtime.GOARCH, progs), dirs, home, true)
		if err != nil {
			t.Fatal(err)
		}
		r := results(got)
		if r["my-workspace"].Action != "install" || r["my-workspace-repo"].Action != "install" {
			t.Errorf("results = %+v, want two installs reported", got)
		}
		if n := names(t, home); len(n) != 0 {
			t.Errorf("a dry run created %v", n)
		}
	})

	t.Run("hold: a program allow refuses is not written, the others are", func(t *testing.T) {
		home, dirs := setup(t)
		allowCore := func(file string) bool { return file == "my-workspace" }
		got, err := installBinaries(binContents(runtime.GOOS, runtime.GOARCH, map[string]string{
			"bin/my-workspace":   "core bytes",
			"bin/my-workspace-x": "x bytes",
		}), dirs, home, false, allowCore)
		if err != nil {
			t.Fatal(err)
		}
		r := results(got)
		if r["my-workspace-x"].Action != "hold" || r["my-workspace-x"].Note != "" {
			t.Errorf("x result = %+v, want hold with no note", r["my-workspace-x"])
		}
		if r["my-workspace"].Action != "install" {
			t.Errorf("core result = %+v, want install", r["my-workspace"])
		}
		if _, err := os.Lstat(filepath.Join(dirs.Addon, "my-workspace-x")); err == nil {
			t.Errorf("the held program was written")
		}
		if ents, err := os.ReadDir(dirs.Addon); err == nil && len(ents) != 0 {
			t.Errorf("the add-on folder holds %d entries, want none (no temporary file either)", len(ents))
		}
		if _, err := os.Stat(filepath.Join(home, ".local", "bin", "my-workspace")); err != nil {
			t.Errorf("the core was not installed: %v", err)
		}
		// A dry run holds the same program.
		got, err = installBinaries(binContents(runtime.GOOS, runtime.GOARCH, map[string]string{"bin/my-workspace-x": "x bytes"}), dirs, home, true, allowCore)
		if err != nil || results(got)["my-workspace-x"].Action != "hold" {
			t.Errorf("dry run results = %+v, %v; want hold", got, err)
		}
	})
}

// TestPackBinaries: entries are named bin/my-workspace and bin/my-workspace-<name>
// in sorted order with this machine's platform recorded, and a program past the
// bundle's cap is refused without being read.
func TestPackBinaries(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	core := write("core", "core bytes")

	t.Run("sorted entries and the platform", func(t *testing.T) {
		entries, bins, err := PackBinaries(core, map[string]string{
			"repo": write("r", "repo bytes"), "kube": write("k", "kube bytes"),
		})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range entries {
			got = append(got, e.Path)
		}
		want := []string{"bin/my-workspace", "bin/my-workspace-kube", "bin/my-workspace-repo"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("entries = %v, want %v", got, want)
		}
		if !bytes.Equal(entries[2].Data, []byte("repo bytes")) {
			t.Errorf("repo entry holds %q", entries[2].Data)
		}
		if bins.OS != runtime.GOOS || bins.Arch != runtime.GOARCH || strings.Join(bins.Files, ",") != strings.Join(want, ",") {
			t.Errorf("binaries = %+v", bins)
		}
	})

	t.Run("a program over 128 MiB is refused", func(t *testing.T) {
		big := filepath.Join(dir, "big")
		f, err := os.Create(big)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(bundle.MaxProgramBytes + 1); err != nil { // sparse
			t.Fatal(err)
		}
		f.Close()
		_, _, err = PackBinaries(core, map[string]string{"huge": big})
		if err == nil || !strings.Contains(err.Error(), "larger than 128 MiB") {
			t.Fatalf("err = %v, want a refusal naming 128 MiB", err)
		}
		_, _, err = PackBinaries(big, nil)
		if err == nil || !strings.Contains(err.Error(), "larger than 128 MiB") {
			t.Fatalf("a core over the cap: err = %v", err)
		}
	})

	t.Run("a missing program is an error", func(t *testing.T) {
		if _, _, err := PackBinaries(filepath.Join(dir, "absent"), nil); err == nil {
			t.Fatal("want an error")
		}
	})
}
