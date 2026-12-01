package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The manual sandbox (test/sandbox/Dockerfile) carries the same real kubectl
// the Docker test lanes carry, plus the server binaries of three throwaway
// local clusters. This host-only test reads the Dockerfile and the sandbox
// files from the repository and fails when the kubectl pins drift from the
// ones above, when a server binary is another release, when a download is not
// checked, or when a lane stops installing kubectl or the cluster script. No
// Docker.

func readSandboxFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func TestSandboxKubePins(t *testing.T) {
	df := readSandboxFile(t, "test/sandbox/Dockerfile")
	ins := dockerInstructions(df)

	// kubectl: exactly one RUN fetches it, in the kubebin stage.
	var stage string
	var kubectlRuns []string
	for _, in := range ins {
		if strings.HasPrefix(in, "FROM ") {
			stage = in
		}
		if strings.HasPrefix(in, "RUN ") && strings.Contains(in, baseURL+"${KARCH}/kubectl\"") {
			kubectlRuns = append(kubectlRuns, in)
			if !strings.HasSuffix(stage, " AS kubebin") {
				t.Errorf("the kubectl fetch is in stage %q, want the kubebin stage", stage)
			}
		}
	}
	if len(kubectlRuns) != 1 {
		t.Fatalf("test/sandbox/Dockerfile has %d RUN(s) fetching %s, want exactly 1", len(kubectlRuns), baseURL+"${KARCH}/kubectl")
	}
	run := kubectlRuns[0]

	if kubectlVersion != "v1.37.3" {
		t.Errorf("generator release %q, want v1.37.3", kubectlVersion)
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
	check := strings.Index(run, `| sha256sum -c -`)
	keep := strings.Index(run, "install ")
	if check < 0 || keep < 0 || keep < check {
		t.Errorf("the kubectl fetch must verify with sha256sum -c - before it installs the binary")
	}

	// The server binaries come from the same release and the same host.
	for _, name := range []string{"kube-apiserver", "kube-controller-manager", "kube-scheduler"} {
		url := baseURL + "${KARCH}/" + name
		if !strings.Contains(df, url) {
			t.Errorf("the Dockerfile does not download %s from %s", name, url)
		}
	}

	// Every download is checked before it is kept, wherever it is.
	for _, in := range ins {
		if !strings.HasPrefix(in, "RUN ") || !strings.Contains(in, "curl -") {
			continue
		}
		if !strings.Contains(in, "| sha256sum -c -") {
			t.Errorf("a RUN downloads with curl but has no `| sha256sum -c -`: %.100s...", in)
		}
	}

	// Both lanes install kubectl and the local-cluster binaries.
	if n := strings.Count(df, "COPY --from=kubebin /out/bin/kubectl /usr/local/bin/kubectl"); n != 2 {
		t.Errorf("%d lane(s) copy kubectl to /usr/local/bin/kubectl, want 2 (latest and min)", n)
	}
	if n := strings.Count(df, "COPY --from=kubebin /out/lib/ /usr/local/lib/mw-sandbox-kube/"); n != 2 {
		t.Errorf("%d lane(s) copy the server binaries to /usr/local/lib/mw-sandbox-kube/, want 2 (latest and min)", n)
	}

	// Both lanes install the cluster script, which is POSIX sh; the lane check
	// script is POSIX sh as well.
	if n := strings.Count(df, "COPY --chmod=0755 test/sandbox/mw-sandbox-kube /usr/local/bin/mw-sandbox-kube"); n != 2 {
		t.Errorf("%d lane(s) copy mw-sandbox-kube to /usr/local/bin/mw-sandbox-kube, want 2 (latest and min)", n)
	}
	for _, rel := range []string{"test/sandbox/mw-sandbox-kube", "test/sandbox/kube-check.sh"} {
		if !strings.HasPrefix(readSandboxFile(t, rel), "#!/bin/sh\n") {
			t.Errorf("%s does not start with #!/bin/sh", rel)
		}
	}
}
