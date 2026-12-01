package kubeaddon

import (
	"encoding/json"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

// TestManifestPrompt (KUBE-09, D-27): the manifest declares the kubeconfig
// prompt with its index under the add-on's state directory, so the core
// defines mw_kube_prompt at init.
func TestManifestPrompt(t *testing.T) {
	m := Manifest("0.1.0")
	if m.Prompt == nil {
		t.Fatal("the manifest declares no prompt")
	}
	if want := (protocol.PromptSpec{Kind: protocol.PromptKubeconfig, Index: "kube/prompt.tsv"}); *m.Prompt != want {
		t.Errorf("prompt = %+v, want %+v", *m.Prompt, want)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"prompt":{"kind":"kubeconfig","index":"kube/prompt.tsv"}`) {
		t.Errorf("manifest JSON lacks the prompt declaration: %s", b)
	}
}
