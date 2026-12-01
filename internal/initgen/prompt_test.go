package initgen

import (
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// TestGeneratePrompt (KUBE-09, D-14, D-27): a loaded add-on that declares a
// prompt gets the core-rendered function mw_<name, - as _>_prompt reading
// <state>/<index>; init never puts it into PS1. An add-on without a prompt
// gets none, and a declared prompt whose function name a user function already
// holds is skipped with a warning naming the add-on instead of replacing it.
func TestGeneratePrompt(t *testing.T) {
	withPrompt := func(a loadedAddon, index string) loadedAddon {
		a.Manifest.Prompt = &protocol.PromptSpec{Kind: protocol.PromptKubeconfig, Index: index}
		return a
	}
	hyphen := withPrompt(fakeAddon("my-k8s", "go"), "my-k8s/prompt.tsv")
	hyphen.InitDirectives = nil // fakeAddon's MW_MY-K8S_X is not a variable name
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		return []loadedAddon{
			withPrompt(fakeAddon("kube", "go"), "kube/prompt.tsv"),
			hyphen,
			fakeAddon("plain", "go"),
		}, nil
	})
	f := newFixture(t)
	f.writeConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n  my-k8s:\n    enabled: true\n  plain:\n    enabled: true\n")
	script, stderr := f.generate(nil)
	if stderr != "" {
		t.Errorf("stderr = %q, want none", stderr)
	}
	state := filepath.Join(f.home, ".local", "state", "my-workspace")
	for _, want := range []string{
		"function mw_kube_prompt {",
		"__mw_i='" + filepath.Join(state, "kube", "prompt.tsv") + "'",
		"function mw_my_k8s_prompt {",
		"__mw_i='" + filepath.Join(state, "my-k8s", "prompt.tsv") + "'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("init lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "mw_plain_prompt") {
		t.Errorf("an add-on without a prompt got a prompt function:\n%s", script)
	}
	for _, bad := range []string{"PS1=", "PROMPT=", "PROMPT_COMMAND", "fish_prompt"} {
		if strings.Contains(script, bad) {
			t.Errorf("init touches the prompt itself (%q):\n%s", bad, script)
		}
	}
}

// TestGeneratePromptNameTaken: a user function already named mw_kube_prompt
// keeps the name; the prompt function is skipped with one warning.
func TestGeneratePromptNameTaken(t *testing.T) {
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		a := fakeAddon("kube", "go")
		a.Manifest.Prompt = &protocol.PromptSpec{Kind: protocol.PromptKubeconfig, Index: "kube/prompt.tsv"}
		return []loadedAddon{a}, nil
	})
	f := newFixture(t)
	f.writeConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n    commands:\n      go: mw_kube_prompt\n")
	script, stderr := f.generate(nil)
	if strings.Count(script, "function mw_kube_prompt {") != 1 || strings.Contains(script, "__mw_i=") {
		t.Errorf("the prompt function replaced the user's mw_kube_prompt:\n%s", script)
	}
	if !strings.Contains(stderr, "addons.kube") || !strings.Contains(stderr, "mw_kube_prompt") {
		t.Errorf("stderr = %q, want a warning naming the add-on and the function", stderr)
	}
}
