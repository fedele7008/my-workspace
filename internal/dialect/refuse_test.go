package dialect

import (
	"strings"
	"testing"
)

// TestRenderWrapRefuse (D-25, T-05-11, T-05-12): the refusing stub says the
// add-on did not load, refuses, points to doctor and returns 1 in every shell;
// it names the escape hatch only when there is one, never references the core
// or runs the wrapped command, and a name that could splice code is refused.
func TestRenderWrapRefuse(t *testing.T) {
	base := FunctionSpec{Name: "kubectl", Addon: "kube", CommandID: "kubectl", Wrap: "kubectl", Kind: KindRefuse, FailClosed: true}
	withHatch := base
	withHatch.Original = "kubectl-ordinary"
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			got, err := sh.RenderWrapRefuse(withHatch)
			if err != nil {
				t.Fatal(err)
			}
			head := "function kubectl {"
			if sh == Fish {
				head = "function kubectl --description "
			}
			for _, want := range []string{
				head,
				"my-workspace: kubectl: add-on ''kube'' did not load at shell start;",
				"refusing to run ''kubectl'' (it fails closed); see: my-workspace doctor",
				"the original stays reachable as ''kubectl-ordinary'",
				"return 1\n",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("RenderWrapRefuse lacks %q:\n%s", want, got)
				}
			}
			for _, bad := range []string{"my-workspace run", " run --wrap", "MW_DIRECTIVE_FILE", "command 'kubectl'", "/opt/mw"} {
				if strings.Contains(got, bad) {
					t.Errorf("RenderWrapRefuse contains %q; the stub must never call the core or run kubectl:\n%s", bad, got)
				}
			}
			if sh != Fish && !strings.HasPrefix(got, `\builtin unalias -- kubectl 2>/dev/null || :`) {
				t.Errorf("%s stub does not drop an alias of the same name first:\n%s", sh, got)
			}
			if sh == Fish {
				for _, bad := range []string{"&&", "||", "$("} {
					if strings.Contains(got, bad) {
						t.Errorf("fish stub contains %q (fish 3.1 has none of them):\n%s", bad, got)
					}
				}
			}

			noHatch, err := sh.RenderWrapRefuse(base)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(noHatch, "the original stays reachable") {
				t.Errorf("a stub with no escape hatch names one:\n%s", noHatch)
			}
			if !strings.Contains(noHatch, "return 1") {
				t.Errorf("a stub with no escape hatch does not return 1:\n%s", noHatch)
			}
		})
	}

	for _, tc := range []struct {
		name string
		spec FunctionSpec
	}{
		{"bad name", FunctionSpec{Name: "kubectl;id", Addon: "kube", Wrap: "kubectl"}},
		{"bad escape hatch", FunctionSpec{Name: "kubectl", Addon: "kube", Wrap: "kubectl", Original: "x$(id)"}},
		{"bad wrapped command", FunctionSpec{Name: "kubectl", Addon: "kube", Wrap: "-rf"}},
		{"bad add-on name", FunctionSpec{Name: "kubectl", Addon: "a\x00b", Wrap: "kubectl"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sh := range []Shell{Bash, Zsh, Fish} {
				if got, err := sh.RenderWrapRefuse(tc.spec); err == nil {
					t.Errorf("%s: RenderWrapRefuse(%+v) rendered, want an error:\n%s", sh, tc.spec, got)
				}
			}
		})
	}
}
