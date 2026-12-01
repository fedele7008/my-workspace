package kubeaddon

import (
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// promptIndex is the prompt index, relative to MW_STATE_DIR: one line per
// registered cluster in the layout protocol.PromptSpec describes. The core's
// mw_kube_prompt reads it on every prompt, so it must be rewritten whenever a
// cluster, its production flag or its color, or the global link changes.
const promptIndex = "kube/prompt.tsv"

// The manifest declares the prompt segment (KUBE-09, D-27). The add-on supplies
// no shell text: the core renders mw_kube_prompt from its own template and the
// add-on only keeps the index current.
func init() {
	registerHook(func(m *protocol.Manifest, _ *addonsdk.Handlers) {
		m.Prompt = &protocol.PromptSpec{Kind: protocol.PromptKubeconfig, Index: promptIndex}
	})
}
