package kubeaddon

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// The variables a per-terminal switch owns (D-14): KUBECONFIG for kubectl and
// every other tool, and the two MW_KUBE_ names for prompts such as starship or
// p10k. They are set and removed together.
const (
	envKubeconfig = "KUBECONFIG"
	envCluster    = "MW_KUBE_CLUSTER"
	envProd       = "MW_KUBE_PROD"
)

func init() {
	registerHook(func(m *protocol.Manifest, _ *addonsdk.Handlers) {
		m.Commands = append(m.Commands, protocol.Command{ID: "switch", DefaultName: "kc", Summary: "switch this terminal to a cluster"})
	})
	commands["switch"] = (*App).switchCluster
}

// switchSpec is the one definition of the switch command: its help, usage
// errors and flags. unset receives --unset.
func switchSpec(name string, unset *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.BoolVar(unset, "unset", false, "drop this terminal's cluster; it follows ~/.kube/config again")
	return addonsdk.CommandSpec{
		Summary:  "switch this terminal to a cluster; no name opens the picker",
		Usage:    "[<name>] [--unset]",
		Examples: []string{"dev-us", "prod", "--unset"},
		Flags:    fs,
		MinArgs:  0,
		MaxArgs:  1,
	}
}

// pickFn asks the core picker for one of req's items and returns the chosen ID.
// It is a variable so host tests can answer without a core or a terminal.
var pickFn = func(a *App, req protocol.PickRequest) (string, error) { return a.Ctx.Pick(req) }

// switchCluster is the switch command (`kc`). A name that is exactly a
// registered cluster switches; otherwise a unique fuzzy hit over the names
// switches; several hits, or no name at all, open the core picker (D-04).
// Without a terminal the core lists the candidates and the exit code is
// protocol.PickExitNoTTY. A cluster whose kubeconfig is missing is refused with
// the re-add hint and no directive (D-06). The switch itself is three export
// directives for this terminal only (KUBE-02, D-14); --unset removes them
// (D-28). Namespaces are not touched (D-18).
func (a *App) switchCluster(args []string) int {
	var unset bool
	spec := switchSpec(a.name("switch"), &unset)
	args, code, done := spec.Parse(a.Ctx, "switch", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	if unset {
		if len(args) > 0 {
			return spec.UsageError(a.Stderr, a.Ctx, "switch", errors.New("--unset takes no cluster name"))
		}
		return a.unsetCluster()
	}
	r, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		a.errf("%v\n", err)
		return 1
	}
	if len(r.Clusters) == 0 {
		a.errf("no clusters yet; add one with: %s add NAME FILE\n", a.name("kube"))
		return 1
	}
	query := ""
	if len(args) == 1 {
		query = args[0]
	}
	cands := r.Clusters
	if query != "" {
		cands = resolveClusters(r.Clusters, query)
	}
	switch len(cands) {
	case 0:
		a.errf("no cluster matches %q; see: %s ls\n", matcher.Sanitize(query), a.name("kube"))
		return 1
	case 1:
		if query != "" {
			return a.switchTo(cands[0])
		}
	}
	c, code := a.pickCluster(cands, query)
	if code != 0 {
		return code
	}
	return a.switchTo(c)
}

// resolveClusters is the clusters query selects: the one whose name is exactly
// query, else every cluster whose name fuzzy-matches it, best first.
func resolveClusters(cs []Cluster, query string) []Cluster {
	names := make([]string, len(cs))
	for i, c := range cs {
		if c.Name == query {
			return []Cluster{c}
		}
		names[i] = c.Name
	}
	var out []Cluster
	for _, m := range matcher.Find(query, names) {
		out = append(out, cs[m.Index])
	}
	return out
}

