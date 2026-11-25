// Package rbtaddon is the rbt add-on: the `rbt` wrapper that applies the right
// review profile and the `review` command that holds the tool's own verbs. The
// logic lives here; cmd/my-workspace-rbt is the entrypoint.
package rbtaddon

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

// Manifest is the add-on's manifest: the wrapper command `rbt` (which wraps the
// real rbt, so the wrapper's id equals the wrapped command's name) and the verbs
// command `review`, plus everything the registered hooks add. Lifecycle, Features,
// Provides, Files and Wraps are sorted, so the order never depends on the order
// the feature files initialise in.
func Manifest(version string) protocol.Manifest {
	m := protocol.Manifest{
		Protocol: protocol.Version,
		Name:     "rbt",
		Version:  version,
		Summary:  "rbt wrapper and review aliases",
		Commands: []protocol.Command{
			{ID: "rbt", DefaultName: "rbt", Summary: "rbt with your review profile applied"},
			{ID: "review", DefaultName: "review", Summary: "review profiles, links, bugs and aliases"},
		},
		Wraps:    []protocol.Wrap{{Command: "rbt", Summary: "applies rbt profiles"}},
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
