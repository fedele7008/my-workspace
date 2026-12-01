package kubeaddon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
)

func init() {
	registerVerb(verb{name: "import", run: (*App).importClusters, spec: func() addonsdk.CommandSpec { var b bool; return importSpec("kube", &b) }})
}

// importSpec is the one definition of `kube import`. cp receives --copy.
func importSpec(name string, cp *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.BoolVar(cp, "copy", false, "keep a private copy of each file and use that")
	return addonsdk.CommandSpec{
		Sub:      "import",
		Summary:  "register every kubeconfig file in a folder (all production)",
		Usage:    "import <folder> [--copy]",
		Examples: []string{"import ~/kc", "import ~/Downloads/kubeconfigs --copy"},
		Flags:    fs,
		MinArgs:  1,
		MaxArgs:  1,
	}
}

// importClusters is `kube import FOLDER [--copy]` (D-03).
func (a *App) importClusters(args []string) int {
	var copyFlag bool
	spec := importSpec(a.name("kube"), &copyFlag)
	args, code, done := spec.Parse(a.Ctx, "kube", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	dir := args[0]
	if dir == "" || hasControl(dir) {
		a.errf("import: the folder path is empty or holds a control character\n")
		return 1
	}
	if !filepath.IsAbs(dir) {
		wd, err := getwd()
		if err != nil {
			a.errf("import: cannot find the working directory: %v\n", err)
			return 1
		}
		dir = filepath.Join(wd, dir)
	}
	return a.importFolder(filepath.Clean(dir), copyFlag)
}

// importSkip is one file import left out, and why.
type importSkip struct{ file, why string }

// importFolder registers every kubeconfig file in dir (D-03): the folder is
// listed once, not recursively; directories and dotfiles are passed over
// without a word, and so is anything that is not a regular file once a
// symlink is followed. Each file is named after its base name (deriveName).
// A file is skipped, with its reason, when that name is invalid, already
// registered or taken by an earlier file of the folder, when it does not
// parse as a kubeconfig, when it has no current-context or one it does not
// define, or when it is ~/.kube/config itself. The rest are added in one
// registry edit, as production (no production key), each copied first with
// copy. One stderr line per skipped file, then `imported N cluster(s),
// skipped M`. Every printed name and path is sanitized (T-05-31).
func (a *App) importFolder(dir string, copy bool) int {
	shownDir := matcher.Sanitize(collapseHome(dir, a.Home))
	entries, err := os.ReadDir(dir)
	if err != nil {
		a.errf("import: cannot list %s: %s\n", shownDir, matcher.Sanitize(bareErr(err)))
		return 1
	}
	var (
		skips   []importSkip
		added   []string
		created []string
	)
	err = editRegistry(a.Ctx.AddonConfig, func(r *Registry, root *yamlio.Node) error {
		skips, added, created = nil, nil, nil
		taken := map[string]string{}
		for _, c := range r.Clusters {
			taken[c.Name] = ""
		}
		for _, e := range entries {
			base := e.Name()
			if strings.HasPrefix(base, ".") || e.IsDir() {
				continue
			}
			path := filepath.Join(dir, base)
			if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
				continue
			}
			c, why := a.importOne(path, base, taken, copy, &created)
			if why != "" {
				skips = append(skips, importSkip{base, why})
				continue
			}
			taken[c.Name] = base
			appendCluster(root, c)
			added = append(added, c.Name)
		}
		return nil
	})
	if err != nil {
		for _, p := range created {
			// The registry kept its old state: these copies belong to nothing.
			_ = os.Remove(p)
		}
		a.errf("import: %s\n", matcher.Sanitize(err.Error()))
		return 1
	}
	for _, s := range skips {
		a.errf("import: skipped %s: %s\n", matcher.Sanitize(s.file), s.why)
	}
	for _, n := range added {
		fmt.Fprintf(a.Stderr, "added %s (production)\n", n)
	}
	fmt.Fprintf(a.Stderr, "imported %d cluster(s), skipped %d\n", len(added), len(skips))
	if len(added) > 0 {
		fmt.Fprintf(a.Stderr, "('%s prod off NAME' for one that is not production)\n", a.name("kube"))
	}
	return 0
}

// importOne checks one regular file of the folder and, with copy, writes its
// copy (appending the path to created). It returns the entry to add, or the
// reason the file is skipped.
func (a *App) importOne(path, base string, taken map[string]string, copy bool, created *[]string) (Cluster, string) {
	name, ok := deriveName(base)
	if !ok {
		return Cluster{}, "no valid cluster name (use a-z, 0-9, '.', '_' or '-')"
	}
	if first, dup := taken[name]; dup {
		if first == "" {
			return Cluster{}, name + " is already registered"
		}
		return Cluster{}, name + " is taken by " + matcher.Sanitize(first)
	}
	if hasControl(path) {
		return Cluster{}, "the path holds a control character"
	}
	if leadsTo(path, globalConfig(a.Home)) {
		return Cluster{}, "it is ~/.kube/config, which kc --global replaces"
	}
	data, err := readKubeconfig(path)
	if err != nil {
		return Cluster{}, "cannot read it: " + matcher.Sanitize(bareErr(err))
	}
	k, err := ParseKubeconfig(data)
	if err != nil || (k.CurrentContext == "" && len(k.Contexts) == 0 && len(k.Servers) == 0) {
		return Cluster{}, "not a kubeconfig"
	}
	ctx := k.CurrentContext
	if ctx == "" {
		return Cluster{}, "no current-context"
	}
	if _, ok := k.Contexts[ctx]; !ok || hasControl(ctx) {
		return Cluster{}, fmt.Sprintf("current-context %q is not defined in it", matcher.Sanitize(ctx))
	}
	server, _ := k.ServerOf(ctx)
	c := Cluster{Name: name, Kubeconfig: path, Context: ctx, Server: server}
	if copy {
		dst, err := writeCopy(data, a.configDir(), name, false)
		if err != nil {
			return Cluster{}, matcher.Sanitize(collapseHome(err.Error(), a.Home))
		}
		*created = append(*created, dst)
		c.Kubeconfig, c.Copied = dst, true
	}
	return c, ""
}
