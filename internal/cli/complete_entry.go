package cli

import (
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// Kinds of add-on names addonNamesFor lists.
const (
	namesDiscoveredNotEnabled = "discovered-not-enabled"
	namesEnabled              = "enabled"
	namesConfiguredOrFound    = "configured-or-discovered"
)

// shellNames are the shells `init` and `import --shell` know.
var shellNames = []string{string(dialect.Bash), string(dialect.Zsh), string(dialect.Fish)}

// registerCompletions attaches the completion of the core's own commands: the
// functions cobra's hidden `__complete` calls when the entry function's stub asks
// on Tab (D-05, FB-03). Sub-commands and flags need nothing here; this adds the
// values that are known locally and the file-or-not decision of each command.
//
// Nothing in it executes an add-on that is not enabled (ADDON-01, T-03.2-56):
// discovery reads directory entries, and a manifest is read, through the cache,
// only for an add-on config.yaml enables. Failures complete nothing: cobra prints
// them on stderr, which the stub discards.
func registerCompletions(root *cobra.Command) {
	set := func(fn cobra.CompletionFunc, path ...string) {
		if c := findCommand(root, path...); c != nil {
			c.ValidArgsFunction = fn
		}
	}
	flag := func(fn cobra.CompletionFunc, flagName string, path ...string) {
		if c := findCommand(root, path...); c != nil && c.Flags().Lookup(flagName) != nil {
			_ = c.RegisterFlagCompletionFunc(flagName, fn)
		}
	}

	// Commands that take nothing, or only what is listed below, never fall back to
	// the shell's file completion.
	for _, p := range [][]string{{"version"}, {"doctor"}, {"config", "init"}, {"config"}, {"addons"}, {"hook"}} {
		set(cobra.NoFileCompletions, p...)
	}

	set(func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return filterPrefix(shellCandidates(nil), toComplete), cobra.ShellCompDirectiveNoFileComp
	}, "init")

	for _, p := range [][]string{{"hook", "install"}, {"hook", "remove"}} {
		set(func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			return filterPrefix(shellCandidates(args), toComplete), cobra.ShellCompDirectiveNoFileComp
		}, p...)
	}

	set(func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return filterPrefix(addonNamesFor(namesDiscoveredNotEnabled), toComplete), cobra.ShellCompDirectiveNoFileComp
	}, "addons", "enable")

	set(func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return filterPrefix(addonNamesFor(namesEnabled), toComplete), cobra.ShellCompDirectiveNoFileComp
	}, "addons", "disable")

	set(func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		switch len(args) {
		case 0:
			return filterPrefix(addonNamesFor(namesConfiguredOrFound), toComplete), cobra.ShellCompDirectiveNoFileComp
		case 1:
			// `<id>=` leaves the cursor behind the sign, where the new name is typed.
			return filterPrefix(commandIDs(args[0]), toComplete), cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}, "addons", "rename")

	set(func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return filterPrefix(editTargetNames(), toComplete), cobra.ShellCompDirectiveNoFileComp
	}, "config", "edit")
	flag(func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) != 1 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return filterPrefix(fileIDsOf(args[0]), toComplete), cobra.ShellCompDirectiveNoFileComp
	}, "file", "config", "edit")

	// A list of shells, comma separated: the part already typed stays in front.
	flag(func(_ *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		head := ""
		if i := strings.LastIndex(toComplete, ","); i >= 0 {
			head = toComplete[:i+1]
		}
		var out []cobra.Completion
		for _, c := range shellCandidates(strings.Split(strings.TrimSuffix(head, ","), ",")) {
			out = append(out, head+c)
		}
		return filterPrefix(out, toComplete), cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	}, "shell", "import")
	flag(completeDirs, "work-root", "import")
	flag(completeDirs, "extract", "inspect")
	// export, import and inspect keep cobra's default for their positional FILE:
	// the shell's own file completion.
}

// completeDirs offers no candidate and asks the shell for folders.
func completeDirs(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveFilterDirs
}

// findCommand is the command at path below root, nil when there is none.
func findCommand(root *cobra.Command, path ...string) *cobra.Command {
	c := root
	for _, name := range path {
		var next *cobra.Command
		for _, s := range c.Commands() {
			if s.Name() == name {
				next = s
				break
			}
		}
		if next == nil {
			return nil
		}
		c = next
	}
	return c
}

