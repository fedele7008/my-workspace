package shelltest

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	latencyRuns = 20
	// latencyFlag is the init time above which a median is flagged in the log. It
	// never fails the run: Phase 6 owns the budget (SHELL-08).
	latencyFlag = 20 * time.Millisecond

	// completeRuns and completeDeadline belong to TestCompleteLatency: the number of
	// timed Tab answers, and the completion deadline (addon.CompleteTimeout) above
	// which the shell would be given nothing.
	completeRuns     = 15
	completeProfiles = 200
	completeDeadline = 500 * time.Millisecond
)

// median is the median of ds: the mean of the two middle values for an even
// count.
func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// timeRuns runs build() latencyRuns times, each as a fresh pty-less process in
// the home with its explicit environment, and returns every wall time. A
// non-zero exit or any output fails the test: a latency of a broken init would
// mean nothing. tolerateStatus1 accepts exit status 1 with no output, for a fish
// eval: fish's `source` returns the status of the last statement of the init
// script, and the idempotent path_prepend line (`contains ...; or set -gx PATH ...`)
// leaves status 1 on a fresh shell. That is a status nobody reads in an rc file,
// recorded in deferred-items.md, and it has nothing to do with the timing.
func timeRuns(t *testing.T, h *Home, tolerateStatus1 bool, build func() *exec.Cmd) []time.Duration {
	t.Helper()
	return timeRunsN(t, h, latencyRuns, tolerateStatus1, build)
}

// timeRunsN is timeRuns with the number of runs. Entries the command already has
// in its Env come after the home's, so a command can set a variable of its own.
func timeRunsN(t *testing.T, h *Home, runs int, tolerateStatus1 bool, build func() *exec.Cmd) []time.Duration {
	t.Helper()
	out := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		cmd := build()
		cmd.Dir = h.Dir
		cmd.Env = append(append(h.Env(), "XDG_DATA_HOME="+h.Path(".local/share")), cmd.Env...)
		begin := time.Now()
		b, err := cmd.CombinedOutput()
		took := time.Since(begin)
		if err != nil {
			ee, ok := err.(*exec.ExitError)
			if !(tolerateStatus1 && ok && ee.ExitCode() == 1 && len(b) == 0) {
				t.Fatalf("%v: %v\n%s", cmd.Args, err, b)
			}
		}
		out = append(out, took)
	}
	return out
}

// TestInitLatency records how long shell start takes per lane and shell, with
// the example add-on enabled and a warm manifest cache: the median of 20 direct
// runs of `my-workspace init <sh>` (kind=init) and the median of 20 full evals of
// that output in a fresh shell (kind=eval). It only logs. A median above 20 ms is
// flagged and does not fail the run, because Phase 6 owns the budget (SHELL-08).
func TestInitLatency(t *testing.T) {
	RequireContainer(t)
	t.Run(Lane(), func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			t.Run(string(sh), func(t *testing.T) {
				h := NewHome(t)
				writeInitExample(h, "", "")

				initCmd := func() *exec.Cmd { return exec.Command(coreBin, "init", string(sh)) }
				// Warm the manifest cache so every measured run is a cache hit.
				warm := initCmd()
				warm.Dir = h.Dir
				warm.Env = h.Env()
				if b, err := warm.CombinedOutput(); err != nil {
					t.Fatalf("warm-up init: %v\n%s", err, b)
				}

				evalCmd := func() *exec.Cmd {
					switch sh {
					case Bash:
						return exec.Command("bash", "--norc", "--noprofile", "-c", `eval "$(my-workspace init bash)"`)
					case Zsh:
						return exec.Command("zsh", "-f", "-c", `eval "$(my-workspace init zsh)"`)
					}
					return exec.Command("fish", "-c", "my-workspace init fish | source")
				}

				for _, k := range []struct {
					kind  string
					build func() *exec.Cmd
				}{{"init", initCmd}, {"eval", evalCmd}} {
					m := median(timeRuns(t, h, k.kind == "eval" && sh == Fish, k.build))
					t.Logf("init-latency lane=%s shell=%s kind=%s median=%s", Lane(), sh, k.kind, m)
					if m > latencyFlag {
						t.Logf("FLAG init-latency above 20ms: lane=%s shell=%s kind=%s median=%s", Lane(), sh, k.kind, m)
					}
				}
			})
		}
	})
}

// TestCompleteLatency (Pitfall 7, D-09) records how long one Tab takes on a large
// registry: the median of 15 runs of the `__complete-fn repo jump` call a stub
// makes, with the repo add-on enabled, 200 profiles and a warm manifest cache. It
// logs the median and the slowest run per lane and fails only when the median is
// above the completion deadline: past it the add-on call is cut off and the shell
// is given nothing, so Tab would silently stop working.
func TestCompleteLatency(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	enableRepo(h)
	var yaml strings.Builder
	yaml.WriteString("schema: 1\nprofiles:\n")
	for i := 0; i < completeProfiles; i++ {
		fmt.Fprintf(&yaml, "  - alias: p%03d\n    parent: ~/work\n    dir: prod-%d\n    project: prod\n    version: \"%d.%d\"\n", i, i, i/10, i%10)
	}
	h.WriteFile(".config/my-workspace/repo.yaml", yaml.String())

	complete := func() *exec.Cmd {
		cmd := exec.Command(coreBin, "__complete-fn", "repo", "jump", "--", "")
		cmd.Env = []string{"MW_SHELL=bash"}
		return cmd
	}
	// Warm the manifest cache, and prove the call answers what is being timed.
	warm := complete()
	warm.Dir = h.Dir
	warm.Env = append(h.Env(), "MW_SHELL=bash")
	out, err := warm.CombinedOutput()
	if err != nil {
		t.Fatalf("warm-up __complete-fn: %v\n%s", err, out)
	}
	if n := strings.Count(string(out), "\n"); n < completeProfiles {
		t.Fatalf("__complete-fn answered %d lines for %d profiles; the timing would mean nothing\n%.400s", n, completeProfiles, out)
	}

	runs := timeRunsN(t, h, completeRuns, false, complete)
	m := median(runs)
	slowest := runs[0]
	for _, d := range runs {
		slowest = max(slowest, d)
	}
	t.Logf("complete-latency lane=%s profiles=%d runs=%d median=%s slowest=%s", Lane(), completeProfiles, completeRuns, m, slowest)
	if m > completeDeadline {
		t.Errorf("complete-latency above the %s completion deadline: lane=%s median=%s", completeDeadline, Lane(), m)
	}
}
