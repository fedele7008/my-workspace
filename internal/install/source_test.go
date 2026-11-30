package install

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestResolveSourcePrecedence (D-03): --from beats MW_INSTALL_SOURCE beats
// core.install_source beats the built-in default; values are trimmed; with none
// of them the error says how to set one.
func TestResolveSourcePrecedence(t *testing.T) {
	old := DefaultSource
	t.Cleanup(func() { DefaultSource = old })
	DefaultSource = "https://default.example/r/v{version}"

	cases := []struct {
		flag, env, cfg string
		spec, origin   string
	}{
		{"/f", "/e", "/c", "/f", "--from"},
		{"  /f  ", "/e", "/c", "/f", "--from"},
		{"", "/e", "/c", "/e", "MW_INSTALL_SOURCE"},
		{" ", " /e\t", "/c", "/e", "MW_INSTALL_SOURCE"},
		{"", "", "/c", "/c", "core.install_source"},
		{"", "", "", "https://default.example/r/v{version}", "built-in default"},
	}
	for _, c := range cases {
		spec, origin, err := ResolveSource(c.flag, c.env, c.cfg)
		if err != nil || spec != c.spec || origin != c.origin {
			t.Errorf("ResolveSource(%q, %q, %q) = %q, %q, %v; want %q, %q",
				c.flag, c.env, c.cfg, spec, origin, err, c.spec, c.origin)
		}
	}

	DefaultSource = ""
	_, _, err := ResolveSource("", " ", "")
	if !errors.Is(err, ErrNoSource) {
		t.Fatalf("no source: err = %v, want ErrNoSource", err)
	}
	for _, w := range []string{"--from", "MW_INSTALL_SOURCE", "core.install_source"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("ErrNoSource %q does not mention %s", err, w)
		}
	}
	if len(err.Error()) > 72 {
		t.Errorf("ErrNoSource is %d characters; keep it short enough for 80 columns with a prefix", len(err.Error()))
	}
}

// stubGet replaces the HTTP getter and records the URLs asked for.
func stubGet(t *testing.T, body string) *[]string {
	t.Helper()
	var urls []string
	old := httpGet
	httpGet = func(_ context.Context, rawURL string, _ int64) (io.ReadCloser, error) {
		urls = append(urls, rawURL)
		return io.NopCloser(strings.NewReader(body)), nil
	}
	t.Cleanup(func() { httpGet = old })
	return &urls
}

// TestParseSourceURL (D-03, D-22): {version} is replaced; Open asks for
// base/name; a bad version, a non-release name and an unsupported scheme are
// refused; http:// is accepted for loopback hosts only.
func TestParseSourceURL(t *testing.T) {
	urls := stubGet(t, "x")
	ctx := context.Background()

	src, err := ParseSource("https://h/r/download/v{version}", "1.2.0")
	if err != nil {
		t.Fatalf("ParseSource: %v", err)
	}
	defer src.Close()
	rc, err := src.Open(ctx, ChecksumsFile, MaxMetaBytes)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	rc.Close()
	if got := strings.Join(*urls, " "); got != "https://h/r/download/v1.2.0/checksums.txt" {
		t.Fatalf("requested %q", got)
	}
	if src.String() != "https://h/r/download/v1.2.0" {
		t.Errorf("String() = %q", src.String())
	}

	// A trailing slash is not doubled.
	src2, err := ParseSource("https://h/mirror/", "")
	if err != nil {
		t.Fatalf("ParseSource trailing slash: %v", err)
	}
	*urls = nil
	if rc, err := src2.Open(ctx, CoreAsset("amd64"), MaxBinaryBytes); err != nil {
		t.Fatalf("Open: %v", err)
	} else {
		rc.Close()
	}
	if got := strings.Join(*urls, " "); got != "https://h/mirror/my-workspace_linux_amd64" {
		t.Fatalf("requested %q", got)
	}

	for _, bad := range []string{"../x", "1.2.0/../../y", "", "a b"} {
		if _, err := ParseSource("https://h/r/v{version}", bad); err == nil {
			t.Errorf("version %q accepted", bad)
		}
	}
	for _, name := range []string{"../checksums.txt", "a/b", "..", "index.html", ""} {
		if _, err := src.Open(ctx, name, MaxMetaBytes); err == nil {
			t.Errorf("Open(%q) accepted", name)
		}
	}
	// Plain http:// is for loopback only (A-WR-02): on any other network a
	// consistent set of checksums and binary is trivially forged.
	for _, ok := range []string{"http://127.0.0.1:8080/rel", "http://localhost/rel", "http://LOCALHOST:9/rel",
		"http://[::1]:8080/rel", "http://127.1.2.3/rel"} {
		if s, err := ParseSource(ok, ""); err != nil {
			t.Errorf("loopback %s refused: %v", ok, err)
		} else {
			s.Close()
		}
	}
	for _, bad := range []string{"http://lan.example/rel", "http://10.0.0.5/rel", "HTTP://mirror.corp/rel",
		"http://localhost.evil.example/rel", "http://127.0.0.1.evil.example/rel", "http://0.0.0.0/rel",
		"http://[::]/rel"} {
		_, err := ParseSource(bad, "")
		if err == nil {
			t.Errorf("plain http %s accepted", bad)
			continue
		}
		if !strings.Contains(err.Error(), "only allowed for localhost") || len(err.Error()) > 66 {
			t.Errorf("%s: message %q", bad, err)
		}
	}
	for _, bad := range []string{"ftp://h/r", "https://", "https://h/r?x=1", "https://h/r#f", "https://h/r\nx"} {
		if _, err := ParseSource(bad, "1.0.0"); err == nil {
			t.Errorf("ParseSource(%q) accepted", bad)
		}
	}
}

