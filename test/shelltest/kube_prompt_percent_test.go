package shelltest

import (
	"os"
	"testing"
)

// TestKubePromptPercent (C-IN-01): in zsh, the --ps1 output of mw_kube_prompt
// goes through prompt expansion, where % starts an escape. A name in the
// prompt index that holds % (kube's own names never do, but the prompt kind
// is generic) shows as written instead of restyling or corrupting the prompt.
func TestKubePromptPercent(t *testing.T) {
	RequireContainer(t)
	t.Run(Lane(), func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n")
		h.WriteFile("kc/x.yaml", "apiVersion: v1\nkind: Config\ncurrent-context: x\n")
		h.WriteFile(".local/state/my-workspace/kube/prompt.tsv", "a%F{red}b%%c\t0\t-\t0\t"+h.Path("kc/x.yaml")+"\n")
		s := Start(t, h, Zsh, Interactive, StartOpts{ExtraEnv: []string{fakePATH, "KUBECONFIG=" + h.Path("kc/x.yaml")}})
		if got := s.TypeOf("mw_kube_prompt"); got != "function" {
			t.Fatalf("type of mw_kube_prompt = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		_ = os.Remove(h.Path("out/p"))
		mark := len(s.Transcript())
		if r := s.Run(`export NO_COLOR=1; print -rnP -- "$(mw_kube_prompt --ps1)" > "$MW_OUT/p"`); r.RC != 0 {
			t.Fatalf("print -P rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		got, _ := os.ReadFile(h.Path("out/p"))
		if want := "[k8s:a%F{red}b%%c]"; string(got) != want {
			t.Errorf("the expanded prompt is %q, want %q", got, want)
		}
	})
}
