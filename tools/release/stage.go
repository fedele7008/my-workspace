package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/embedded"
	"my-workspace/pkg/protocol"
)

func init() { register("stage", runStage) }

// versionRule is the release version charset: it ends up in file names, ldflags
// and URLs.
var versionRule = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,64}$`)

// knownArches are the release architectures (D-09).
var knownArches = map[string]bool{"amd64": true, "arm64": true}

// manifestTimeout bounds the __manifest call of a host-native add-on build.
const manifestTimeout = 10 * time.Second

// stageOptions are the inputs of one staging run.
type stageOptions struct {
	Root    string   // repository root (holds go.mod)
	Version string   // release version every add-on must report
	Arches  []string // linux architectures to stage
	Addons  []string // add-on names to embed
}

// buildAddon compiles ./cmd/my-workspace-<name> under root for goos/goarch with
// the release version stamped in, into out. A package variable so tests can
// stub the compile.
var buildAddon = func(ctx context.Context, root, name, version, goos, goarch, out string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false",
		"-ldflags", "-s -w -X main.version="+version,
		"-o", out, "./cmd/my-workspace-"+name)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build my-workspace-%s for %s/%s: %w", name, goos, goarch, err)
	}
	return nil
}

// readManifest runs `<exe> __manifest` and decodes the answer. A package
// variable so tests can stub it.
var readManifest = func(ctx context.Context, exe string) (protocol.Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "__manifest")
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return protocol.Manifest{}, fmt.Errorf("%s __manifest: %w", filepath.Base(exe), err)
	}
	var m protocol.Manifest
	if err := json.Unmarshal(out.Bytes(), &m); err != nil {
		return protocol.Manifest{}, fmt.Errorf("%s __manifest: %w", filepath.Base(exe), err)
	}
	return m, nil
}

// runStage is `stage --version V [--arch amd64,arm64] [--addons repo,rbt,kube]
// [--root .]`: it builds each add-on per arch as a standalone release asset
// (build/addons/my-workspace-<name>_<V>_linux_<arch>), gzips it into the embed
// payload (internal/embedded/assets/linux_<arch>/my-workspace-<name>.gz) and
// writes the payload's index.json. An add-on whose __manifest does not report
// exactly V is refused (research Pitfall 3).
func runStage(args []string) int {
	fs := flag.NewFlagSet("stage", flag.ContinueOnError)
	version := fs.String("version", "", "release version (required)")
	arch := fs.String("arch", "amd64,arm64", "comma separated linux architectures")
	addons := fs.String("addons", "repo,rbt,kube", "comma separated add-ons to embed")
	root := fs.String("root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "release stage: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	o, err := parseStageOptions(*version, *arch, *addons, *root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "release stage: %v\n", err)
		return 2
	}
	if err := stage(context.Background(), o); err != nil {
		fmt.Fprintf(os.Stderr, "release stage: %v\n", err)
		return 1
	}
	return 0
}

// parseStageOptions checks the flag values.
func parseStageOptions(version, arch, addons, root string) (stageOptions, error) {
	if version == "" {
		return stageOptions{}, errors.New("--version is required")
	}
	if !versionRule.MatchString(version) {
		return stageOptions{}, fmt.Errorf("--version %q: use 1-64 letters, digits, '.', '+' or '-'", version)
	}
	arches, err := splitList(arch)
	if err != nil {
		return stageOptions{}, fmt.Errorf("--arch: %w", err)
	}
	for _, a := range arches {
		if !knownArches[a] {
			return stageOptions{}, fmt.Errorf("--arch %q: only amd64 and arm64 are released", a)
		}
	}
	names, err := splitList(addons)
	if err != nil {
		return stageOptions{}, fmt.Errorf("--addons: %w", err)
	}
	for _, n := range names {
		if n == "example" {
			return stageOptions{}, errors.New("--addons: the example add-on is never released or embedded")
		}
		if !config.ValidAddonName(n) {
			return stageOptions{}, fmt.Errorf("--addons: %q is not a valid add-on name", n)
		}
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return stageOptions{}, fmt.Errorf("--root: %w", err)
	}
	return stageOptions{Root: absRoot, Version: version, Arches: arches, Addons: names}, nil
}

// splitList splits a comma separated value, dropping blanks and duplicates. An
// empty result is an error.
func splitList(v string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, s := range strings.Split(v, ",") {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New("empty list")
	}
	return out, nil
}