// writeRelease fills dir with the given release files.
func writeRelease(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readOpen(t *testing.T, src Source, name string, max int64) (string, error) {
	t.Helper()
	rc, err := src.Open(context.Background(), name, max)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	return string(b), err
}

// TestParseSourceDir (D-03, D-22): absolute and relative folders open regular
// files; a name with / or .., a symlink pointing outside, a FIFO and a file
// over the cap are refused.
func TestParseSourceDir(t *testing.T) {
	base := t.TempDir()
	rel := filepath.Join(base, "rel")
	if err := os.Mkdir(rel, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRelease(t, rel, map[string]string{ChecksumsFile: "sums\n", ManifestFile: "{}\n"})
	outside := filepath.Join(base, "secret")
	writeRelease(t, base, map[string]string{"secret": "outside\n"})
	if err := os.Symlink(outside, filepath.Join(rel, InstallScript)); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(rel, CoreAsset("amd64")), 0o644); err != nil {
		t.Fatal(err)
	}

	src, err := ParseSource(rel, "1.0.0")
	if err != nil {
		t.Fatalf("ParseSource(abs dir): %v", err)
	}
	defer src.Close()
	if src.String() != "dir:"+rel {
		t.Errorf("String() = %q, want dir:%s", src.String(), rel)
	}
	if got, err := readOpen(t, src, ChecksumsFile, MaxMetaBytes); err != nil || got != "sums\n" {
		t.Fatalf("Open checksums.txt = %q, %v", got, err)
	}

	t.Chdir(base)
	srcRel, err := ParseSource("rel", "")
	if err != nil {
		t.Fatalf("ParseSource(relative dir): %v", err)
	}
	defer srcRel.Close()
	if got, err := readOpen(t, srcRel, ManifestFile, MaxMetaBytes); err != nil || got != "{}\n" {
		t.Fatalf("relative Open manifest.json = %q, %v", got, err)
	}
	if !strings.HasPrefix(srcRel.String(), "dir:/") {
		t.Errorf("relative dir String() = %q, want an absolute dir: form", srcRel.String())
	}

	for _, name := range []string{"../secret", "a/" + ChecksumsFile, "..", "secret"} {
		if _, err := readOpen(t, src, name, MaxMetaBytes); err == nil {
			t.Errorf("Open(%q) accepted", name)
		}
	}
	if _, err := readOpen(t, src, InstallScript, MaxMetaBytes); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("symlink entry: err = %v, want a not-a-regular-file refusal", err)
	}
	if _, err := readOpen(t, src, CoreAsset("amd64"), MaxBinaryBytes); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("FIFO entry: err = %v, want a not-a-regular-file refusal", err)
	}
	if _, err := readOpen(t, src, CoreAsset("arm64"), MaxBinaryBytes); err == nil {
		t.Error("missing file accepted")
	}
	if _, err := readOpen(t, src, ChecksumsFile, 3); err == nil || !strings.Contains(err.Error(), "3 bytes") {
		t.Errorf("over the cap: err = %v, want a refusal naming the cap", err)
	}

	if _, err := ParseSource(filepath.Join(base, "missing"), ""); err == nil {
		t.Error("a missing folder was accepted")
	}
	if _, err := ParseSource(outside, ""); err == nil {
		t.Error("a plain file that is not a .tar.gz was accepted")
	}
}

