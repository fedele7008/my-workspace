package dialect

import (
	"regexp"
	"strings"
	"testing"
)

// promptShells are the shells with a prompt-kubeconfig template.
var promptShells = []Shell{Bash, Zsh, Fish}

// TestRenderPrompt (KUBE-09, D-27, T-05-23, T-05-24): the prompt function is
// defined under the given name, reads the quoted index path with the shell's
// own read, prints through printf %s (or set_color in fish) and runs no
// external program: no cat, awk, sed, readlink or command substitution of one,
// except the fish fallback for a fish without the path builtin. A name or an
// index path that could splice code is refused.
func TestRenderPrompt(t *testing.T) {
	const idx = "/home/u/.local/state/my-workspace/kube/prompt.tsv"
	for _, sh := range promptShells {
		t.Run(string(sh), func(t *testing.T) {
			got, err := sh.RenderPrompt("mw_kube_prompt", idx)
			if err != nil {
				t.Fatal(err)
			}
			q, _ := sh.Quote(idx)
			head := "function mw_kube_prompt {"
			if sh == Fish {
				head = "function mw_kube_prompt --description "
			}
			for _, want := range []string{head, q, "KUBECONFIG", "MW_KUBE_CLUSTER", "NO_COLOR", "[k8s:", "--ps1"} {
				if !strings.Contains(got, want) {
					t.Errorf("RenderPrompt lacks %q:\n%s", want, got)
				}
			}
			if sh != Fish && !strings.HasPrefix(got, `\builtin unalias -- mw_kube_prompt 2>/dev/null || :`) {
				t.Errorf("%s prompt does not drop an alias of the same name first:\n%s", sh, got)
			}
			if sh == Bash && !strings.Contains(got, `\001`) {
				t.Errorf("bash prompt has no \\001 marker for --ps1:\n%s", got)
			}
			if sh == Zsh && !strings.Contains(got, `%%{`) {
				t.Errorf("zsh prompt has no %%{ marker for --ps1:\n%s", got)
			}
			if sh == Fish && !strings.Contains(got, "set_color") {
				t.Errorf("fish prompt does not print colors through set_color:\n%s", got)
			}
			// No external program: every line that names one must be the fish
			// fallback, guarded by the path builtin check.
			ext := regexp.MustCompile(`\b(cat|awk|sed|readlink|realpath|head|tail|cut|grep|tr|stat|ls)\b`)
			for i, line := range strings.Split(got, "\n") {
				if !ext.MatchString(line) {
					continue
				}
				if sh == Fish && strings.Contains(line, "command readlink -- ") {
					continue
				}
				t.Errorf("%s prompt line %d runs an external program: %q", sh, i+1, line)
			}
			if sh != Fish && regexp.MustCompile(`\$\([^(]`).MatchString(got) {
				t.Errorf("%s prompt uses a command substitution (a fork):\n%s", sh, got)
			}
			if strings.Contains(got, "eval") {
				t.Errorf("%s prompt evals something:\n%s", sh, got)
			}
			if sh == Fish {
				if n := strings.Count(got, "command readlink"); n != 1 {
					t.Errorf("fish prompt has %d readlink calls, want exactly the one fallback:\n%s", n, got)
				}
				if !strings.Contains(got, "contains -- path (builtin -n)") {
					t.Errorf("fish readlink fallback is not guarded by the path builtin check:\n%s", got)
				}
			}
		})
	}

	for _, tc := range []struct{ name, fn, idx string }{
		{"bad name", "mw_kube_prompt;id", idx},
		{"name with a space", "mw kube", idx},
		{"empty name", "", idx},
		{"NUL in the index", "mw_kube_prompt", "/a\x00b"},
		{"relative index", "mw_kube_prompt", "kube/prompt.tsv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sh := range []Shell{Bash, Zsh, Fish} {
				if got, err := sh.RenderPrompt(tc.fn, tc.idx); err == nil {
					t.Errorf("%s: RenderPrompt(%q, %q) rendered, want an error:\n%s", sh, tc.fn, tc.idx, got)
				}
			}
		})
	}

	// A hostile index path stays one quoted word.
	for _, sh := range promptShells {
		got, err := sh.RenderPrompt("mw_kube_prompt", "/tmp/a'b $(id) `x`")
		if err != nil {
			t.Fatalf("%s: %v", sh, err)
		}
		q, _ := sh.Quote("/tmp/a'b $(id) `x`")
		if !strings.Contains(got, q) {
			t.Errorf("%s: the index path is not quoted as %s:\n%s", sh, q, got)
		}
	}
}
