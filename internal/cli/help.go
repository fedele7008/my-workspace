package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// binaryName is the program's own name: the entry name when no config can supply
// one, and the name core copy-paste hints keep (it works before the shell hook
// exists).
const binaryName = "my-workspace"

// fnRow is one add-on function in the root help: the name the user types, what it
// does, and which add-on and command it belongs to.
type fnRow struct{ Name, Summary, Addon, ID string }

// helpShell is the shell help resolves names for: MW_SHELL when it names a
// supported shell, else the basename of $SHELL when that is bash, zsh or fish,
// else bash. Help has no shell argument, so it asks the environment the user's
// interactive shell exported.
func helpShell(getenv func(string) string) dialect.Shell {
	if sh, err := dialect.Parse(getenv(protocol.EnvShell)); err == nil {
		return sh
	}
	if sh, err := dialect.Parse(filepath.Base(getenv("SHELL"))); err == nil {
		return sh
	}
	sh, _ := dialect.Parse("bash")
	return sh
}

// entryName is the name the user types to reach the core: core.entry_name when
// config.yaml loads and init would define a function of that name, otherwise the
// binary's own name. It prints nothing: an unreadable or broken config only
// means the usage text names the binary.
func entryName(getenv func(string) string) string {
	dirs, _, err := paths.Resolve(getenv)
	if err != nil {
		return binaryName
	}
	cfg, _, err := config.Load(dirs.Config)
	if err != nil {
		return binaryName
	}
	name := cfg.Core.EntryName
	// CheckName judges a proposal against the entry name itself, so the entry
	// claim is cleared before it is asked about.
	probe := cfg
	probe.Core.EntryName = ""
	if name == "" || initgen.CheckName(probe, nil, "-", "-", name, helpShell(getenv)) != "" {
		return binaryName
	}
	return name
}

// addonFunctions lists the functions of every enabled add-on under the user's
// names, sorted by name, together with one line per add-on that could not be
// loaded. Only add-ons with enabled: true are handshaken, through the manifest
// cache and the hardened runner (ADDON-01). Nothing it returns can fail help: a
// broken config, a missing executable or a handshake error is a problem line.
// Every add-on supplied or cached string passes matcher.Sanitize (IN-01).
func addonFunctions(getenv func(string) string) (rows []fnRow, problems []string) {
	dirs, _, err := paths.Resolve(getenv)
	if err != nil {
		return nil, []string{"config: " + matcher.Sanitize(err.Error())}
	}
	cfg, _, err := config.Load(dirs.Config)
	if err != nil {
		return nil, []string{"config: " + matcher.Sanitize(err.Error())}
	}
	enabled := make([]string, 0, len(cfg.Addons))
	for name, a := range cfg.Addons {
		if a.Enabled {
			enabled = append(enabled, name)
		}
	}
	sort.Strings(enabled)

	sh := helpShell(getenv)
	core, _ := os.Executable()
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: getenv}
	pathEnv := getenv("PATH")
	for _, name := range enabled {
		exe, rerr := addon.Resolve(name, dirs, pathEnv)
		if rerr != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot be loaded: executable not found", matcher.Sanitize(name)))
			continue
		}
		m, lerr := addon.LoadManifest(name, exe, dirs, initgen.HandshakeEnv(name, dirs, opts, cfg.Addons[name].Settings), cfg.Core.Timeout())
		if lerr != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot be loaded: %s", matcher.Sanitize(name), matcher.Sanitize(lerr.Error())))
			continue
		}
		names := initgen.ResolvedNames(cfg, name, m, sh)
		for _, c := range m.Commands {
			fn, ok := names[c.ID]
			if !ok {
				continue
			}
			summary := c.Summary
			if summary == "" {
				summary = m.Summary
			}
			rows = append(rows, fnRow{
				Name:    matcher.Sanitize(fn),
				Summary: matcher.Sanitize(summary),
				Addon:   matcher.Sanitize(name),
				ID:      matcher.Sanitize(c.ID),
			})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows, problems
}

// rootHelp is the help function of the whole command tree. Every command but the
// root gets cobra's own help; the root gets it too, followed by the add-on
// functions the user can type (D-03). It never fails and never exits non-zero
// because of an add-on.
func rootHelp(cmd *cobra.Command, args []string) {
	// A command with no help function and no parent is cobra's default behaviour,
	// applied to the command it is handed.
	(&cobra.Command{}).HelpFunc()(cmd, args)
	if cmd.HasParent() {
		return
	}
	rows, problems := addonFunctions(os.Getenv)
	out := cmd.OutOrStdout()
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Add-on functions:")
	if len(rows) == 0 && len(problems) == 0 {
		fmt.Fprintf(out, "  none enabled; see: %s addons\n", binaryName)
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		fmt.Fprintf(tw, "  %s\t%s\t(%s)\n", r.Name, r.Summary, r.Addon)
	}
	_ = tw.Flush()
	for _, p := range problems {
		fmt.Fprintf(out, "  %s\n", p)
	}
}