// pickCluster asks the core picker over cands, pre-filtered with query, and
// returns the chosen cluster or a non-zero exit code: protocol.PickExitCancelled
// for a cancel, protocol.PickExitNoTTY without a terminal (the core has listed
// the candidates on stderr), 1 for any other failure or an id that was never
// offered.
func (a *App) pickCluster(cands []Cluster, query string) (Cluster, int) {
	req := protocol.PickRequest{
		Title:  a.name("switch") + ": choose a cluster",
		Header: []string{"NAME", "PROD", "CONTEXT", "SERVER"},
		Query:  query,
		Prompt: "> ",
		Items:  make([]protocol.PickItem, len(cands)),
	}
	byID := make(map[string]Cluster, len(cands))
	for i, c := range cands {
		byID[c.Name] = c
		it := protocol.PickItem{
			ID:     c.Name,
			Cells:  []string{c.Name, prodCell(c), c.Context, c.Server},
			Search: []string{c.Name, c.Context, c.Server},
		}
		if _, err := os.Stat(c.Kubeconfig); err != nil {
			it.Dim, it.Mark = true, a.Ctx.Symbols().Warn
		}
		req.Items[i] = it
	}
	id, err := pickFn(a, req)
	switch {
	case errors.Is(err, addonsdk.ErrCancelled):
		return Cluster{}, protocol.PickExitCancelled
	case errors.Is(err, addonsdk.ErrNoTTY):
		return Cluster{}, protocol.PickExitNoTTY
	case err != nil:
		a.errf("%v\n", err)
		return Cluster{}, 1
	}
	c, ok := byID[id]
	if !ok {
		a.errf("the picker returned an unknown choice\n")
		return Cluster{}, 1
	}
	return c, 0
}

// prodCell is the PROD column of a cluster: PROD or -.
func prodCell(c Cluster) string {
	if c.IsProduction() {
		return "PROD"
	}
	return "-"
}

// switchTo exports the three variables for c after checking that its
// kubeconfig is still a file (D-06), and says where the terminal went.
func (a *App) switchTo(c Cluster) int {
	name := matcher.Sanitize(c.Name)
	if fi, err := os.Stat(c.Kubeconfig); err != nil || !fi.Mode().IsRegular() {
		why := "is missing"
		if err == nil {
			why = "is not a regular file"
		}
		a.errf("%s: %s %s\n", name, matcher.Sanitize(c.Kubeconfig), why)
		a.errf("fix it with: %s add %s NEWPATH\n", a.name("kube"), name)
		return 1
	}
	prod, tag := "0", ""
	if c.IsProduction() {
		prod, tag = "1", " (PROD)"
	}
	for _, kv := range [][2]string{{envKubeconfig, c.Kubeconfig}, {envCluster, c.Name}, {envProd, prod}} {
		if err := a.Ctx.Export(kv[0], kv[1]); err != nil {
			a.errf("%v\n", err)
			return 1
		}
	}
	fmt.Fprintf(a.Stderr, "%s %s%s\n", a.Ctx.Symbols().Arrow, name, tag)
	return 0
}

// unsetCluster removes the three variables, so the terminal follows the
// default kubeconfig again (D-28). A KUBECONFIG the switch did not set (one
// from the shell rc) goes too, and the message says so.
func (a *App) unsetCluster() int {
	foreign := a.Getenv(envKubeconfig) != "" && a.Getenv(envCluster) == ""
	for _, n := range []string{envKubeconfig, envCluster, envProd} {
		if err := a.Ctx.Unset(n); err != nil {
			a.errf("%v\n", err)
			return 1
		}
	}
	a.errf("this terminal now follows ~/.kube/config\n")
	if foreign {
		a.errf("note: the KUBECONFIG it had (set outside %s) is unset too\n", a.name("switch"))
	}
	return 0
}

// errf prints one message on stderr, prefixed with the name of the command the
// user typed (invoked).
func (a *App) errf(format string, args ...any) {
	fmt.Fprintf(a.Stderr, "%s: "+format, append([]any{a.invoked()}, args...)...)
}

// invoked is the user's name for the command that ran; the kube command when
// the id is unset (a handler called directly by a test).
func (a *App) invoked() string {
	if a.Ctx.CommandID == "" {
		return a.name("kube")
	}
	return a.name(a.Ctx.CommandID)
}
