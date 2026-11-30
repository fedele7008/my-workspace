package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"my-workspace/internal/install"
)

func init() { register("collect", runCollect) }

// collectOptions are the inputs of one collect run.
type collectOptions struct {
	Dist  string // GoReleaser output: core assets, checksums.txt, manifest.json, install.sh
	Build string // holds addons/<add-on asset> (written by stage)
	Out   string // release directory to fill; absent or empty
}

// runCollect is `collect --dist DIR --build DIR --out DIR`: it reduces a
// GoReleaser dist directory to exactly the release files. Every asset named in
// DIR/checksums.txt is copied (core assets from --dist, add-on assets from
// --build/addons) and re-hashed against its line, then checksums.txt,
// manifest.json and install.sh are copied too. GoReleaser's own leftovers
// (artifacts.json, config.yaml, metadata.json, per-build dirs) stay behind.
func runCollect(args []string) int {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	dist := fs.String("dist", "", "GoReleaser dist directory (required)")
	build := fs.String("build", "", "build directory holding addons/ (required)")
	out := fs.String("out", "", "release directory to fill, absent or empty (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "release collect: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *dist == "" || *build == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "release collect: --dist, --build and --out are required")
		return 2
	}
	o := collectOptions{Dist: *dist, Build: *build, Out: *out}
	n, err := collect(o)
	if err != nil {
		fmt.Fprintf(os.Stderr, "release collect: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "collected %d files in %s\n", n, o.Out)
	return 0
}

// collect does the work of runCollect and returns the number of files written.
// On failure everything it wrote is removed again, so --out never holds a
// partial release.
func collect(o collectOptions) (int, error) {
	body, err := os.ReadFile(filepath.Join(o.Dist, install.ChecksumsFile))
	if err != nil {
		return 0, err
	}
	sums, err := install.ParseChecksums(body)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", filepath.Join(o.Dist, install.ChecksumsFile), err)
	}
	created, err := emptyOut(o.Out)
	if err != nil {
		return 0, err
	}
	var written []string
	fail := func(err error) (int, error) {
		for _, p := range written {
			os.Remove(p)
		}
		if created {
			os.Remove(o.Out)
		}
		return 0, err
	}

	names := make([]string, 0, len(sums))
	for n := range sums {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		dst := filepath.Join(o.Out, name)
		if err := copyVerified(collectSource(o, name), dst, sums[name], collectMode(name)); err != nil {
			return fail(err)
		}
		written = append(written, dst)
	}
	for _, name := range []string{install.ChecksumsFile, install.ManifestFile, install.InstallScript} {
		if _, listed := sums[name]; listed {
			continue // already copied and verified above
		}
		dst := filepath.Join(o.Out, name)
		if err := copyVerified(filepath.Join(o.Dist, name), dst, "", collectMode(name)); err != nil {
			return fail(err)
		}
		written = append(written, dst)
	}
	return len(written), nil
}

// collectSource is where a listed file comes from: core assets, manifest.json
// and install.sh from --dist, add-on assets from --build/addons.
func collectSource(o collectOptions, name string) string {
	if strings.HasPrefix(name, "my-workspace_linux_") || name == install.ManifestFile || name == install.InstallScript {
		return filepath.Join(o.Dist, name)
	}
	return filepath.Join(o.Build, "addons", name)
}

// collectMode is the mode of a release file: binaries and install.sh 0755,
// the rest 0644.
func collectMode(name string) os.FileMode {
	if install.AssetNameRE.MatchString(name) || name == install.InstallScript {
		return 0o755
	}
	return 0o644
}

// emptyOut creates dir, or accepts it when it exists and is empty. created
// reports whether this call made it.
func emptyOut(dir string) (created bool, err error) {
	ents, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, err
		}
		return true, nil
	case err != nil:
		return false, err
	case len(ents) > 0:
		return false, fmt.Errorf("--out %s is not empty", dir)
	}
	return false, nil
}

// copyVerified copies the regular file src to the new file dst with mode,
// hashing while it copies. When want is set the sha256 must equal it, else
// dst is removed and the error names the file.
func copyVerified(src, dst, want string, mode os.FileMode) error {
	name := filepath.Base(dst)
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: %s is not a regular file", name, src)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(dst, mode) // the umask may have narrowed it
	}
	if err == nil && want != "" {
		if got := hex.EncodeToString(h.Sum(nil)); got != want {
			err = fmt.Errorf("sha256 %s, checksums.txt says %s", got, want)
		}
	}
	if err != nil {
		os.Remove(dst)
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}