// stagedIndex is the index.json document (read by internal/embedded).
type stagedIndex struct {
	Schema  int              `json:"schema"`
	Version string           `json:"version"`
	Addons  []embedded.Entry `json:"addons"`
}

// stage does the work of runStage. Every add-on's manifest is checked (from a
// host-native build) before any payload directory is touched.
func stage(ctx context.Context, o stageOptions) error {
	tmp, err := os.MkdirTemp("", "mw-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	manifests := map[string]protocol.Manifest{}
	for _, name := range o.Addons {
		exe := filepath.Join(tmp, "my-workspace-"+name)
		if err := buildAddon(ctx, o.Root, name, o.Version, runtime.GOOS, runtime.GOARCH, exe); err != nil {
			return err
		}
		m, err := readManifest(ctx, exe)
		if err != nil {
			return err
		}
		if m.Name != name {
			return fmt.Errorf("my-workspace-%s reports name %q", name, m.Name)
		}
		if m.Version != o.Version {
			return fmt.Errorf("my-workspace-%s reports version %q, not the release version %q", name, m.Version, o.Version)
		}
		if m.Protocol != protocol.Version {
			return fmt.Errorf("my-workspace-%s speaks protocol %d, the core speaks %d", name, m.Protocol, protocol.Version)
		}
		manifests[name] = m
	}

	assetDir := filepath.Join(o.Root, "build", "addons")
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		return err
	}
	names := append([]string(nil), o.Addons...)
	sort.Strings(names)
	for _, arch := range o.Arches {
		payload := filepath.Join(o.Root, "internal", "embedded", "assets", "linux_"+arch)
		if err := cleanPayload(payload); err != nil {
			return err
		}
		idx := stagedIndex{Schema: 1, Version: o.Version, Addons: []embedded.Entry{}}
		for _, name := range names {
			asset := filepath.Join(assetDir, fmt.Sprintf("my-workspace-%s_%s_linux_%s", name, o.Version, arch))
			if err := buildAddon(ctx, o.Root, name, o.Version, "linux", arch, asset); err != nil {
				return err
			}
			entry, err := gzipAsset(asset, payload, name)
			if err != nil {
				return err
			}
			m := manifests[name]
			entry.Name = name
			entry.Version = m.Version
			entry.Summary = m.Summary
			entry.Protocol = m.Protocol
			for _, w := range m.Wraps {
				entry.Wraps = append(entry.Wraps, w.Command)
			}
			idx.Addons = append(idx.Addons, entry)
			fmt.Fprintf(os.Stderr, "staged %s %s linux/%s (%d bytes)\n", name, o.Version, arch, entry.Size)
		}
		body, err := json.MarshalIndent(idx, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(payload, "index.json"), append(body, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// cleanPayload creates the payload directory and removes the stale *.gz files
// and index.json a previous run left there.
func cleanPayload(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		n := e.Name()
		if e.Type().IsRegular() && (strings.HasSuffix(n, ".gz") || n == "index.json") {
			if err := os.Remove(filepath.Join(dir, n)); err != nil {
				return err
			}
		}
	}
	return nil
}

// gzipAsset compresses the add-on executable at src into
// <payload>/my-workspace-<name>.gz with a zeroed header (no name, no time), so
// repeated runs give identical bytes, and returns the entry's sha256, size and
// file name of the uncompressed executable.
func gzipAsset(src, payload, name string) (embedded.Entry, error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return embedded.Entry{}, err
	}
	if len(data) == 0 || int64(len(data)) > embedded.MaxAddonBytes {
		return embedded.Entry{}, fmt.Errorf("%s: size %d is outside 1..%d bytes", src, len(data), int64(embedded.MaxAddonBytes))
	}
	sum := sha256.Sum256(data)
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return embedded.Entry{}, err
	}
	zw.Header = gzip.Header{}
	if _, err := io.Copy(zw, bytes.NewReader(data)); err != nil {
		return embedded.Entry{}, err
	}
	if err := zw.Close(); err != nil {
		return embedded.Entry{}, err
	}
	file := "my-workspace-" + name + ".gz"
	if err := os.WriteFile(filepath.Join(payload, file), buf.Bytes(), 0o644); err != nil {
		return embedded.Entry{}, err
	}
	return embedded.Entry{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)), File: file}, nil
}
