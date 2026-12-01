package kubeaddon

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/internal/table"
	"my-workspace/internal/ttyio"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	registerHook(func(m *protocol.Manifest, _ *addonsdk.Handlers) {
		m.Commands = append(m.Commands, protocol.Command{ID: "kube", DefaultName: "kube", Summary: "manage the clusters kc switches to"})
	})
	commands["kube"] = (*App).kube
	registerVerb(verb{name: "add", run: (*App).addCluster, spec: func() addonsdk.CommandSpec { var s string; var c bool; return addSpec("kube", &s, &c) }})
	registerVerb(verb{name: "ls", run: (*App).listClusters, spec: lsSpec})
	registerVerb(verb{name: "prod", run: (*App).prodCluster, spec: func() addonsdk.CommandSpec { var b bool; return prodSpec("kube", &b) }})
}

// verb is one verb of the kube command. Each verb registers itself from init(),
// so a later verb (import, rm, status, color) never edits the dispatch.
type verb struct {
	name string
	run  func(a *App, args []string) int
	// spec builds a fresh CommandSpec whose flags are bound to throwaway values,
	// for the overview and for flag completion.
	spec func() addonsdk.CommandSpec
}

var verbs []verb

func registerVerb(v verb) { verbs = append(verbs, v) }

func findVerb(name string) (verb, bool) {
	for _, v := range verbs {
		if v.name == name {
			return v, true
		}
	}
	return verb{}, false
}

// getwd is the working directory a relative FILE is made absolute against; a
// test replaces it.
var getwd = os.Getwd

// confirmFn asks a y/N question on the terminal (ttyio.Confirm); a test
// replaces it.
var confirmFn = ttyio.Confirm

// kubeSpec is the kube command's own usage line, for its usage errors.
func kubeSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{Usage: "<verb> [args]", Flags: pflag.NewFlagSet("kube", pflag.ContinueOnError)}
}