// TestParseSourceFile (adopted open question 4): a .tar.gz of a release folder
// opens like a folder, also as file://; it is extracted only on first use into a
// private 0700 temp dir that Close removes.
func TestParseSourceFile(t *testing.T) {
	arc := writeTarball(t, dirEntry("rel/"), reg("rel/checksums.txt", "sums\n"), reg("rel/manifest.json", "{}\n"))

	for _, spec := range []string{arc, "file://" + arc, "file:" + arc} {
		src, err := ParseSource(spec, "1.0.0")
		if err != nil {
			t.Fatalf("ParseSource(%q): %v", spec, err)
		}
		fs, ok := src.(*fileSource)
		if !ok {
			t.Fatalf("ParseSource(%q) is %T, want *fileSource", spec, src)
		}
		if src.String() != "file:"+arc {
			t.Errorf("String() = %q, want file:%s", src.String(), arc)
		}
		if fs.tmp != "" {
			t.Fatalf("extracted before first use into %s", fs.tmp)
		}
		if got, err := readOpen(t, src, ManifestFile, MaxMetaBytes); err != nil || got != "{}\n" {
			t.Fatalf("Open manifest.json = %q, %v", got, err)
		}
		fi, err := os.Stat(fs.tmp)
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("temp dir %s: %v, mode %v; want 0700", fs.tmp, err, fi.Mode())
		}
		if got, err := readOpen(t, src, ChecksumsFile, MaxMetaBytes); err != nil || got != "sums\n" {
			t.Fatalf("Open checksums.txt = %q, %v", got, err)
		}
		tmp := fs.tmp
		if err := src.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
			t.Fatalf("temp dir %s still there after Close (%v)", tmp, err)
		}
	}

	// A bad archive fails on Open and leaves no temp dir behind.
	bad := writeTarball(t, reg("../x", "x"))
	src, err := ParseSource(bad, "")
	if err != nil {
		t.Fatalf("ParseSource(bad): %v", err)
	}
	if _, err := readOpen(t, src, ChecksumsFile, MaxMetaBytes); err == nil {
		t.Fatal("a traversal archive was opened")
	}
	if fs := src.(*fileSource); fs.tmp != "" {
		t.Errorf("temp dir %s kept after a refused archive", fs.tmp)
	}
	src.Close()
}

// TestSourceString (T-04.2-12): a URL with user:password shows no credentials
// and the request carries none either.
func TestSourceString(t *testing.T) {
	urls := stubGet(t, "x")
	src, err := ParseSource("https://user:s3cret@mirror.example/rel/{version}", "2.0.0")
	if err != nil {
		t.Fatalf("ParseSource: %v", err)
	}
	if s := src.String(); strings.Contains(s, "s3cret") || strings.Contains(s, "user") || s != "https://mirror.example/rel/2.0.0" {
		t.Errorf("String() = %q", s)
	}
	if rc, err := src.Open(context.Background(), ManifestFile, MaxMetaBytes); err != nil {
		t.Fatal(err)
	} else {
		rc.Close()
	}
	if got := strings.Join(*urls, " "); strings.Contains(got, "s3cret") || strings.Contains(got, "@") {
		t.Errorf("request URL %q carries credentials", got)
	}
	if _, err := ParseSource("https://user:s3cret@h/r\x00", ""); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("bad URL: err = %v (must be refused without echoing it)", err)
	}
}
