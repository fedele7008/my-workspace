// Package kubeaddon is the kube add-on: the kubectl production guard and, in
// later plans, the cluster registry commands and the per-terminal switch. The
// logic lives here; cmd/my-workspace-kube is the entrypoint.
package kubeaddon

import (
	"slices"
	"sort"
	"strings"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// A hook lets a feature file add its manifest fields and its handler from
// init(), so no later plan edits main.go or this file.
var hooks []func(*protocol.Manifest, *addonsdk.Handlers)

// registerHook adds a hook that Manifest and Handlers apply, in registration
// order. Each feature file registers its own from init().
func registerHook(h func(*protocol.Manifest, *addonsdk.Handlers)) { hooks = append(hooks, h) }

// Manifest is the add-on's manifest: the guard command `kubectl` (which wraps
// the real kubectl, so the wrapper's id equals the wrapped command's name), plus
// everything the registered hooks add. The wrap fails closed (WRAP-04): when the
// core or this add-on cannot run, the generated wrapper refuses instead of
// running kubectl unguarded. Lifecycle, Features, Provides, Files and Wraps are
// sorted, so the order never depends on the order the feature files initialise
// in.
func Manifest(version string) protocol.Manifest {
	m := protocol.Manifest{
		Protocol: protocol.Version,
		Name:     "kube",
		Version:  version,
		Summary:  "kubectl guard and cluster switching",
		Commands: []protocol.Command{
			{ID: "kubectl", DefaultName: "kubectl", Summary: "kubectl with the production guard"},
		},
		Wraps:    []protocol.Wrap{{Command: "kubectl", Summary: "guards production clusters", FailClosed: true}},
		Features: []string{protocol.FeatureHelp},
	}
	var scratch addonsdk.Handlers
	for _, h := range hooks {
		h(&m, &scratch)
	}
	sort.Strings(m.Lifecycle)
	sort.Strings(m.Features)
	sort.Strings(m.Provides)
	m.Features = slices.Compact(m.Features)
	m.Lifecycle = slices.Compact(m.Lifecycle)
	m.Provides = slices.Compact(m.Provides)
	slices.SortFunc(m.Files, func(a, b protocol.ConfigFile) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(m.Wraps, func(a, b protocol.Wrap) int { return strings.Compare(a.Command, b.Command) })
	return m
}

// Handlers is Run plus whatever the registered hooks set.
func Handlers() addonsdk.Handlers {
	h := addonsdk.Handlers{Run: Run}
	var scratch protocol.Manifest
	for _, hook := range hooks {
		hook(&scratch, &h)
	}
	return h
}
