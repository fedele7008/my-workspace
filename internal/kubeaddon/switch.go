package kubeaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
// errors and flags. unset receives --unset, global --global.
func switchSpec(name string, unset, global *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.BoolVar(unset, "unset", false, "drop this terminal's cluster; it follows ~/.kube/config again")
	fs.BoolVar(global, "global", false, "also point ~/.kube/config at it, for every terminal")
	return addonsdk.CommandSpec{
		Summary:  "switch this terminal to a cluster; no name opens the picker",
		Usage:    "[<name>] [--global] [--unset]",
		Examples: []string{"dev-us", "prod", "dev-us --global", "--unset"},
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
// (D-28). Namespaces are not touched (D-18). --global also points
// ~/.kube/config at the cluster's file for every terminal (KUBE-03, D-05).
func (a *App) switchCluster(args []string) int {
	var unset, global bool
	spec := switchSpec(a.name("switch"), &unset, &global)
	args, code, done := spec.Parse(a.Ctx, "switch", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	if unset {
		if global {
			return spec.UsageError(a.Stderr, a.Ctx, "switch", errors.New("--unset and --global do not go together"))
		}
		if len(args) > 0 {
			return spec.UsageError(a.Stderr, a.Ctx, "switch", errors.New("--unset takes no cluster name"))
		}
		code := a.unsetCluster()
		a.refreshPromptIndex()
		return code
	}
	switchFn := a.switchTo
	if global {
		switchFn = a.switchGlobalTo
	}
	// Every switch, done or not, rewrites the prompt index from the files as
	// they are now (D-27), so a deleted or stale index heals here too.
	to := func(c Cluster) int {
		code := switchFn(c)
		a.refreshPromptIndex()
		return code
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
			return to(cands[0])
		}
	}
	c, code := a.pickCluster(cands, query)
	if code != 0 {
		return code
	}
	return to(c)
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
		if c.IsProduction() {
			it.Tone = protocol.ToneDanger // red in the picker; the PROD cell says it in text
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
	if !a.fileOK(c) {
		return 1
	}
	return a.exportCluster(c)
}

// fileOK checks that c's kubeconfig is still a regular file (D-06); when not,
// it refuses on two lines with the re-add hint.
func (a *App) fileOK(c Cluster) bool {
	name := matcher.Sanitize(c.Name)
	if fi, err := os.Stat(c.Kubeconfig); err != nil || !fi.Mode().IsRegular() {
		why := "is missing"
		if err == nil {
			why = "is not a regular file"
		}
		a.errf("%s: %s %s\n", name, matcher.Sanitize(c.Kubeconfig), why)
		a.errf("fix it with: %s add %s NEWPATH\n", a.name("kube"), name)
		return false
	}
	return true
}

// switchGlobalTo is kc NAME --global (KUBE-03, D-05): after the D-06 check, a
// production cluster asks for its typed name on the terminal (no terminal
// refuses, D-13); then ~/.kube/config is swapped to the cluster's file under
// the global lock and the name recorded, the user is told where a real file's
// backup is (or what an unregistered link pointed at), and this terminal
// switches too, with the same exports as kc NAME.
func (a *App) switchGlobalTo(c Cluster) int {
	if !a.fileOK(c) {
		return 1
	}
	if c.IsProduction() {
		ok, haveTTY := typedName(a.globalBanner(c), c.Name)
		switch {
		case !haveTTY:
			a.errf("blocked: no terminal to confirm on\n")
			return 1
		case !ok:
			a.errf("cancelled\n")
			return 1
		}
	}
	backup, previous, err := globalSwitch(a.StateDir, a.Home, c)
	if backup != "" {
		// Said even when the swap then failed: the backup exists either way.
		a.errf("your previous ~/.kube/config is saved as\n")
		a.errf("  %s\n", matcher.Sanitize(collapseHome(backup, a.Home)))
	}
	var serr *stateError
	switch {
	case errors.As(err, &serr):
		a.errf("warning: %v\n", serr)
	case err != nil:
		a.errf("%v\n", err)
		return 1
	}
	if previous != "" && !a.registeredFile(previous) {
		a.errf("~/.kube/config no longer points at\n")
		a.errf("  %s (that file is untouched)\n", matcher.Sanitize(collapseHome(previous, a.Home)))
	}
	if code := a.exportCluster(c); code != 0 {
		return code
	}
	a.errf("~/.kube/config now points at it (every terminal without its own)\n")
	return 0
}

// globalBanner is the confirm text of a production global switch (D-13,
// D-26), written to the terminal by typedName.
func (a *App) globalBanner(c Cluster) string {
	prod := "PRODUCTION"
	if a.Getenv("NO_COLOR") == "" {
		prod = "\x1b[1;31mPRODUCTION\x1b[0m"
	}
	head := "  " + prod + "  " + matcher.Sanitize(c.Name)
	if c.Server != "" {
		head += "  (" + matcher.Sanitize(c.Server) + ")"
	}
	return "\n" + head + "\n  every terminal will use it (~/.kube/config)" +
		"\n\n  Type the cluster name to run it, or press Enter to cancel:\n  > "
}

// registeredFile reports whether path (a symlink's text, relative to ~/.kube
// when not absolute) is the kubeconfig file of a registered cluster. An
// unreadable registry knows no file.
func (a *App) registeredFile(path string) bool {
	if !filepath.IsAbs(path) {
		path = filepath.Join(a.Home, ".kube", path)
	}
	r, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		return false
	}
	pfi, perr := os.Stat(path)
	for _, c := range r.Clusters {
		if c.Kubeconfig == path {
			return true
		}
		if perr == nil {
			if cfi, err := os.Stat(c.Kubeconfig); err == nil && os.SameFile(pfi, cfi) {
				return true
			}
		}
	}
	return false
}

// exportCluster emits the three exports for c and says where the terminal
// went.
func (a *App) exportCluster(c Cluster) int {
	name := matcher.Sanitize(c.Name)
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
