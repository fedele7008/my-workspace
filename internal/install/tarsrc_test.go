package install

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// tarEntry is one entry of a test release tarball. A nil body with a
// regular-file header writes size zero; noData writes the header only, so a
// header can claim a size whose bytes never follow.
type tarEntry struct {
	hdr    tar.Header
	body   string
	noData bool
}

func reg(name, body string) tarEntry {
	return tarEntry{hdr: tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}, body: body}
}

func dirEntry(name string) tarEntry {
	return tarEntry{hdr: tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o755}}
}

// writeTarball writes entries as a .tar.gz in a fresh temp dir and returns its
// path. A header-only entry ends the archive right after its header (the gzip
// stream is closed without the tar trailer), as a hostile file could.
func writeTarball(t *testing.T, entries ...tarEntry) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "release.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	truncated := false
	for _, e := range entries {
		h := e.hdr
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatalf("WriteHeader %q: %v", h.Name, err)
		}
		if e.noData {
			truncated = true
			break
		}
		if e.body != "" {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("Write %q: %v", h.Name, err)
			}
		}
	}
	if !truncated {
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// dirFiles lists dst as name -> content.
func dirFiles(t *testing.T, dst string) map[string]string {
	t.Helper()
	ents, err := os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(dst, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	k := make([]string, 0, len(m))
	for n := range m {
		k = append(k, n)
	}
	sort.Strings(k)
	return k
}

// TestExtractFlat (T-04.2-10): a tarball made with `tar -C <dir> .` extracts
// its release files under their own names, with or without the ./ prefix, as
// 0600 regular files. A file that is not a release file is skipped.
func TestExtractFlat(t *testing.T) {
	arc := writeTarball(t,
		dirEntry("./"),
		reg("./checksums.txt", "sums\n"),
		reg("manifest.json", "{}\n"),
		reg("./README", "not a release file\n"),
	)
	dst := t.TempDir()
	if err := extractRelease(arc, dst); err != nil {
		t.Fatalf("extractRelease: %v", err)
	}
	got := dirFiles(t, dst)
	want := map[string]string{"checksums.txt": "sums\n", "manifest.json": "{}\n"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("extracted %v, want %v", got, want)
	}
	fi, err := os.Lstat(filepath.Join(dst, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("checksums.txt mode %v, want a 0600 regular file", fi.Mode())
	}
}

// TestExtractTopDir: a tarball of the release folder itself extracts with the
// folder stripped.
func TestExtractTopDir(t *testing.T) {
	arc := writeTarball(t,
		dirEntry("rel/"),
		reg("rel/checksums.txt", "sums\n"),
		reg("rel/my-workspace_linux_amd64", "core"),
	)
	dst := t.TempDir()
	if err := extractRelease(arc, dst); err != nil {
		t.Fatalf("extractRelease: %v", err)
	}
	got := dirFiles(t, dst)
	if k := sortedKeys(got); fmt.Sprint(k) != "[checksums.txt my-workspace_linux_amd64]" {
		t.Fatalf("extracted %v", k)
	}
	if got["my-workspace_linux_amd64"] != "core" {
		t.Fatalf("core content %q", got["my-workspace_linux_amd64"])
	}
}

// TestExtractRefusals (T-04.2-10): traversal, absolute names, depth, links,
// devices, duplicates and two top folders are each refused, the error names the
// entry, and dst stays empty.
func TestExtractRefusals(t *testing.T) {
	ok := reg("./checksums.txt", "sums\n")
	cases := []struct {
		name    string
		entries []tarEntry
		entry   string
	}{
		{"dotdot", []tarEntry{ok, reg("../x", "x")}, "../x"},
		{"dotdot-inner", []tarEntry{reg("rel/../manifest.json", "x")}, "rel/../manifest.json"},
		{"absolute", []tarEntry{ok, reg("/etc/x", "x")}, "/etc/x"},
		{"deep", []tarEntry{reg("a/b/c", "x")}, "a/b/c"},
		{"deep-dir", []tarEntry{dirEntry("rel/"), dirEntry("rel/sub/")}, "rel/sub/"},
		{"symlink", []tarEntry{ok, {hdr: tar.Header{Name: "./manifest.json", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}}}, "./manifest.json"},
		{"hardlink", []tarEntry{ok, {hdr: tar.Header{Name: "./manifest.json", Typeflag: tar.TypeLink, Linkname: "./checksums.txt"}}}, "./manifest.json"},
		{"chardev", []tarEntry{ok, {hdr: tar.Header{Name: "./manifest.json", Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 3}}}, "./manifest.json"},
		{"fifo", []tarEntry{ok, {hdr: tar.Header{Name: "./manifest.json", Typeflag: tar.TypeFifo}}}, "./manifest.json"},
		{"duplicate", []tarEntry{ok, reg("checksums.txt", "other\n")}, "checksums.txt"},
		{"two-tops", []tarEntry{reg("a/checksums.txt", "x"), reg("b/manifest.json", "y")}, "b/manifest.json"},
		{"flat-and-top", []tarEntry{ok, reg("rel/manifest.json", "y")}, "rel/manifest.json"},
		{"control-char", []tarEntry{reg("./check\nsums.txt", "x")}, "./check"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			arc := writeTarball(t, c.entries...)
			dst := t.TempDir()
			err := extractRelease(arc, dst)
			if err == nil {
				t.Fatalf("extractRelease accepted the %s archive", c.name)
			}
			if !strings.Contains(err.Error(), c.entry) {
				t.Errorf("error %q does not name entry %q", err, c.entry)
			}
			if strings.ContainsRune(err.Error(), '\n') {
				t.Errorf("error carries a raw newline: %q", err)
			}
			if got := dirFiles(t, dst); len(got) != 0 {
				t.Errorf("dst holds %v after a refusal", sortedKeys(got))
			}
		})
	}
}

// TestExtractCaps (T-04.2-11): more than 256 entries, one entry over 128 MiB
// (only its header is written) and a total over the total cap are refused.
// The total cap is lowered for the test; its real value is checked as well.
func TestExtractCaps(t *testing.T) {
	if tarMaxEntries != 256 || tarMaxEntryBytes != 128<<20 || tarMaxTotal != 1<<30 {
		t.Fatalf("caps are %d entries, %d per entry, %d total; want 256, 128 MiB, 1 GiB",
			tarMaxEntries, tarMaxEntryBytes, tarMaxTotal)
	}

	t.Run("entries", func(t *testing.T) {
		var es []tarEntry
		for i := 0; i <= 256; i++ {
			es = append(es, reg(fmt.Sprintf("./f%03d", i), ""))
		}
		dst := t.TempDir()
		err := extractRelease(writeTarball(t, es...), dst)
		if err == nil || !strings.Contains(err.Error(), "256") {
			t.Fatalf("257 entries: err = %v, want a refusal naming the 256-entry cap", err)
		}
		if got := dirFiles(t, dst); len(got) != 0 {
			t.Errorf("dst holds %v", sortedKeys(got))
		}
	})

	t.Run("entry-size", func(t *testing.T) {
		big := tarEntry{hdr: tar.Header{Name: "./my-workspace_linux_amd64", Typeflag: tar.TypeReg, Mode: 0o755, Size: 128<<20 + 1}, noData: true}
		dst := t.TempDir()
		err := extractRelease(writeTarball(t, reg("./checksums.txt", "s\n"), big), dst)
		if err == nil || !strings.Contains(err.Error(), "128 MiB") {
			t.Fatalf("oversized entry: err = %v, want a refusal naming the 128 MiB cap", err)
		}
		if got := dirFiles(t, dst); len(got) != 0 {
			t.Errorf("dst holds %v", sortedKeys(got))
		}
	})

	t.Run("total", func(t *testing.T) {
		old := tarMaxTotal
		tarMaxTotal = 1000
		t.Cleanup(func() { tarMaxTotal = old })
		body := strings.Repeat("x", 400)
		dst := t.TempDir()
		err := extractRelease(writeTarball(t,
			reg("./checksums.txt", body), reg("./manifest.json", body), reg("./install.sh", body)), dst)
		if err == nil || !strings.Contains(err.Error(), "total") {
			t.Fatalf("over total: err = %v, want a refusal naming the total cap", err)
		}
		if got := dirFiles(t, dst); len(got) != 0 {
			t.Errorf("dst holds %v", sortedKeys(got))
		}
	})
}
