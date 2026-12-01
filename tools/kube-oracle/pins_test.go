package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The real kubectl the Docker lanes carry (test/docker/Dockerfile, plan 05-12)
// and the binary this generator reads must be the same release with the same
// sha256 values. This host-only test reads the Dockerfile from the repository
// and fails on any drift (T-05-34). No Docker.

// dockerInstructions splits a Dockerfile into its instructions, joining
// backslash-continued lines and dropping comment lines.
func dockerInstructions(df string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(df, "\n") {
		trimmed := strings.TrimSpace(line)
		if cur.Len() == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "#")) {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			cur.WriteString(strings.TrimSuffix(line, "\\"))
			cur.WriteString(" ")
			continue
		}
		cur.WriteString(line)
		out = append(out, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func TestKubectlPins(t *testing.T) {
	b, err := os.ReadFile("../../test/docker/Dockerfile")
	if err != nil {
		t.Fatalf("read test/docker/Dockerfile: %v", err)
	}
	df := string(b)
	if n := strings.Count(df, "dl.k8s.io"); n != 1 {
		t.Fatalf("test/docker/Dockerfile names dl.k8s.io %d time(s), want exactly 1 (the kubectl fetch)", n)
	}

	// Find the one RUN that fetches kubectl, and the stage it belongs to.
	var run, stage string
	for _, ins := range dockerInstructions(df) {
		if strings.HasPrefix(ins, "FROM ") {
			stage = ins
		}
		if strings.Contains(ins, "dl.k8s.io") {
			run = ins
			break
		}
	}
	if !strings.HasPrefix(run, "RUN ") {
		t.Fatalf("the kubectl fetch is not a RUN instruction: %q", run)
	}
	if !strings.HasSuffix(stage, " AS build") {
		t.Errorf("the kubectl fetch is in stage %q, want the build stage (lanes copy /out from it)", stage)
	}

	// The URL: the generator's release and base URL, the arch from the case.
	url := baseURL + "${KARCH}/kubectl"
	if !strings.Contains(baseURL, "/"+kubectlVersion+"/") || kubectlVersion != "v1.37.3" {
		t.Errorf("generator release %q / base URL %q, want v1.37.3", kubectlVersion, baseURL)
	}
	if !strings.Contains(run, `"`+url+`"`) {
		t.Errorf("the kubectl fetch does not download %q", url)
	}

	// One case arm per pinned arch, each with the generator's sha256.
	unameOf := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}
	arm := regexp.MustCompile(`(\w+)\)\s+KARCH=(\w+)\s+KSHA=([0-9a-f]+)\s*;;`)
	arms := arm.FindAllStringSubmatch(run, -1)
	if len(arms) != len(pins) {
		t.Errorf("the kubectl fetch has %d arch case arm(s), want %d (one per pin)", len(arms), len(pins))
	}
	got := map[string]string{}
	for _, m := range arms {
		uname, arch, sum := m[1], m[2], m[3]
		if unameOf[arch] != uname {
			t.Errorf("case arm %s) sets KARCH=%s, want uname %q for it", uname, arch, unameOf[arch])
		}
		if _, dup := got[arch]; dup {
			t.Errorf("KARCH=%s has two case arms", arch)
		}
		got[arch] = sum
	}
	for _, p := range pins {
		sum, ok := got[p.Arch]
		switch {
		case !ok:
			t.Errorf("no case arm for pinned arch %s", p.Arch)
		case sum != p.SHA256:
			t.Errorf("Dockerfile sha256 for %s = %s, generator pin = %s", p.Arch, sum, p.SHA256)
		}
	}
	if !regexp.MustCompile(`\*\)\s+echo "[^"]*"\s+>&2;\s+exit 1\s*;;`).MatchString(run) {
		t.Errorf("the kubectl fetch has no default case arm that exits 1")
	}

	// The download is checked before it is kept, and lands where lanes look.
	check := strings.Index(run, `| sha256sum -c -`)
	keep := strings.Index(run, "/out/fixtures/real/kubectl")
	if check < 0 || keep < 0 || keep < check {
		t.Errorf("the kubectl fetch must verify with sha256sum -c - before installing /out/fixtures/real/kubectl")
	}
}
