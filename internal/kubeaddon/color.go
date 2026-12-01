package kubeaddon

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
)

func init() {
	registerVerb(verb{name: "color", run: (*App).setColor, spec: colorSpec})
}

// colorNone is the word that removes a cluster's color.
const colorNone = "none"

// colorSpec is the one definition of `kube color`. The usage line lists the
// six colors (red, green, yellow, blue, magenta, cyan) and none.
func colorSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:      "color",
		Summary:  "set the prompt color of a cluster (production stays red)",
		Usage:    "color <name> " + strings.Join(append(slices.Clone(clusterColors), colorNone), "|"),
		Examples: []string{"color staging yellow", "color staging none"},
		Flags:    pflag.NewFlagSet("color", pflag.ContinueOnError),
		MinArgs:  2,
		MaxArgs:  2,
	}
}

// errNoSuchCluster is an edit that found no entry with the name.
var errNoSuchCluster = errors.New("no such cluster")

// setColor is `kube color NAME COLOR|none` (D-16): it stores one of the six
// colors in the entry's color key, or removes the key for none, through
// editRegistry, so the prompt index changes in the same locked edit. The
// prompt shows a production cluster in red whatever is set, and the command
// says so. An unknown color is a usage error (exit 2) whose usage line lists
// the colors; an unknown name exits 1 with the ls hint.
func (a *App) setColor(args []string) int {
	spec := colorSpec()
	args, code, done := spec.Parse(a.Ctx, "kube", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	name, color := args[0], args[1]
	if color != colorNone && !slices.Contains(clusterColors, color) {
		return spec.UsageError(a.Stderr, a.Ctx, "kube", fmt.Errorf("unknown color %q", clip(color, 20)))
	}
	shown := clip(name, 32)
	var c Cluster
	err := a.editRegistry(func(r *Registry, root *yamlio.Node) error {
		found, ok := findCluster(*r, name)
		node := clusterNode(root, name)
		if !ok || node == nil {
			return errNoSuchCluster
		}
		c = found
		if color == colorNone {
			yamlio.MapDelete(node, "color")
		} else {
			yamlio.MapSetScalar(node, "color", color)
		}
		return nil
	})
	switch {
	case errors.Is(err, errNoSuchCluster):
		a.errf("color: no cluster %q; see: %s ls\n", shown, a.name("kube"))
		return 1
	case err != nil:
		a.errf("color: %s\n", matcher.Sanitize(err.Error()))
		return 1
	}
	switch {
	case color == colorNone:
		fmt.Fprintf(a.Stderr, "%s has no color now\n", shown)
	case c.IsProduction():
		fmt.Fprintf(a.Stderr, "%s: color %s saved\n", shown, color)
	default:
		fmt.Fprintf(a.Stderr, "%s shows in %s in the prompt\n", shown, color)
	}
	if c.IsProduction() {
		fmt.Fprintf(a.Stderr, "%s is production: the prompt shows it in red\n", shown)
	}
	return 0
}