// filterPrefix keeps the candidates whose value (the part before a tab) starts
// with prefix: cobra's `__complete` does not filter what a completion function
// returns, and the shell stubs would offer the unrelated ones as replacements.
func filterPrefix(comps []cobra.Completion, prefix string) []cobra.Completion {
	var out []cobra.Completion
	for _, c := range comps {
		v, _, _ := strings.Cut(c, "\t")
		if strings.HasPrefix(v, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// shellCandidates are the supported shells that are not in used.
func shellCandidates(used []string) []cobra.Completion {
	var out []cobra.Completion
	for _, s := range shellNames {
		if !slices.Contains(used, s) {
			out = append(out, s)
		}
	}
	return out
}

// completionState is what a completion knows locally: where things live and what
// config.yaml says. ok is false when either cannot be read, and the completion
// then offers nothing.
func completionState() (dirs paths.Dirs, cfg config.Config, ok bool) {
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return dirs, cfg, false
	}
	cfg, _, err = config.Load(dirs.Config)
	if err != nil {
		return dirs, cfg, false
	}
	return dirs, cfg, true
}

// knownAddon is an add-on name with where its executable was found ("" when it
// was not).
type knownAddon struct{ name, path string }

// addonsOfKind lists add-ons by kind, sorted by name. Discovery reads directory
// entries only, so no add-on runs.
func addonsOfKind(kind string) []knownAddon {
	dirs, cfg, ok := completionState()
	if !ok {
		return nil
	}
	found := map[string]string{}
	for _, f := range addon.Discover(dirs, os.Getenv("PATH")) {
		found[f.Name] = f.Path
	}
	names := map[string]bool{}
	switch kind {
	case namesDiscoveredNotEnabled:
		for n := range found {
			if !cfg.Addons[n].Enabled {
				names[n] = true
			}
		}
	case namesEnabled:
		for n, a := range cfg.Addons {
			if a.Enabled {
				names[n] = true
			}
		}
	case namesConfiguredOrFound:
		for n := range found {
			names[n] = true
		}
		for n := range cfg.Addons {
			names[n] = true
		}
	}
	var out []knownAddon
	for n := range names {
		if config.ValidAddonName(n) {
			out = append(out, knownAddon{name: n, path: found[n]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// addonNamesFor lists add-on names of one kind, with the path of the executable
// as the description where one was found.
func addonNamesFor(kind string) []cobra.Completion {
	var out []cobra.Completion
	for _, a := range addonsOfKind(kind) {
		out = append(out, describe(a.name, a.path))
	}
	return out
}

// editTargetNames are the names `config edit` takes, described by what they open.
func editTargetNames() []cobra.Completion {
	var out []cobra.Completion
	for _, a := range addonsOfKind(namesConfiguredOrFound) {
		out = append(out, describe(a.name, "edit "+a.name+"'s files"))
	}
	return out
}

// describe is value with description desc; a description is one clean line.
func describe(value, desc string) cobra.Completion {
	desc = strings.Join(strings.Fields(matcher.Sanitize(desc)), " ")
	if desc == "" {
		return value
	}
	return cobra.CompletionWithDesc(value, desc)
}

// loadedManifest is the manifest of an add-on that config.yaml enables, read
// through the manifest cache. It is the only place a completion may run an add-on,
// and only an enabled one (T-03.2-56).
func loadedManifest(name string) (protocol.Manifest, bool) {
	dirs, cfg, ok := completionState()
	if !ok || !config.ValidAddonName(name) || !cfg.Addons[name].Enabled {
		return protocol.Manifest{}, false
	}
	exe, err := addon.Resolve(name, dirs, os.Getenv("PATH"))
	if err != nil {
		return protocol.Manifest{}, false
	}
	core, err := os.Executable()
	if err != nil {
		return protocol.Manifest{}, false
	}
	sh, err := dialect.Parse(os.Getenv(protocol.EnvShell))
	if err != nil {
		sh = dialect.Bash
	}
	o := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}
	env := initgen.HandshakeEnv(name, dirs, o, cfg.Addons[name].Settings)
	m, err := addon.LoadManifest(name, exe, dirs, env, min(addon.CompleteTimeout, cfg.Core.Timeout()))
	if err != nil {
		return protocol.Manifest{}, false
	}
	return m, true
}

// commandIDs are the `<id>=` candidates of `addons rename <name>`: the ids of an
// enabled add-on's manifest; for one that is not enabled only the ids already
// under addons.<name>.commands, because its executable is never run for a Tab.
func commandIDs(name string) []cobra.Completion {
	if m, ok := loadedManifest(name); ok {
		var out []cobra.Completion
		for _, c := range m.Commands {
			out = append(out, describe(c.ID+"=", "default name "+c.DefaultName))
		}
		return out
	}
	_, cfg, ok := completionState()
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(cfg.Addons[name].Commands))
	for id := range cfg.Addons[name].Commands {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []cobra.Completion
	for _, id := range ids {
		out = append(out, describe(id+"=", ""))
	}
	return out
}

// fileIDsOf are the `--file` ids of `config edit <name>`: those of the files an
// enabled add-on declares and the settings block; for an add-on that is not
// enabled only the settings block.
func fileIDsOf(name string) []cobra.Completion {
	dirs, _, ok := completionState()
	if !ok {
		return nil
	}
	m, _ := loadedManifest(name)
	var out []cobra.Completion
	for _, t := range buildTargets(name, m, dirs, nil, nil) {
		if t.Core || m.Name != "" {
			out = append(out, describe(t.FileID, t.Label))
		}
	}
	return out
}
