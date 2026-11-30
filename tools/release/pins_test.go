package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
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

// pinnedAction is the only accepted form of a workflow `uses:`: an action
// pinned to a full commit SHA.
var pinnedAction = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+@[0-9a-f]{40}$`)

// workflowSteps returns every step of every job.
func workflowSteps(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	var steps []map[string]any
	for name, j := range mapOf(t, "jobs", doc["jobs"]) {
		job := mapOf(t, "jobs."+name, j)
		list, ok := job["steps"].([]any)
		if !ok {
			t.Fatalf("jobs.%s.steps: want a list", name)
		}
		for i, s := range list {
			steps = append(steps, mapOf(t, fmt.Sprintf("jobs.%s.steps[%d]", name, i), s))
		}
	}
	return steps
}

func TestReleaseWorkflow(t *testing.T) {
	const file = ".github/workflows/release.yml"
	raw := string(readRepoFile(t, file))
	doc := yamlDoc(t, file)

	// Trigger: only a pushed v* tag.
	on := mapOf(t, file+" on", doc["on"])
	if len(on) != 1 || on["push"] == nil {
		t.Fatalf("%s: on = %v, want only push", file, on)
	}
	push := mapOf(t, file+" on.push", on["push"])
	if len(push) != 1 || !equalList(strList(t, "on.push.tags", push["tags"]), "v*") {
		t.Errorf("%s: on.push = %v, want only tags [v*]", file, push)
	}

	// Permissions: contents: write at most, nothing broader, anywhere.
	sawWrite := false
	var perms []any
	if p, ok := doc["permissions"]; ok {
		perms = append(perms, p)
	}
	for name, j := range mapOf(t, "jobs", doc["jobs"]) {
		if p, ok := mapOf(t, "jobs."+name, j)["permissions"]; ok {
			perms = append(perms, p)
		} else if _, top := doc["permissions"]; !top {
			t.Errorf("%s: job %s has no permissions block (the default token is broad)", file, name)
		}
	}
	for _, p := range perms {
		m, ok := p.(map[string]any)
		if !ok {
			t.Errorf("%s: permissions %v: want a mapping (no read-all/write-all)", file, p)
			continue
		}
		for k, v := range m {
			if k != "contents" || (v != "read" && v != "write") {
				t.Errorf("%s: permission %s: %v is broader than contents: write", file, k, v)
			}
			if v == "write" {
				sawWrite = true
			}
		}
	}
	if !sawWrite {
		t.Errorf("%s: no contents: write permission for the draft release", file)
	}

	steps := workflowSteps(t, doc)
	var runs []string
	var goreleaser map[string]any
	for _, s := range steps {
		if u, ok := s["uses"].(string); ok {
			if !pinnedAction.MatchString(u) {
				t.Errorf("%s: uses %q is not pinned to a 40-hex commit SHA", file, u)
			}
			if strings.HasPrefix(u, "goreleaser/goreleaser-action@") {
				goreleaser = s
			}
		}
		if r, ok := s["run"].(string); ok {
			runs = append(runs, r)
		}
	}
	if goreleaser == nil {
		t.Fatalf("%s: no goreleaser/goreleaser-action step", file)
	}
	with := mapOf(t, "goreleaser step with", goreleaser["with"])
	if v, _ := with["version"].(string); v != "v2.20.3" {
		t.Errorf("%s: goreleaser version %q, want v2.20.3", file, v)
	}
	if a, _ := with["args"].(string); a != "release --clean --skip=publish" {
		t.Errorf("%s: goreleaser args %q, want \"release --clean --skip=publish\"", file, a)
	}

	// The built-in sources come from the repository the workflow runs in.
	for _, name := range []string{"MW_DEFAULT_SOURCE", "MW_LATEST_SOURCE"} {
		hits := 0
		for _, line := range strings.Split(raw, "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok || k != name {
				continue
			}
			hits++
			if !strings.Contains(v, "https://github.com/${{ github.repository }}/") {
				t.Errorf("%s: %s =%s, want it built from ${{ github.repository }}", file, name, v)
			}
		}
		if hits == 0 {
			t.Errorf("%s: %s is not set", file, name)
		}
	}
	if n, m := strings.Count(raw, "github.com/"), strings.Count(raw, "github.com/${{ github.repository }}"); n != m {
		t.Errorf("%s: %d github.com/ URLs but only %d use ${{ github.repository }} (no hard-coded owner)", file, n, m)
	}

	want := map[string]func(string) bool{
		"a step runs go test ./...": func(r string) bool { return strings.Contains(r, "go test ./...") },
		"a step runs check-dist.sh": func(r string) bool { return strings.Contains(r, "sh test/release/check-dist.sh ") },
		"a step creates a draft release with --verify-tag": func(r string) bool {
			return strings.Contains(r, "gh release create") && strings.Contains(r, "--draft") && strings.Contains(r, "--verify-tag")
		},
	}
	for what, ok := range want {
		found := false
		for _, r := range runs {
			if ok(r) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: missing: %s", file, what)
		}
	}
	// C-WR-04: the release job refuses an install.sh with empty built-in sources.
	for _, r := range runs {
		if strings.Contains(r, "test/release/check-dist.sh ") && !strings.Contains(r, "check-dist.sh --require-stamped ") {
			t.Errorf("%s: check-dist.sh runs without --require-stamped", file)
		}
	}
	for _, r := range runs {
		if strings.Contains(r, "gh release create") && !strings.Contains(r, "--draft") {
			t.Errorf("%s: a release is created without --draft", file)
		}
	}
}

// C-WR-06: the release job builds the shipped binaries, so it restores no
// shared module or build cache (a cache written by another run could feed
// them).
func TestReleaseWorkflowNoCache(t *testing.T) {
	const file = ".github/workflows/release.yml"
	found := false
	for _, s := range workflowSteps(t, yamlDoc(t, file)) {
		u, _ := s["uses"].(string)
		if !strings.HasPrefix(u, "actions/setup-go@") {
			continue
		}
		found = true
		with := mapOf(t, "setup-go with", s["with"])
		if v, ok := with["cache"].(bool); !ok || v {
			t.Errorf("%s: setup-go cache = %v, want false", file, with["cache"])
		}
	}
	if !found {
		t.Errorf("%s: no actions/setup-go step", file)
	}
}

// C-IN-01: the built-in install sources are visible to the steps that need
// them only: GoReleaser (the default source goes into the ldflags) and the
// assemble step (both go into install.sh), not to go test or the whole job.
func TestReleaseWorkflowScopedSources(t *testing.T) {
	const file = ".github/workflows/release.yml"
	doc := yamlDoc(t, file)
	for name, j := range mapOf(t, "jobs", doc["jobs"]) {
		job := mapOf(t, "jobs."+name, j)
		if env, ok := job["env"].(map[string]any); ok {
			for k := range env {
				if strings.HasPrefix(k, "MW_") {
					t.Errorf("%s: job %s sets %s for every step; scope it to the steps that need it", file, name, k)
				}
			}
		}
	}
	for _, s := range workflowSteps(t, doc) {
		var keys []string
		if env, ok := s["env"].(map[string]any); ok {
			for k := range env {
				if strings.HasPrefix(k, "MW_") {
					keys = append(keys, k)
				}
			}
		}
		sort.Strings(keys)
		u, _ := s["uses"].(string)
		r, _ := s["run"].(string)
		var exp []string
		switch {
		case strings.HasPrefix(u, "goreleaser/goreleaser-action@"):
			exp = []string{"MW_DEFAULT_SOURCE"}
		case strings.Contains(r, "release installsh"):
			exp = []string{"MW_DEFAULT_SOURCE", "MW_LATEST_SOURCE"}
		}
		if !equalList(keys, exp...) {
			t.Errorf("%s: step %q has MW_ env %v, want %v", file, s["name"], keys, exp)
		}
	}
}