// kube runs the manage command: no verb prints the overview on stderr and exits
// 2, a help word prints it on stdout and exits 0, a registered verb runs, and
// anything else is the three-line usage error.
func (a *App) kube(args []string) int {
	if len(args) == 0 {
		a.kubeOverview(a.Stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		a.kubeOverview(a.Stdout)
		return 0
	}
	if v, ok := findVerb(args[0]); ok {
		return v.run(a, args[1:])
	}
	word := fmt.Sprintf("unknown verb %q", args[0])
	if strings.HasPrefix(args[0], "-") {
		word = fmt.Sprintf("unknown flag %q", args[0])
	}
	return kubeSpec().UsageError(a.Stderr, a.Ctx, "kube", errors.New(word))
}

// kubeOverview lists the verbs, in the user's own command names.
func (a *App) kubeOverview(w io.Writer) {
	kube := a.name("kube")
	fmt.Fprintf(w, "usage: %s <verb> [args]\n", kube)
	fmt.Fprintf(w, "manage the clusters %s switches to and %s guards\n\n", a.name("switch"), a.name("kubectl"))
	fmt.Fprintln(w, "verbs:")
	width := 0
	for _, v := range verbs {
		width = max(width, len(v.name))
	}
	for _, v := range verbs {
		fmt.Fprintf(w, "  %-*s  %s\n", width, v.name, v.spec().Summary)
	}
	fmt.Fprintf(w, "\nrun '%s <verb> -h' for a verb's help\n", kube)
}

// addSpec is the one definition of `kube add`. ctx receives --context, cp
// --copy.
func addSpec(name string, ctx *string, cp *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.StringVar(ctx, "context", "", "register this context of the file and pin it")
	fs.BoolVar(cp, "copy", false, "keep a private copy of the file and use that")
	return addonsdk.CommandSpec{
		Sub:      "add",
		Summary:  "register a kubeconfig file as a cluster (new ones are production)",
		Usage:    "add <name> <file> [--context CTX] [--copy]",
		Examples: []string{"add dev-us ~/kc/dev-us.yaml", "add shared-prod ~/kc/shared.yaml --context prod", "add ops ~/Downloads/ops.yaml --copy"},
		Flags:    fs,
		MinArgs:  2,
		MaxArgs:  2,
	}
}

// addCluster registers NAME for FILE (D-02 pointed mode, D-17). FILE is made
// absolute and clean (not resolved: the user's symlink stays theirs); it must
// be a readable regular file, a symlink to one counts, that parses as a
// kubeconfig. The context is --context (the entry is then pinned) or the
// file's current-context; the server is read from the file. A new NAME is
// written without a production key, so it is production (KUBE-01). An existing
// NAME gets the new target in place, keeps its color and policy, and loses its
// production key: re-adding only ever errs toward production (D-06 fix-it
// path, T-05-06).
//
// With --copy (D-02 copy mode) the bytes just read and checked are written to
// <config>/kube/NAME.yaml (copyKubeconfig's rules) inside the registry's lock,
// and the entry points at the copy with copied: true. Re-adding a copied NAME
// replaces its own copy; a file there that no entry owns is never replaced.
// A re-add that drops an entry's copy keeps the file and says so.
func (a *App) addCluster(args []string) int {
	var ctxFlag string
	var copyFlag bool
	spec := addSpec(a.name("kube"), &ctxFlag, &copyFlag)
	args, code, done := spec.Parse(a.Ctx, "kube", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	name, file := args[0], args[1]
	if !clusterNamePattern.MatchString(name) {
		return spec.UsageError(a.Stderr, a.Ctx, "kube", fmt.Errorf("invalid name %q: use a-z, 0-9, '.', '_' or '-' (at most 64)", name))
	}
	if file == "" || hasControl(file) {
		a.errf("add: the file path is empty or holds a control character\n")
		return 1
	}
	if hasControl(ctxFlag) {
		a.errf("add: the context holds a control character\n")
		return 1
	}
	abs := file
	if !filepath.IsAbs(abs) {
		wd, err := getwd()
		if err != nil {
			a.errf("add: cannot find the working directory: %v\n", err)
			return 1
		}
		abs = filepath.Join(wd, abs)
	}
	abs = filepath.Clean(abs)
	shown := a.shownPath(abs, 40)
	if !copyFlag && leadsTo(abs, globalConfig(a.Home)) {
		// kc --global turns ~/.kube/config into a link to another cluster's
		// file: an entry for the path would then name that file (B-CR-01).
		a.refuseGlobalConfig(name, abs)
		return 1
	}
	data, err := readKubeconfig(abs)
	if err != nil {
		a.errf("add: cannot read %s: %s\n", shown, matcher.Sanitize(bareErr(err)))
		return 1
	}
	k, err := ParseKubeconfig(data)
	if err != nil {
		a.errf("add: %s is not a kubeconfig:\n", shown)
		a.errf("add:   %s\n", clip(err.Error(), 60))
		return 1
	}
	ctx, pinned := ctxFlag, ctxFlag != ""
	if ctx == "" {
		ctx = k.CurrentContext
	}
	if ctx == "" {
		a.errf("add: %s has no current-context\n", shown)
		a.contextHint(k)
		return 1
	}
	if _, ok := k.Contexts[ctx]; !ok {
		a.errf("add: context %q is not in %s\n", matcher.Sanitize(ctx), shown)
		a.contextHint(k)
		return 1
	}
	server, ok := k.ServerOf(ctx)
	if !ok {
		a.errf("warning: context %q names no cluster in the file\n", matcher.Sanitize(ctx))
	}
	c := Cluster{Name: name, Kubeconfig: abs, Context: ctx, Pinned: pinned, Server: server, Copied: copyFlag}
	replaced, wasOff := false, false
	var created, dropped string
	err = a.editRegistry(func(r *Registry, root *yamlio.Node) error {
		var old *Cluster
		for i := range r.Clusters {
			if r.Clusters[i].Name == name {
				old = &r.Clusters[i]
			}
		}
		if copyFlag {
			dst := copyPath(a.configDir(), name)
			owned := old != nil && old.Copied && filepath.Clean(old.Kubeconfig) == dst
			out, err := writeCopy(data, a.configDir(), name, owned)
			if err != nil {
				return err
			}
			if !owned {
				created = out
			}
			c.Kubeconfig = out
		}
		if old != nil && old.Copied && filepath.Clean(old.Kubeconfig) != filepath.Clean(c.Kubeconfig) {
			dropped = old.Kubeconfig
		}
		node := clusterNode(root, name)
		if node == nil {
			appendCluster(root, c)
			return nil
		}
		replaced = true
		wasOff = old != nil && !old.IsProduction()
		setTarget(node, c)
		yamlio.MapDelete(node, "production")
		return nil
	})
	if err != nil {
		if created != "" {
			// The registry kept its old state: the new copy belongs to nothing.
			_ = os.Remove(created)
		}
		a.errf("add: %s\n", matcher.Sanitize(err.Error()))
		return 1
	}
	off := fmt.Sprintf("'%s prod off %s' if it is not", a.name("kube"), name)
	switch {
	case wasOff:
		fmt.Fprintf(a.Stderr, "updated %s; %s is production again\n", name, name)
		fmt.Fprintf(a.Stderr, "(%s)\n", off)
	default:
		done := "added"
		if replaced {
			done = "updated"
		}
		if line := fmt.Sprintf("%s %s (production; %s)", done, name, off); fits(line) {
			fmt.Fprintln(a.Stderr, line)
		} else {
			fmt.Fprintf(a.Stderr, "%s %s (production)\n(%s)\n", done, name, off)
		}
	}
	if copyFlag {
		fmt.Fprintf(a.Stderr, "kept a copy at %s\n", matcher.Sanitize(collapseHome(c.Kubeconfig, a.Home)))
	}
	if dropped != "" {
		a.errf("add: %s no longer uses its copy %s\n", name, matcher.Sanitize(collapseHome(dropped, a.Home)))
		a.errf("add: the file is kept; delete it by hand if you do not need it\n")
	}
	return 0
}

// refuseGlobalConfig explains why add does not point an entry at path, which
// is ~/.kube/config or leads to it, and how to register its bytes instead.
func (a *App) refuseGlobalConfig(name, path string) {
	cfg := globalConfig(a.Home)
	kc := a.name("switch")
	shown := a.shownPath(path, 40)
	if filepath.Clean(path) == cfg {
		a.errf("add: refusing ~/.kube/config itself\n")
	} else {
		a.errf("add: refusing %s: it leads to ~/.kube/config\n", shown)
	}
	a.errf("add: %s --global replaces that file with a link to another one\n", kc)
	a.errf("add: register a copy instead: %s add %s %s --copy\n", a.name("kube"), name, shown)
}

// contextHint names the contexts the file defines and how to pick one.
func (a *App) contextHint(k Kubeconfig) {
	var names []string
	for n := range k.Contexts {
		names = append(names, matcher.Sanitize(n))
	}
	slices.Sort(names)
	if len(names) == 0 {
		a.errf("add: the file defines no contexts\n")
		return
	}
	head := "add: pick one with --context CTX; it has:"
	if fits(a.invoked() + ": " + head + " " + strings.Join(names, ", ")) {
		a.errf("%s %s\n", head, strings.Join(names, ", "))
		return
	}
	// One name list per line, at most maxHintLines lines (B-IN-05).
	a.errf("%s\n", head)
	indent := "add:   "
	room := 80 - len([]rune(a.invoked()+": "+indent))
	line, lines := "", 0
	for i, n := range names {
		n = clip(n, room-1)
		switch {
		case line == "":
			line = n
		case len([]rune(line+", "+n))+1 <= room:
			line += ", " + n
		default:
			a.errf("%s%s,\n", indent, line)
			line, lines = n, lines+1
		}
		if lines == maxHintLines {
			a.errf("%s... and %d more\n", indent, len(names)-i)
			return
		}
	}
	a.errf("%s%s\n", indent, line)
}

// maxHintLines caps the lines of names a hint lists.
const maxHintLines = 4

// fits reports whether line fits a terminal line of 80 columns.
func fits(line string) bool { return len([]rune(line)) <= 80 }

// bareErr is err without the path an *fs.PathError repeats.
func bareErr(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// lsSpec is the one definition of `kube ls`.
func lsSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:      "ls",
		Summary:  "list the clusters",
		Usage:    "ls",
		Examples: []string{"ls"},
		Flags:    pflag.NewFlagSet("ls", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  0,
	}
}

// listClusters prints NAME, PROD, CONTEXT, SERVER and KUBECONFIG for every
// cluster on stdout; a cluster whose kubeconfig is missing gets the warn mark
// and a fix-it line on stderr. An empty registry prints the add hint.
func (a *App) listClusters(args []string) int {
	if _, code, done := lsSpec().Parse(a.Ctx, "kube", args, a.Stdout, a.Stderr); done {
		return code
	}
	r, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		a.errf("%v\n", err)
		return 1
	}
	if len(r.Clusters) == 0 {
		a.errf("no clusters yet; add one with: %s add NAME FILE\n", a.name("kube"))
		return 0
	}
	rows := make([][]string, len(r.Clusters))
	marks := make([]string, len(r.Clusters))
	missing := false
	for i, c := range r.Clusters {
		server := c.Server
		if server == "" {
			server = "-"
		}
		rows[i] = []string{c.Name, prodCell(c), c.Context, server, collapseHome(c.Kubeconfig, a.Home)}
		if fi, err := os.Stat(c.Kubeconfig); err != nil || !fi.Mode().IsRegular() {
			marks[i] = a.Ctx.Symbols().Warn
			missing = true
		}
	}
	table.Write(a.Stdout, []string{"NAME", "PROD", "CONTEXT", "SERVER", "KUBECONFIG"}, rows, marks)
	if missing {
		fmt.Fprintf(a.Stderr, "%s kubeconfig missing; fix it with: %s add NAME NEWPATH\n", a.Ctx.Symbols().Warn, a.name("kube"))
	}
	return 0
}

// collapseHome shows a path under home as ~/...
func collapseHome(p, home string) string {
	if home != "" && home != "/" {
		if p == home {
			return "~"
		}
		if rest, ok := strings.CutPrefix(p, home+"/"); ok {
			return "~/" + rest
		}
	}
	return p
}

// prodSpec is the one definition of `kube prod`. yes receives --yes.
func prodSpec(name string, yes *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.BoolVar(yes, "yes", false, "turn the guard off without asking")
	return addonsdk.CommandSpec{
		Sub:      "prod",
		Summary:  "turn the production guard on or off for a cluster",
		Usage:    "prod on|off <name> [--yes]",
		Examples: []string{"prod off dev-us", "prod on staging"},
		Flags:    fs,
		MinArgs:  2,
		MaxArgs:  2,
	}
}

// prodCluster writes production: true or false for a cluster. Turning the
// guard off asks y/N on the terminal first; --yes skips the question, and with
// no terminal and no --yes it refuses (T-05-06).
func (a *App) prodCluster(args []string) int {
	var yes bool
	spec := prodSpec(a.name("kube"), &yes)
	args, code, done := spec.Parse(a.Ctx, "kube", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	mode, name := args[0], args[1]
	if mode != "on" && mode != "off" {
		return spec.UsageError(a.Stderr, a.Ctx, "kube", fmt.Errorf("want on or off, received %q", mode))
	}
	on := mode == "on"
	r, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		a.errf("%v\n", err)
		return 1
	}
	shown := matcher.Sanitize(name)
	if !slices.ContainsFunc(r.Clusters, func(c Cluster) bool { return c.Name == name }) {
		a.errf("prod: no cluster %q; see: %s ls\n", shown, a.name("kube"))
		return 1
	}
	if !on && !yes {
		ok, haveTTY := confirmFn(fmt.Sprintf("Turn off the production guard for %s? [y/N] ", shown))
		if !haveTTY {
			a.errf("prod: no terminal to ask on; nothing changed\n")
			a.errf("prod: to turn the guard off anyway: %s prod off %s --yes\n", a.name("kube"), shown)
			return 1
		}
		if !ok {
			a.errf("prod: %s stays production\n", shown)
			return 1
		}
	}
	err = a.editRegistry(func(_ *Registry, root *yamlio.Node) error {
		node := clusterNode(root, name)
		if node == nil {
			return fmt.Errorf("no cluster %q", shown)
		}
		setProduction(node, on)
		return nil
	})
	if err != nil {
		a.errf("prod: %v\n", err)
		return 1
	}
	if on {
		fmt.Fprintf(a.Stderr, "%s is production: %s asks before risky commands\n", shown, a.name("kubectl"))
	} else {
		fmt.Fprintf(a.Stderr, "%s is not production: %s no longer guards it\n", shown, a.name("kubectl"))
	}
	return 0
}
