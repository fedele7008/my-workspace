package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The pins live in three places that must never drift apart: tools/rbt-oracle (the
// pins slice), the two lanes of test/sandbox/Dockerfile, and the Makefile knob. These
// tests read the files from the repository and fail on any difference. No Docker.

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func TestSandboxPins(t *testing.T) {
	df := readRepoFile(t, "test/sandbox/Dockerfile")

	for _, p := range pins {
		arm := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(p.Release) + `\)\s+SHA=` + regexp.QuoteMeta(p.SHA256) + ` ;;`)
		if n := len(arm.FindAllString(df, -1)); n != 2 {
			t.Errorf("Dockerfile: release %s with its pinned sha256 has %d case arm(s), want 2 (one per lane: latest and min)", p.Release, n)
		}
	}

	def := regexp.MustCompile(`(?m)^.*unknown RBTools release.*$`)
	lines := def.FindAllString(df, -1)
	if len(lines) != 2 {
		t.Errorf("Dockerfile: the default arm 'unknown RBTools release' appears %d time(s), want 2", len(lines))
	}
	for _, l := range lines {
		if !strings.Contains(l, "exit 1") {
			t.Errorf("Dockerfile: default arm does not exit 1 on the same line: %q", l)
		}
	}

	if n := strings.Count(df, "\nARG RBTOOLS_VERSION=0.6.3\n"); n != 1 {
		t.Errorf("Dockerfile: 'ARG RBTOOLS_VERSION=0.6.3' appears %d time(s), want 1", n)
	}

	py2 := regexp.MustCompile(`(?m)^FROM python:2\.7-slim@sha256:[0-9a-f]{64} AS py2$`)
	if !py2.MatchString(df) {
		t.Errorf("Dockerfile: the py2 stage is not 'FROM python:2.7-slim@sha256:<64 hex> AS py2'")
	}

	mk := readRepoFile(t, "Makefile")
	if n := strings.Count(mk, "\nSANDBOX_RBTOOLS ?= 0.6.3\n"); n != 1 {
		t.Errorf("Makefile: 'SANDBOX_RBTOOLS ?= 0.6.3' appears %d time(s), want 1", n)
	}
	const allow = `case " 0.6 0.6.0 0.6.1 0.6.2 0.6.3 " in *" $(SANDBOX_RBTOOLS) "*)`
	if !strings.Contains(mk, allow) {
		t.Errorf("Makefile: the SANDBOX_RBTOOLS allow-list is not exactly 0.6 0.6.0 0.6.1 0.6.2 0.6.3")
	}
	// Every pinned release must be selectable (0.6.0 is the extra spelling of the 0.6 tarball).
	for _, p := range pins {
		if !strings.Contains(allow, " "+p.Release+" ") {
			t.Errorf("sandbox_pins_test: pinned release %s is not in the expected allow-list", p.Release)
		}
	}
	build := regexp.MustCompile(`(?m)^SANDBOX_BUILD = .*--build-arg RBTOOLS_VERSION=\$\(SANDBOX_RBTOOLS_REL\)`)
	if !build.MatchString(mk) {
		t.Errorf("Makefile: the SANDBOX_BUILD line does not pass --build-arg RBTOOLS_VERSION=$(SANDBOX_RBTOOLS_REL)")
	}
}

func TestRBStackImagesPinned(t *testing.T) {
	env := readRepoFile(t, "test/rb/images.env")
	compose := readRepoFile(t, "test/rb/compose.yaml")

	want := []string{"RB_IMAGE", "RB_DB_IMAGE", "RB_MEMCACHED_IMAGE", "RB_NGINX_IMAGE"}
	ref := regexp.MustCompile(`^[a-z0-9][a-z0-9./_-]*:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$`)
	got := map[string]string{}
	for _, line := range strings.Split(env, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			t.Errorf("images.env: line is not NAME=value: %q", line)
			continue
		}
		if _, dup := got[k]; dup {
			t.Errorf("images.env: %s is defined twice", k)
		}
		got[k] = v
	}
	if len(got) != len(want) {
		t.Errorf("images.env defines %d variables, want exactly %v", len(got), want)
	}
	for _, k := range want {
		v, ok := got[k]
		if !ok {
			t.Errorf("images.env: %s is missing", k)
			continue
		}
		if !ref.MatchString(v) {
			t.Errorf("images.env: %s=%q is not name:tag@sha256:<64 hex>", k, v)
		}
		if !strings.Contains(compose, "${"+k+":?") {
			t.Errorf("compose.yaml does not reference ${%s:?...}", k)
		}
	}
	if v := got["RB_IMAGE"]; !strings.HasPrefix(v, "beanbag/reviewboard:8.1@sha256:67113ac4") {
		t.Errorf("images.env: RB_IMAGE=%q does not start with beanbag/reviewboard:8.1@sha256:67113ac4", v)
	}

	if strings.Contains(compose, "@sha256:") {
		t.Errorf("compose.yaml contains a digest literal; digests belong in images.env only")
	}

	// Every published port entry (a list item under a `ports:` key) is bound to 127.0.0.1.
	inPorts := false
	portsIndent := 0
	for _, raw := range strings.Split(compose, "\n") {
		trimmed := strings.TrimSpace(raw)
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "ports:") {
			inPorts, portsIndent = true, indent
			continue
		}
		if inPorts {
			if strings.HasPrefix(trimmed, "- ") && indent >= portsIndent {
				entry := strings.Trim(strings.TrimPrefix(trimmed, "- "), `"' `)
				if i := strings.Index(entry, " #"); i >= 0 {
					entry = strings.Trim(entry[:i], `"' `)
				}
				if !strings.HasPrefix(entry, "127.0.0.1:") {
					t.Errorf("compose.yaml publishes a port not bound to 127.0.0.1: %q", trimmed)
				}
				continue
			}
			inPorts = false
		}
	}
}
