package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"my-workspace/internal/yamlio"
)

// repoRoot is the repository root, relative to this package.
const repoRoot = "../.."

// readRepoFile reads a repository file the release pipeline is pinned in. The
// Docker lane build stage copies only the source trees (no Makefile, no
// .goreleaser.yaml, no .github), so there a missing file skips; in a full
// checkout (the Makefile is present) a missing file fails.
func readRepoFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err == nil {
		return b
	}
	if errors.Is(err, os.ErrNotExist) {
		if _, merr := os.Stat(filepath.Join(repoRoot, "Makefile")); errors.Is(merr, os.ErrNotExist) {
			t.Skipf("%s is not in this build context (no Makefile next to go.mod)", rel)
		}
	}
	t.Fatalf("read %s: %v", rel, err)
	return nil
}

// yamlDoc decodes a YAML file into a generic map.
func yamlDoc(t *testing.T, rel string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := yamlio.Unmarshal(readRepoFile(t, rel), &doc); err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return doc
}

// strList returns v as a list of strings, or fails.
func strList(t *testing.T, what string, v any) []string {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: want a list, got %T (%v)", what, v, v)
	}
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, ok := x.(string)
		if !ok {
			t.Fatalf("%s: want strings, got %T (%v)", what, x, x)
		}
		out = append(out, s)
	}
	return out
}

// mapOf returns v as a map, or fails.
func mapOf(t *testing.T, what string, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s: want a mapping, got %T (%v)", what, v, v)
	}
	return m
}

