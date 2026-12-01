package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"my-workspace/internal/install"
)

func init() { register("assemble", runAssemble) }

// assembleOptions are the inputs of one assemble run.
type assembleOptions struct {
	Stage         stageOptions // root, version, the one arch and the add-ons
	Arch          string       // the one linux architecture
	Dist          string       // release directory to fill
	DefaultSource string       // stamped into the core and install.sh; may be ""
	LatestSource  string       // stamped into install.sh; may be ""
}

// buildCore runs `go <args>` in root with CGO off for linux/goarch. A package
// variable so tests can stub the compile and read the argv.
var buildCore = func(ctx context.Context, root, goarch string, args []string) error {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+goarch)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build my-workspace for linux/%s: %w", goarch, err)
	}
	return nil
}

// coreBuildArgs is the `go` argv of the release core: the embedded add-ons, no
// VCS stamp, the version, and the built-in install source when one is given.
func coreBuildArgs(version, defaultSource, out string) []string {
	ldflags := "-s -w -X main.version=" + version
	if defaultSource != "" {
		ldflags += " -X my-workspace/internal/install.DefaultSource=" + defaultSource
	}
	return []string{"build", "-trimpath", "-buildvcs=false", "-tags", "embedaddons",
		"-ldflags", ldflags, "-o", out, "./cmd/my-workspace"}
}

// runAssemble is `assemble --version V --arch A --dist DIR
// [--addons repo,rbt,kube] [--default-source S] [--latest-source L] [--root .]`:
// it builds one complete release directory for linux/A, the same layout a
// published release has: the core with the add-ons embedded, the standalone
// add-on assets, checksums.txt, manifest.json and install.sh. DIR must be
// absent or empty.
// The embed payload under internal/embedded/assets is left staged for V.
func runAssemble(args []string) int {
	fs := flag.NewFlagSet("assemble", flag.ContinueOnError)
	version := fs.String("version", "", "release version (required)")
	arch := fs.String("arch", "", "one linux architecture (required)")
	dist := fs.String("dist", "", "release directory to fill (required)")
	addons := fs.String("addons", "repo,rbt,kube", "comma separated add-ons to embed")
	def := fs.String("default-source", "", "built-in install source; may contain {version}")
	latest := fs.String("latest-source", "", "source of the latest release, for install.sh")
	root := fs.String("root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "release assemble: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	o, err := parseAssembleOptions(*version, *arch, *dist, *addons, *def, *latest, *root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "release assemble: %v\n", err)
		return 2
	}
	if err := assemble(context.Background(), o); err != nil {
		fmt.Fprintf(os.Stderr, "release assemble: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "assembled %s linux/%s in %s\n", o.Stage.Version, o.Arch, o.Dist)
	return 0
}

// parseAssembleOptions checks the flag values. The sources are checked here
// with the install.sh rules, before anything is built.
func parseAssembleOptions(version, arch, dist, addons, def, latest, root string) (assembleOptions, error) {
	if arch == "" || strings.Contains(arch, ",") {
		return assembleOptions{}, errors.New("--arch takes exactly one architecture")
	}
	if dist == "" {
		return assembleOptions{}, errors.New("--dist is required")
	}
	so, err := parseStageOptions(version, arch, addons, root)
	if err != nil {
		return assembleOptions{}, err
	}
	if err := checkStampedSource(def); err != nil {
		return assembleOptions{}, fmt.Errorf("--default-source: %w", err)
	}
	if err := checkStampedSource(latest); err != nil {
		return assembleOptions{}, fmt.Errorf("--latest-source: %w", err)
	}
	absDist, err := filepath.Abs(dist)
	if err != nil {
		return assembleOptions{}, fmt.Errorf("--dist: %w", err)
	}
	return assembleOptions{Stage: so, Arch: arch, Dist: absDist, DefaultSource: def, LatestSource: latest}, nil
}

// assemble does the work of runAssemble.
func assemble(ctx context.Context, o assembleOptions) error {
	if err := emptyDir(o.Dist); err != nil {
		return err
	}
	if err := stage(ctx, o.Stage); err != nil {
		return err
	}
	version := o.Stage.Version
	core := filepath.Join(o.Dist, install.CoreAsset(o.Arch))
	if err := buildCore(ctx, o.Stage.Root, o.Arch, coreBuildArgs(version, o.DefaultSource, core)); err != nil {
		return err
	}
	names := []string{install.CoreAsset(o.Arch)}
	build := filepath.Join(o.Stage.Root, "build")
	for _, name := range o.Stage.Addons {
		asset := install.AddonAsset(name, version, o.Arch)
		if err := copyFile(filepath.Join(build, "addons", asset), filepath.Join(o.Dist, asset)); err != nil {
			return err
		}
		names = append(names, asset)
	}
	if err := writeChecksums(o.Dist, names); err != nil {
		return err
	}
	mo, err := parseManifestOptions(o.Dist, build, version, o.Arch, "", o.Stage.Root)
	if err != nil {
		return err
	}
	if err := writeManifest(mo); err != nil {
		return err
	}
	body, err := stampInstallSh(installShTemplate, o.DefaultSource, o.LatestSource)
	if err != nil {
		return err
	}
	return writeExecutable(filepath.Join(o.Dist, install.InstallScript), body)
}

// emptyDir creates dir, or accepts it when it exists and is empty, so no stale
// file can sit unlisted next to the release.
func emptyDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(ents) > 0 {
		return fmt.Errorf("--dist %s is not empty", dir)
	}
	return nil
}

// copyFile copies the regular file src to dst with mode 0755.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// writeChecksums writes <dir>/checksums.txt in the GoReleaser format: one
// `<lowercase hex sha256><two spaces><name>` line per file, sorted by name,
// with a trailing newline.
func writeChecksums(dir string, names []string) error {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var b strings.Builder
	for _, n := range sorted {
		f, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h.Sum(nil)), n)
	}
	return os.WriteFile(filepath.Join(dir, install.ChecksumsFile), []byte(b.String()), 0o644)
}
