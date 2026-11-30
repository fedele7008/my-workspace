package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/install"
)

func init() { register("flatten", runFlatten) }

// goreleaserArtifact is the part of one dist/artifacts.json entry flatten
// reads. Path is relative to the directory GoReleaser ran in.
type goreleaserArtifact struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Type  string `json:"type"`
	Extra struct {
		Format string `json:"Format"`
	} `json:"extra"`
}

// runFlatten is `flatten --dist DIR [--arch amd64,arm64] [--root .]`. With
// `archives.formats: [binary]` and nothing published, GoReleaser v2 leaves each
// core in its build directory (dist/core_linux_amd64_v1/my-workspace) and only
// names it my-workspace_linux_<arch> in artifacts.json and checksums.txt. This
// copies every such core to DIR/<asset name>, mode 0755, after checking its
// sha256 against DIR/checksums.txt, so manifest and collect find the cores
// where a release has them.
func runFlatten(args []string) int {
	fs := flag.NewFlagSet("flatten", flag.ContinueOnError)
	dist := fs.String("dist", "", "GoReleaser dist directory (required)")
	arch := fs.String("arch", "amd64,arm64", "comma separated linux architectures")
	root := fs.String("root", ".", "directory GoReleaser ran in (artifact paths are relative to it)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "release flatten: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *dist == "" {
		fmt.Fprintln(os.Stderr, "release flatten: --dist is required")
		return 2
	}
	arches, err := splitList(*arch)
	if err == nil {
		for _, a := range arches {
			if !knownArches[a] {
				err = fmt.Errorf("%q: only amd64 and arm64 are released", a)
			}
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "release flatten: --arch: %v\n", err)
		return 2
	}
	if err := flatten(*dist, *root, arches); err != nil {
		fmt.Fprintf(os.Stderr, "release flatten: %v\n", err)
		return 1
	}
	return 0
}

// flatten does the work of runFlatten.
func flatten(dist, root string, arches []string) error {
	sumsBody, err := os.ReadFile(filepath.Join(dist, install.ChecksumsFile))
	if err != nil {
		return err
	}
	sums, err := install.ParseChecksums(sumsBody)
	if err != nil {
		return fmt.Errorf("%s: %w", install.ChecksumsFile, err)
	}
	artsBody, err := os.ReadFile(filepath.Join(dist, "artifacts.json"))
	if err != nil {
		return err
	}
	var arts []goreleaserArtifact
	if err := json.Unmarshal(artsBody, &arts); err != nil {
		return fmt.Errorf("artifacts.json: %w", err)
	}
	absDist, err := filepath.Abs(dist)
	if err != nil {
		return err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	for _, arch := range arches {
		name := install.CoreAsset(arch)
		src, err := coreArtifact(arts, name)
		if err != nil {
			return err
		}
		abs := filepath.Join(absRoot, filepath.FromSlash(src))
		if rel, err := filepath.Rel(absDist, abs); err != nil || rel == "." || rel == ".." ||
			strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(src) {
			return fmt.Errorf("%s: artifact path %q is outside %s", name, src, dist)
		}
		want, ok := sums[name]
		if !ok {
			return fmt.Errorf("%s: not listed in %s", name, install.ChecksumsFile)
		}
		if err := copyVerified(abs, filepath.Join(dist, name), want, 0o755); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "placed %s\n", filepath.Join(dist, name))
	}
	return nil
}

// coreArtifact returns the path of the single uploadable binary named name.
func coreArtifact(arts []goreleaserArtifact, name string) (string, error) {
	var paths []string
	for _, a := range arts {
		if a.Name == name && a.Type == "Binary" && a.Extra.Format == "binary" {
			paths = append(paths, a.Path)
		}
	}
	switch len(paths) {
	case 1:
		return paths[0], nil
	case 0:
		return "", fmt.Errorf("%s: artifacts.json names no binary-format archive", name)
	}
	return "", errors.New(name + ": artifacts.json names it more than once")
}