// onlyItem returns the single element of a list of mappings, or fails.
func onlyItem(t *testing.T, what string, v any) map[string]any {
	t.Helper()
	list, ok := v.([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("%s: want exactly one entry, got %v", what, v)
	}
	return mapOf(t, what+"[0]", list[0])
}

func equalList(got []string, want ...string) bool {
	return strings.Join(got, "\x00") == strings.Join(want, "\x00")
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// findKey reports the paths of every mapping key named key, at any depth.
func findKey(v any, key, path string) []string {
	var hits []string
	switch x := v.(type) {
	case map[string]any:
		for k, sub := range x {
			p := path + "." + k
			if k == key {
				hits = append(hits, p)
			}
			hits = append(hits, findKey(sub, key, p)...)
		}
	case []any:
		for i, sub := range x {
			hits = append(hits, findKey(sub, key, fmt.Sprintf("%s[%d]", path, i))...)
		}
	}
	return hits
}

func TestGoreleaserConfig(t *testing.T) {
	const file = ".goreleaser.yaml"
	doc := yamlDoc(t, file)

	if v, _ := doc["version"].(int); v != 2 {
		t.Errorf("%s: version %v, want 2", file, doc["version"])
	}
	if hits := findKey(doc, "gomod", ""); len(hits) > 0 {
		t.Errorf("%s: gomod must stay unset (research Key Corrections), found at %v", file, hits)
	}

	b := onlyItem(t, file+" builds", doc["builds"])
	for key, want := range map[string]string{"id": "core", "main": "./cmd/my-workspace"} {
		if got, _ := b[key].(string); got != want {
			t.Errorf("%s builds[0].%s = %q, want %q", file, key, got, want)
		}
	}
	if got := strList(t, "builds[0].goos", b["goos"]); !equalList(got, "linux") {
		t.Errorf("%s builds[0].goos = %v, want [linux]", file, got)
	}
	if got := strList(t, "builds[0].goarch", b["goarch"]); !equalList(got, "amd64", "arm64") {
		t.Errorf("%s builds[0].goarch = %v, want [amd64 arm64]", file, got)
	}
	if got := strList(t, "builds[0].tags", b["tags"]); !equalList(got, "embedaddons") {
		t.Errorf("%s builds[0].tags = %v, want [embedaddons]", file, got)
	}
	flags := strList(t, "builds[0].flags", b["flags"])
	for _, want := range []string{"-trimpath", "-buildvcs=false"} {
		if !contains(flags, want) {
			t.Errorf("%s builds[0].flags = %v, missing %s", file, flags, want)
		}
	}
	if env := strList(t, "builds[0].env", b["env"]); !contains(env, "CGO_ENABLED=0") {
		t.Errorf("%s builds[0].env = %v, missing CGO_ENABLED=0", file, env)
	}
	ldflags := strings.Join(strList(t, "builds[0].ldflags", b["ldflags"]), " ")
	for _, want := range []string{"-X main.version={{ .Version }}", "-X my-workspace/internal/install.DefaultSource="} {
		if !strings.Contains(ldflags, want) {
			t.Errorf("%s builds[0].ldflags = %q, missing %q", file, ldflags, want)
		}
	}

	a := onlyItem(t, file+" archives", doc["archives"])
	if got := strList(t, "archives[0].formats", a["formats"]); !equalList(got, "binary") {
		t.Errorf("%s archives[0].formats = %v, want [binary]", file, got)
	}
	if got, _ := a["name_template"].(string); got != "{{ .Binary }}_{{ .Os }}_{{ .Arch }}" {
		t.Errorf("%s archives[0].name_template = %q", file, got)
	}

	c := mapOf(t, file+" checksum", doc["checksum"])
	if got, _ := c["name_template"].(string); got != "checksums.txt" {
		t.Errorf("%s checksum.name_template = %q, want checksums.txt", file, got)
	}
	extra := onlyItem(t, file+" checksum.extra_files", c["extra_files"])
	if got, _ := extra["glob"].(string); got != "./build/addons/*" {
		t.Errorf("%s checksum.extra_files[0].glob = %q, want ./build/addons/*", file, got)
	}

	before := mapOf(t, file+" before", doc["before"])
	hooks := strList(t, "before.hooks", before["hooks"])
	const stageHook = "go run ./tools/release stage --version {{ .Version }} --arch amd64,arm64"
	if !contains(hooks, stageHook) {
		t.Errorf("%s before.hooks = %q, missing %q", file, hooks, stageHook)
	}
}

// pinnedGoreleaser is the only accepted form of GORELEASER_IMAGE: the release
// tag plus its index digest.
var pinnedGoreleaser = regexp.MustCompile(`^goreleaser/goreleaser:v2\.20\.3@sha256:[0-9a-f]{64}$`)

func TestImagesPinned(t *testing.T) {
	const envFile = "test/release/images.env"
	var image []string
	for _, line := range strings.Split(string(readRepoFile(t, envFile)), "\n") {
		if v, ok := strings.CutPrefix(line, "GORELEASER_IMAGE="); ok {
			image = append(image, v)
		}
	}
	if len(image) != 1 {
		t.Fatalf("%s: want exactly one GORELEASER_IMAGE= line, got %d", envFile, len(image))
	}
	if !pinnedGoreleaser.MatchString(image[0]) {
		t.Errorf("%s: GORELEASER_IMAGE=%q is not goreleaser/goreleaser:v2.20.3@sha256:<64 hex>", envFile, image[0])
	}

	const dockerfile = "test/release/Dockerfile.release"
	var args, froms []string
	for _, line := range strings.Split(string(readRepoFile(t, dockerfile)), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "ARG GORELEASER_IMAGE"):
			args = append(args, line)
		case strings.HasPrefix(line, "FROM "):
			froms = append(froms, line)
		}
	}
	if !equalList(args, "ARG GORELEASER_IMAGE") {
		t.Errorf("%s: want one `ARG GORELEASER_IMAGE` with no default, got %q", dockerfile, args)
	}
	if len(froms) == 0 || !strings.HasPrefix(froms[0], "FROM ${GORELEASER_IMAGE}") {
		t.Errorf("%s: the first stage must be `FROM ${GORELEASER_IMAGE}`, got %q", dockerfile, froms)
	}
	for _, f := range froms[1:] {
		if f != "FROM scratch AS dist" {
			t.Errorf("%s: unexpected stage %q (only the release image and scratch)", dockerfile, f)
		}
	}
}
