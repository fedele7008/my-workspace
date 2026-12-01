package kubeaddon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	registerVerb(verb{name: "status", run: (*App).kubeStatus, spec: statusSpec})
}

// statusSpec is the one definition of `kube status`.
func statusSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:      "status",
		Summary:  "show the cluster of this terminal and the global one",
		Usage:    "status",
		Examples: []string{"status"},
		Flags:    pflag.NewFlagSet("status", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  0,
	}
}

// kubeStatus prints, on stdout, which cluster this terminal uses and which one
// ~/.kube/config points at (D-19):
//
//	this terminal: dev-us | follows global | unregistered KUBECONFIG (treated as production)
//	global: prod-eu (PROD) | none | ~/.kube/config is not managed (treated as production)
//
// A terminal on another cluster than the global one is normal, so nothing
// warns about it. Entries sharing one file are told apart by MW_KUBE_CLUSTER
// (this terminal) and state.json (global). A pinned entry whose file's own
// current-context is another context gets a note, since helm, k9s and scripts
// outside the wrapper use the file's context (D-23). An unusable kube.yaml
// warns on stderr and knows no cluster, so every target reads as production.
// Every shown value is cleaned of terminal controls and each line fits 80
// columns.
func (a *App) kubeStatus(args []string) int {
	if _, code, done := statusSpec().Parse(a.Ctx, "kube", args, a.Stdout, a.Stderr); done {
		return code
	}
	// status is the documented way to heal the prompt index (D-27).
	a.refreshPromptIndex()
	reg, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		a.errf("warning: kube.yaml cannot be read or is invalid (see: %s ls)\n", a.name("kube"))
		reg = Registry{}
	}
	st, err := LoadState(a.StateDir)
	if err != nil {
		a.errf("warning: %v\n", err)
	}
	var notes []Cluster

	term := "follows global"
	var files []string
	for _, p := range filepath.SplitList(a.Getenv(envKubeconfig)) {
		if p != "" {
			files = append(files, p)
		}
	}
	switch {
	case len(files) == 1 && len(entriesFor(reg, files[0])) > 0:
		cs := pickEntries(entriesFor(reg, files[0]), a.Getenv(envCluster), files[0])
		term = clusterLabels(cs)
		notes = append(notes, cs...)
	case len(files) > 0:
		term = "unregistered KUBECONFIG (treated as production)"
	}
	fmt.Fprintf(a.Stdout, "this terminal: %s\n", term)

	cfg := globalConfig(a.Home)
	target, isLink, gerr := globalFile(a.Home)
	var extra []string
	global := ""
	switch {
	case gerr != nil:
		global = "~/.kube/config cannot be used (treated as production)"
	case target == "":
		global = "none"
	case len(entriesFor(reg, cfg)) > 0:
		cs := pickEntries(entriesFor(reg, cfg), st.Global, cfg)
		global = clusterLabels(cs)
		notes = append(notes, cs...)
	case isLink:
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(cfg), target)
		}
		if _, err := os.Stat(cfg); err != nil {
			global = "~/.kube/config points at a missing file"
		} else {
			global = "~/.kube/config is not managed (treated as production)"
		}
		extra = append(extra, "  it points at "+a.shownPath(target, 63))
	default:
		global = "~/.kube/config is not managed (treated as production)"
	}
	fmt.Fprintf(a.Stdout, "global: %s\n", global)
	for _, l := range extra {
		fmt.Fprintln(a.Stdout, l)
	}

	seen := map[string]bool{}
	for _, c := range notes {
		if seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		a.pinnedNote(c)
	}
	return 0
}

// pinnedNote prints the D-23 note for c when it is pinned to a context other
// than its file's own current-context; nothing otherwise.
func (a *App) pinnedNote(c Cluster) {
	if !c.Pinned {
		return
	}
	data, err := readKubeconfig(c.Kubeconfig)
	if err != nil {
		return
	}
	k, err := ParseKubeconfig(data)
	if err != nil || k.CurrentContext == c.Context {
		return
	}
	cur := k.CurrentContext
	if cur == "" {
		cur = "(none)"
	}
	fmt.Fprintf(a.Stdout, "note: %s is pinned to context %s\n", clip(c.Name, 24), clip(c.Context, 28))
	fmt.Fprintf(a.Stdout, "  but the file's current-context is %s;\n", clip(cur, 40))
	fmt.Fprintln(a.Stdout, "  helm, k9s and scripts outside the wrapper use the file's own")
}

// entriesFor is every registered cluster whose kubeconfig is the file path
// names (by inode, through symlinks), in registry order.
func entriesFor(reg Registry, path string) []Cluster {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	var out []Cluster
	for _, c := range reg.Clusters {
		if cfi, err := os.Stat(c.Kubeconfig); err == nil && os.SameFile(fi, cfi) {
			out = append(out, c)
		}
	}
	return out
}

// pickEntries narrows entries that share one file to the one meant: the entry
// named prefer, else the single entry whose context is the file's
// current-context, else all of them.
func pickEntries(cs []Cluster, prefer, file string) []Cluster {
	if len(cs) < 2 {
		return cs
	}
	for _, c := range cs {
		if prefer != "" && c.Name == prefer {
			return []Cluster{c}
		}
	}
	if data, err := readKubeconfig(file); err == nil {
		if k, err := ParseKubeconfig(data); err == nil {
			var hit []Cluster
			for _, c := range cs {
				if c.Context == k.CurrentContext {
					hit = append(hit, c)
				}
			}
			if len(hit) == 1 {
				return hit
			}
		}
	}
	return cs
}

// clusterLabels is "name" or "name (PROD)" for each cluster, joined by " or ".
func clusterLabels(cs []Cluster) string {
	labels := make([]string, len(cs))
	for i, c := range cs {
		labels[i] = clip(c.Name, 40)
		if c.IsProduction() {
			labels[i] += " (PROD)"
		}
	}
	return strings.Join(labels, " or ")
}

// clip is s cleaned of terminal controls and cut to at most n runes, the cut
// marked with "...".
func clip(s string, n int) string {
	r := []rune(matcher.Sanitize(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-3]) + "..."
}

// shownPath is p with the home prefix as ~, cleaned, and cut from the left to
// at most n runes.
func (a *App) shownPath(p string, n int) string {
	r := []rune(matcher.Sanitize(collapseHome(p, a.Home)))
	if len(r) <= n {
		return string(r)
	}
	return "..." + string(r[len(r)-(n-3):])
}
