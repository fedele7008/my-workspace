package shelltest

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"my-workspace/internal/yamlio"
)

// enableRepo turns the repo add-on on in config.yaml. repo.yaml is not written:
// the add-on creates it on the first registration.
func enableRepo(h *Home) {
	h.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n")
}

// TestRepoTracer: a live shell with addons.repo.enabled gets the functions repo
// and rj (D-01); `repo add` registers an existing clone from flags and `rj p72`
// changes the live shell's directory to it (REPO-03, REPO-05).
func TestRepoTracer(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			h.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.10\n")
			s := Start(t, h, sh, Interactive, StartOpts{})

			for _, fn := range []string{"repo", "rj"} {
				if got := s.TypeOf(fn); got != "function" {
					t.Fatalf("type of %s = %q, want function\ntranscript:\n%s", fn, got, s.Transcript())
				}
			}
			r := s.Run("repo add --path " + h.Path("work/prod-7.2") +
				" --alias p72 --project prod --version 7.10" +
				" --remote git@example.com:team/prod.git --ref release/7.10")
			if r.RC != 0 {
				t.Fatalf("repo add rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			r = s.Run("rj p72")
			if r.RC != 0 {
				t.Fatalf("rj p72 rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if want := h.Path("work/prod-7.2"); r.PWD != want {
				t.Fatalf("PWD after rj p72 = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
			yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
			for _, want := range []string{"parent: ~/work", `version: "7.10"`, "alias: p72", "dir: prod-7.2"} {
				if !strings.Contains(yaml, want) {
					t.Errorf("repo.yaml lacks %q:\n%s", want, yaml)
				}
			}
		})
	}
}

// TestRepoConcurrentAdd (CONF-03, SC4): sixteen concurrent registrations, each a
// real `my-workspace run repo repo -- add` process, all succeed, and repo.yaml
// then holds exactly sixteen profiles with sixteen distinct aliases.
func TestRepoConcurrentAdd(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	enableRepo(h)
	const n = 16
	type result struct {
		rc     int
		stderr string
	}
	results := make([]result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("c%02d", i)
		h.WriteFile("work/"+name+"/.git/HEAD", "ref: refs/heads/main\n")
	}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := fmt.Sprintf("c%02d", i)
			cmd := exec.Command(coreBin, "run", "repo", "repo", "--", "add",
				"--path", h.Path("work/"+name), "--alias", name, "--project", "p",
				"--version", fmt.Sprint(i), "--remote", "r", "--ref", "main")
			cmd.Dir = h.Dir
			cmd.Env = h.Env()
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			rc := 0
			if err := cmd.Run(); err != nil {
				ee, ok := err.(*exec.ExitError)
				if !ok {
					results[i] = result{-1, err.Error()}
					return
				}
				rc = ee.ExitCode()
			}
			results[i] = result{rc, stderr.String()}
		}()
	}
	wg.Wait()
	for i, r := range results {
		if r.rc != 0 {
			t.Errorf("add c%02d: rc = %d\n%s", i, r.rc, r.stderr)
		}
	}
	var doc struct {
		Profiles []struct {
			Alias string `yaml:"alias"`
		} `yaml:"profiles"`
	}
	data := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
	if err := yamlio.Unmarshal([]byte(data), &doc); err != nil {
		t.Fatalf("repo.yaml does not parse: %v\n%s", err, data)
	}
	seen := map[string]bool{}
	for _, p := range doc.Profiles {
		seen[p.Alias] = true
	}
	if len(doc.Profiles) != n || len(seen) != n {
		t.Fatalf("repo.yaml has %d profiles with %d distinct aliases, want %d of each\n%s", len(doc.Profiles), len(seen), n, data)
	}
}
