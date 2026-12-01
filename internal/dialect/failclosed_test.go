package dialect

import (
	"strings"
	"testing"
)

// TestRenderWrapFailClosed (WRAP-04, T-05-01): a fail-closed wrapper refuses in
// both branches instead of running the wrapped command, passes --fail-closed to
// the core, names the escape hatch only when there is one, and a wrapper that is
// not fail-closed renders exactly as before.
func TestRenderWrapFailClosed(t *testing.T) {
	const core = "/opt/mw/bin/my-workspace"
	base := FunctionSpec{Name: "kubectl", Addon: "kube", CommandID: "kubectl", Wrap: "kubectl", Kind: KindWrap}
	closed := base
	closed.FailClosed = true
	withHatch := closed
	withHatch.Original = "kubectl-ordinary"

	// What each shell's core call and wrapped-command run look like.
	calls := map[Shell]struct{ call, runsOriginal string }{
		Bash: {`MW_SHELL=bash '/opt/mw/bin/my-workspace' run --wrap 'kubectl' --fail-closed 'kube' 'kubectl' -- "$@"`, `\command 'kubectl'`},
		Zsh:  {`MW_SHELL=zsh '/opt/mw/bin/my-workspace' run --wrap 'kubectl' --fail-closed 'kube' 'kubectl' -- "$@"`, `\command 'kubectl'`},
		Fish: {`MW_SHELL=fish '/opt/mw/bin/my-workspace' run --wrap 'kubectl' --fail-closed 'kube' 'kubectl' -- $argv`, `command 'kubectl'`},
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			got, err := sh.RenderWrap(core, withHatch)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				calls[sh].call,
				`core binary not found; refusing to run ''kubectl'' (it fails closed)'`,
				`mktemp failed; refusing to run ''kubectl'' (it fails closed)'`,
				`the original stays reachable as ''kubectl-ordinary'`,
				"return 127",
				"return 1\n",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("fail-closed RenderWrap lacks %q:\n%s", want, got)
				}
			}
			if n := strings.Count(got, "the original stays reachable"); n != 2 {
				t.Errorf("the escape hatch is named %d time(s), want 2 (one per refusal):\n%s", n, got)
			}
			for _, bad := range []string{"running the original", calls[sh].runsOriginal} {
				if strings.Contains(got, bad) {
					t.Errorf("fail-closed RenderWrap contains %q, it must never run the wrapped command:\n%s", bad, got)
				}
			}
			if sh == Fish {
				for _, bad := range []string{"&&", "||", "$("} {
					if strings.Contains(got, bad) {
						t.Errorf("fish RenderWrap contains %q (fish 3.1 has none of them):\n%s", bad, got)
					}
				}
			}

			noHatch, err := sh.RenderWrap(core, closed)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(noHatch, "the original stays reachable") || strings.Contains(noHatch, "kubectl-ordinary") {
				t.Errorf("fail-closed RenderWrap without Original names a hatch:\n%s", noHatch)
			}
			if !strings.Contains(noHatch, "refusing to run") || !strings.Contains(noHatch, "--fail-closed") {
				t.Errorf("fail-closed RenderWrap without Original lost the refusal:\n%s", noHatch)
			}

			// FailClosed false renders the plain wrapper byte for byte, whatever
			// Original says.
			plain, err := sh.render("wrap", struct{ Name, CorePath, Addon, CommandID, Command, Description string }{
				"kubectl", "'" + core + "'", "'kube'", "'kubectl'", "'kubectl'", "'my-workspace: kube kubectl'",
			})
			if err != nil {
				t.Fatal(err)
			}
			open := base
			open.Original = "kubectl-ordinary"
			for _, f := range []FunctionSpec{base, open} {
				got, err := sh.RenderWrap(core, f)
				if err != nil {
					t.Fatal(err)
				}
				if got != plain {
					t.Errorf("RenderWrap with FailClosed false =\n%s\nwant the plain wrapper\n%s", got, plain)
				}
				if strings.Contains(got, "--fail-closed") || strings.Contains(got, "refusing") {
					t.Errorf("plain RenderWrap mentions the fail-closed refusal:\n%s", got)
				}
			}
		})
	}

	t.Run("bad escape hatch name", func(t *testing.T) {
		bad := closed
		bad.Original = "kubectl;rm -rf x"
		if out, err := Bash.RenderWrap(core, bad); err == nil || out != "" {
			t.Errorf("RenderWrap accepted Original %q (out=%q)", bad.Original, out)
		}
	})
}

// TestRenderWrapFailClosedBranches (WRAP-04, T-05-08): in bash, zsh and fish the
// fail-closed wrapper's core-missing branch ends in return 127 and its mktemp
// branch in return 1, each after its refusal, and no line of the function runs
// the wrapped program: the only place kubectl appears outside a message is the
// core call's --wrap argument.
func TestRenderWrapFailClosedBranches(t *testing.T) {
	const core = "/opt/mw/bin/my-workspace"
	spec := FunctionSpec{Name: "kubectl", Addon: "kube", CommandID: "kubectl", Wrap: "kubectl", Kind: KindWrap, FailClosed: true, Original: "kubectl-ordinary"}
	// branch returns the lines from the first line containing open up to and
	// including the first line that is exactly close (after trimming).
	branch := func(t *testing.T, got, open, close string) string {
		t.Helper()
		var b []string
		in := false
		for _, line := range strings.Split(got, "\n") {
			if !in && strings.Contains(line, open) {
				in = true
			}
			if in {
				b = append(b, line)
				if strings.TrimSpace(line) == close {
					return strings.Join(b, "\n")
				}
			}
		}
		t.Fatalf("no branch from %q to %q in:\n%s", open, close, got)
		return ""
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			got, err := sh.RenderWrap(core, spec)
			if err != nil {
				t.Fatal(err)
			}
			closer, coreOpen, tmpOpen := "fi", "if [ ! -x '"+core+"' ]", `if [ -z "$__mw_f" ]`
			if sh == Fish {
				closer, coreOpen, tmpOpen = "end", "if test ! -x '"+core+"'", `if test -z "$__mw_f"`
			}
			coreBranch := branch(t, got, coreOpen, closer)
			for _, want := range []string{"core binary not found; refusing to run", "return 127"} {
				if !strings.Contains(coreBranch, want) {
					t.Errorf("the core-missing branch lacks %q:\n%s", want, coreBranch)
				}
			}
			tmpBranch := branch(t, got, tmpOpen, closer)
			for _, want := range []string{"mktemp failed; refusing to run", "return 1\n"} {
				if !strings.Contains(tmpBranch, want) {
					t.Errorf("the mktemp branch lacks %q:\n%s", want, tmpBranch)
				}
			}
			if !strings.Contains(got, "--fail-closed") {
				t.Errorf("the core call lacks --fail-closed:\n%s", got)
			}
			for _, line := range strings.Split(got, "\n") {
				w := strings.TrimSpace(line)
				w = strings.TrimPrefix(w, `\`)
				for _, bad := range []string{"command 'kubectl'", "command kubectl", "'kubectl' ", "kubectl ", "exec "} {
					if strings.HasPrefix(w, bad) {
						t.Errorf("line %q runs the wrapped program", line)
					}
				}
				if strings.Contains(w, "kubectl") && !strings.Contains(w, "my-workspace") && !strings.HasPrefix(w, "function kubectl") && !strings.HasPrefix(w, "builtin unalias -- kubectl") {
					t.Errorf("line %q names kubectl outside a message, the function name or the core call", line)
				}
			}
		})
	}
}
