package shelltest

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rogpeppe/go-internal/testscript"

	"my-workspace/internal/install"
	"my-workspace/pkg/protocol"
)

// Release fixture commands (Phase 04.2 plan 07). They live in a _test.go file,
// so they are compiled only into the shelltest binary and never into a shipped
// binary (T-04.2-21).

// serveLog is the file, under the script's $WORK, that serve appends each
// request path to.
const serveLog = "serve.log"

// mkreleaseReleased is the fixed release time mkrelease writes, so the same
// folder always gives the same manifest.json.
const mkreleaseReleased = "2026-01-01T00:00:00Z"

// addonAssetRE splits an add-on asset name into name, version and arch.
var addonAssetRE = regexp.MustCompile(`^my-workspace-([a-z][a-z0-9-]{0,31})_([0-9A-Za-z.+-]{1,64})_linux_(amd64|arm64)$`)

// cmdServe implements `serve <dir> [VAR]`: it serves <dir> (relative to the
// script's $WORK) over HTTP on a 127.0.0.1 port and exports the base URL, with
// no trailing slash, as VAR (default MIRROR). Each request path is appended as
// one line to $WORK/serve.log. The server stops when the script ends. The lanes
// run with --network none; loopback is all a script needs.
func cmdServe(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! serve")
	}
	if len(args) < 1 || len(args) > 2 {
		ts.Fatalf("usage: serve <dir> [VAR]")
	}
	dir := ts.MkAbs(args[0])
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		ts.Fatalf("serve: %s is not a directory", args[0])
	}
	name := "MIRROR"
	if len(args) == 2 {
		name = args[1]
	}
	logPath := filepath.Join(ts.Getenv("WORK"), serveLog)
	var mu sync.Mutex
	files := http.FileServer(http.Dir(dir))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644); err == nil {
			fmt.Fprintln(f, r.URL.Path)
			f.Close()
		}
		mu.Unlock()
		files.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		ts.Fatalf("serve: %v", err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	ts.Defer(func() { _ = srv.Close() })
	ts.Setenv(name, "http://"+ln.Addr().String())
}

// cmdCorrupt implements `corrupt <file>`: it flips every bit of the byte in the
// middle of <file> (relative to $WORK), so the size stays and the sha256 no
// longer matches. An empty file is refused.
func cmdCorrupt(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! corrupt")
	}
	if len(args) != 1 {
		ts.Fatalf("usage: corrupt <file>")
	}
	p := ts.MkAbs(args[0])
	b, err := os.ReadFile(p)
	if err != nil {
		ts.Fatalf("corrupt: %v", err)
	}
	if len(b) == 0 {
		ts.Fatalf("corrupt: %s is empty", args[0])
	}
	b[len(b)/2] ^= 0xff
	if err := os.WriteFile(p, b, 0o644); err != nil {
		ts.Fatalf("corrupt: %v", err)
	}
}

// cmdMkrelease implements `mkrelease [-protocol N] <dir> <version>`: it writes
// <dir>/checksums.txt and <dir>/manifest.json for a hand-made release folder.
// checksums.txt lists every regular file whose name is a release asset name
// (install.AssetNameRE), sorted, in the GoReleaser format. manifest.json
// (schema 1, <version>, protocol N or protocol.Version) describes the files for
// the lane's own arch: the core when present and each add-on at the version its
// file name carries, with min_core <version>. A foreign-arch asset is listed in
// checksums.txt but not described, so a script can build a mixed folder.
func cmdMkrelease(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! mkrelease")
	}
	proto := protocol.Version
	if len(args) >= 2 && args[0] == "-protocol" {
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 {
			ts.Fatalf("mkrelease: -protocol %q is not a positive number", args[1])
		}
		proto = n
		args = args[2:]
	}
	if len(args) != 2 {
		ts.Fatalf("usage: mkrelease [-protocol N] <dir> <version>")
	}
	if err := mkrelease(ts.MkAbs(args[0]), args[1], proto, runtime.GOARCH); err != nil {
		ts.Fatalf("mkrelease: %v", err)
	}
}

// mkrelease does the work of cmdMkrelease for arch.
func mkrelease(dir, version string, proto int, arch string) error {
	if !install.VersionRE.MatchString(version) {
		return fmt.Errorf("version %q: use 1-64 letters, digits, '.', '+' or '-'", version)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	m := install.Manifest{
		Schema:   install.ManifestSchema,
		Version:  version,
		Released: mkreleaseReleased,
		Protocol: proto,
		Addons:   map[string]install.AddonRelease{},
	}
	m.Core.Files = map[string]install.File{}
	var sums strings.Builder
	var names []string
	for _, e := range ents {
		if e.Type().IsRegular() && install.AssetNameRE.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("%s holds no release asset", dir)
	}
	sort.Strings(names)
	for _, n := range names {
		sum, size, err := hashFile(filepath.Join(dir, n))
		if err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, n)
		f := install.File{Name: n, SHA256: sum, Size: size}
		if n == install.CoreAsset(arch) {
			m.Core.Files[install.Platform(arch)] = f
			continue
		}
		parts := addonAssetRE.FindStringSubmatch(n)
		if parts == nil || parts[3] != arch {
			continue
		}
		a, ok := m.Addons[parts[1]]
		if !ok {
			a = install.AddonRelease{Version: parts[2], Protocol: proto, MinCore: version, Files: map[string]install.File{}}
		} else if a.Version != parts[2] {
			return fmt.Errorf("add-on %s is present at versions %s and %s", parts[1], a.Version, parts[2])
		}
		a.Files[install.Platform(arch)] = f
		m.Addons[parts[1]] = a
	}
	body, err := install.MarshalManifest(m)
	if err != nil {
		return err
	}
	if _, err := install.ParseManifest(body); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, install.ChecksumsFile), []byte(sums.String()), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, install.ManifestFile), body, 0o644)
}

// hashFile returns the lowercase hex sha256 and the size of the file at p.
func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	if n == 0 {
		return "", 0, fmt.Errorf("%s is empty", filepath.Base(p))
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// cmdTarball implements `tarball <dir> <out.tar.gz>`: it packs the regular
// files directly in <dir> into a gzip'd tar with entries `./<name>`, sorted,
// keeping each file's permission bits (both paths relative to $WORK). <out>
// is skipped when it lies inside <dir>.
func cmdTarball(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! tarball")
	}
	if len(args) != 2 {
		ts.Fatalf("usage: tarball <dir> <out.tar.gz>")
	}
	if err := tarball(ts.MkAbs(args[0]), ts.MkAbs(args[1])); err != nil {
		ts.Fatalf("tarball: %v", err)
	}
}

// tarball does the work of cmdTarball.
func tarball(dir, out string) (err error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if !e.Type().IsRegular() || p == out {
			continue
		}
		if err := addTarFile(tw, p, "./"+e.Name()); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// addTarFile writes the regular file p into tw as name.
func addTarFile(tw *tar.Writer, p, name string) error {
	in, err := os.Open(p)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New(p + " is not a regular file")
	}
	hdr := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Mode:     int64(fi.Mode().Perm()),
		Size:     fi.Size(),
		ModTime:  fi.ModTime(),
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, in)
	return err
}
