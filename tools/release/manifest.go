package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/install"
	"my-workspace/pkg/protocol"
)

func init() { register("manifest", runManifest) }

// manifestOptions are the inputs of one manifest run.
type manifestOptions struct {
	Dist     string   // holds the core assets and checksums.txt; manifest.json goes here
	Build    string   // holds addons/<add-on asset> (written by stage)
	Root     string   // repository root; index.json is under internal/embedded/assets
	Version  string   // release version
	Arches   []string // linux architectures described
	Released string   // RFC 3339 release time, written verbatim
}

// runManifest is `manifest --dist DIR --build DIR --version V [--arch
// amd64,arm64] [--released RFC3339] [--root .]`: it writes DIR/manifest.json
// (schema 1) from DIR/checksums.txt, the core assets in DIR, the add-on assets
// in --build/addons and each arch's index.json. Every file is re-hashed and
// must match its checksums.txt line, every binary asset checksums.txt lists
// must be described, and every add-on must report the release version (D-19,
// research Pitfall 3). The release time is --released, else
// SOURCE_DATE_EPOCH, else now.
func runManifest(args []string) int {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	dist := fs.String("dist", "", "directory with the core assets and checksums.txt (required)")
	build := fs.String("build", "", "build directory holding addons/ (required)")
	version := fs.String("version", "", "release version (required)")
	arch := fs.String("arch", "amd64,arm64", "comma separated linux architectures")
	released := fs.String("released", "", "release time, RFC 3339 (default SOURCE_DATE_EPOCH, else now)")
	root := fs.String("root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "release manifest: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	o, err := parseManifestOptions(*dist, *build, *version, *arch, *released, *root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "release manifest: %v\n", err)
		return 2
	}
	if err := writeManifest(o); err != nil {
		fmt.Fprintf(os.Stderr, "release manifest: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "wrote %s\n", filepath.Join(o.Dist, install.ManifestFile))
	return 0
}

// parseManifestOptions checks the flag values and settles the release time.
func parseManifestOptions(dist, build, version, arch, released, root string) (manifestOptions, error) {
	if dist == "" || build == "" {
		return manifestOptions{}, errors.New("--dist and --build are required")
	}
	if version == "" {
		return manifestOptions{}, errors.New("--version is required")
	}
	if !versionRule.MatchString(version) {
		return manifestOptions{}, fmt.Errorf("--version %q: use 1-64 letters, digits, '.', '+' or '-'", version)
	}
	arches, err := splitList(arch)
	if err != nil {
		return manifestOptions{}, fmt.Errorf("--arch: %w", err)
	}
	for _, a := range arches {
		if !knownArches[a] {
			return manifestOptions{}, fmt.Errorf("--arch %q: only amd64 and arm64 are released", a)
		}
	}
	when, err := releaseTime(released, os.Getenv("SOURCE_DATE_EPOCH"), time.Now)
	if err != nil {
		return manifestOptions{}, err
	}
	return manifestOptions{Dist: dist, Build: build, Root: root, Version: version, Arches: arches, Released: when}, nil
}

// releaseTime is the manifest's released value: flag verbatim when set (it
// must parse as RFC 3339), else the SOURCE_DATE_EPOCH seconds in UTC, else now
// in UTC truncated to seconds.
func releaseTime(flagValue, epoch string, now func() time.Time) (string, error) {
	if flagValue != "" {
		if _, err := time.Parse(time.RFC3339, flagValue); err != nil {
			return "", fmt.Errorf("--released %q: not an RFC 3339 time", flagValue)
		}
		return flagValue, nil
	}
	if epoch != "" {
		n, err := strconv.ParseInt(epoch, 10, 64)
		if err != nil || n < 0 {
			return "", fmt.Errorf("SOURCE_DATE_EPOCH %q: not a count of seconds", epoch)
		}
		return time.Unix(n, 0).UTC().Format(time.RFC3339), nil
	}
	return now().UTC().Truncate(time.Second).Format(time.RFC3339), nil
}

// writeManifest builds the manifest, checks that it parses back, and writes it
// to <dist>/manifest.json with mode 0644.
func writeManifest(o manifestOptions) error {
	m, err := buildManifest(o)
	if err != nil {
		return err
	}
	body, err := install.MarshalManifest(m)
	if err != nil {
		return err
	}
	if _, err := install.ParseManifest(body); err != nil {
		return fmt.Errorf("generated manifest does not validate: %w", err)
	}
	out := filepath.Join(o.Dist, install.ManifestFile)
	tmp, err := os.CreateTemp(o.Dist, ".manifest-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
}

// buildManifest reads checksums.txt, each arch's index.json and every file the
// release holds, and fills an install.Manifest.
func buildManifest(o manifestOptions) (install.Manifest, error) {
	sumsPath := filepath.Join(o.Dist, install.ChecksumsFile)
	raw, err := os.ReadFile(sumsPath)
	if err != nil {
		return install.Manifest{}, err
	}
	sums, err := install.ParseChecksums(raw)
	if err != nil {
		return install.Manifest{}, fmt.Errorf("%s: %w", sumsPath, err)
	}

	m := install.Manifest{
		Schema:   install.ManifestSchema,
		Version:  o.Version,
		Released: o.Released,
		Protocol: protocol.Version,
		Addons:   map[string]install.AddonRelease{},
	}
	m.Core.Files = map[string]install.File{}
	described := map[string]bool{}

	for _, arch := range o.Arches {
		core := install.CoreAsset(arch)
		f, err := releaseFile(o.Dist, core, sums)
		if err != nil {
			return install.Manifest{}, err
		}
		m.Core.Files[install.Platform(arch)] = f
		described[core] = true

		idx, err := readStagedIndex(o.Root, arch, o.Version)
		if err != nil {
			return install.Manifest{}, err
		}
		for _, e := range idx.Addons {
			asset := install.AddonAsset(e.Name, e.Version, arch)
			f, err := releaseFile(filepath.Join(o.Build, "addons"), asset, sums)
			if err != nil {
				return install.Manifest{}, err
			}
			if f.SHA256 != e.SHA256 || f.Size != e.Size {
				return install.Manifest{}, fmt.Errorf("%s differs from the add-on staged in linux/%s index.json; run stage again", asset, arch)
			}
			a, ok := m.Addons[e.Name]
			if !ok {
				a = install.AddonRelease{
					Version:  e.Version,
					Protocol: e.Protocol,
					MinCore:  o.Version,
					Files:    map[string]install.File{},
				}
			}
			a.Files[install.Platform(arch)] = f
			m.Addons[e.Name] = a
			described[asset] = true
		}
	}

	// A binary asset checksums.txt lists but the manifest does not describe
	// means a mixed or stale release directory.
	var extra []string
	for name := range sums {
		if name == install.ManifestFile || name == install.InstallScript {
			continue
		}
		if !described[name] {
			extra = append(extra, name)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return install.Manifest{}, fmt.Errorf("%s lists %s, which this release (%s, linux/%s) does not hold",
			install.ChecksumsFile, strings.Join(extra, ", "), o.Version, strings.Join(o.Arches, ", linux/"))
	}
	return m, nil
}

// readStagedIndex reads and checks <root>/internal/embedded/assets/linux_<arch>/index.json:
// schema 1, the release version, and each add-on a valid unique name at the
// release version speaking this tree's protocol.
func readStagedIndex(root, arch, version string) (stagedIndex, error) {
	p := filepath.Join(root, "internal", "embedded", "assets", "linux_"+arch, "index.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return stagedIndex{}, fmt.Errorf("%w (run stage first)", err)
	}
	var idx stagedIndex
	if err := json.Unmarshal(b, &idx); err != nil {
		return stagedIndex{}, fmt.Errorf("%s: %w", p, err)
	}
	if idx.Schema != 1 {
		return stagedIndex{}, fmt.Errorf("%s: schema %d, want 1", p, idx.Schema)
	}
	if idx.Version != version {
		return stagedIndex{}, fmt.Errorf("%s: staged for version %s, not the release version %s", p, idx.Version, version)
	}
	seen := map[string]bool{}
	for _, e := range idx.Addons {
		if !config.ValidAddonName(e.Name) || seen[e.Name] {
			return stagedIndex{}, fmt.Errorf("%s: invalid or repeated add-on name %q", p, e.Name)
		}
		seen[e.Name] = true
		if e.Version != version {
			return stagedIndex{}, fmt.Errorf("add-on %s linux/%s is version %s, not the release version %s", e.Name, arch, e.Version, version)
		}
		if e.Protocol != protocol.Version {
			return stagedIndex{}, fmt.Errorf("add-on %s linux/%s speaks protocol %d, the core speaks %d", e.Name, arch, e.Protocol, protocol.Version)
		}
	}
	return idx, nil
}

// releaseFile hashes the regular file dir/name, checks it against its
// checksums.txt line and returns its manifest entry.
func releaseFile(dir, name string, sums map[string]string) (install.File, error) {
	want, ok := sums[name]
	if !ok {
		return install.File{}, fmt.Errorf("%s is not listed in %s", name, install.ChecksumsFile)
	}
	p := filepath.Join(dir, name)
	fi, err := os.Lstat(p)
	if err != nil {
		return install.File{}, fmt.Errorf("%s: %w", name, err)
	}
	if !fi.Mode().IsRegular() || fi.Size() <= 0 {
		return install.File{}, fmt.Errorf("%s: not a non-empty regular file", p)
	}
	f, err := os.Open(p)
	if err != nil {
		return install.File{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return install.File{}, fmt.Errorf("%s: %w", name, err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return install.File{}, fmt.Errorf("%s does not match %s (stale file?): sha256 %s, listed %s", name, install.ChecksumsFile, got, want)
	}
	return install.File{Name: name, SHA256: got, Size: n}, nil
}
