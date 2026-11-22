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

// Add-on states shown by `addons`.
const (
	stateEnabled       = "enabled"
	stateDisabled      = "disabled"
	stateNotConfigured = "not configured"
)

// newAddonsCmd is `my-workspace addons` (and `mw addons`): the picture of which
// add-ons config.yaml knows, which executables the core can see, and what state
// each is in. Only add-ons with enabled: true are ever executed, and only to
// read their manifest (through the cache when the executable is unchanged);
// everything else is listed from directory entries alone (ADDON-01, ADDON-02).
//
// It never writes config.yaml. In Phase 1 enabling and disabling an add-on is an
// explicit edit of addons.<name>.enabled; a command that rewrites the file needs
// atomic, locked, comment-preserving writes (CONF-03/CONF-04, Phase 2).
func newAddonsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "addons",
		Short: "List configured and discovered add-ons with their state",
		Long: "List configured and discovered add-ons with their state.\n\n" +
			"STATE is enabled, disabled or not configured. Only enabled add-ons are executed\n" +
			"(to read their manifest); the others are listed from the file system alone.\n" +
			"Enable or disable an add-on by editing addons.<name>.enabled in config.yaml.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return listAddons(cmd)
		},
	}
}

type addonRow struct{ name, state, path, status string }

func listAddons(cmd *cobra.Command) error {
	stderr := cmd.ErrOrStderr()
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: %v\n", err)
		return &exitError{code: exitBadConfig, msg: err.Error()}
	}
	cfg, err := runConfig(stderr, dirs)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: %v\n", err)
		return &exitError{code: exitBadConfig, msg: err.Error()}
	}
	pathEnv := os.Getenv("PATH")

	names := map[string]bool{}
	for name := range cfg.Addons {
		names[name] = true
	}
	found := map[string]string{}
	for _, f := range addon.Discover(dirs, pathEnv) {
		names[f.Name] = true
		found[f.Name] = f.Path
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	core, _ := os.Executable()
	sh, _ := dialect.Parse(os.Getenv(protocol.EnvShell))
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}

	rows := make([]addonRow, 0, len(sorted))
	for _, name := range sorted {
		r := addonRow{name: name, state: stateNotConfigured, path: "not found", status: "-"}
		if a, ok := cfg.Addons[name]; ok {
			r.state = stateDisabled
			if a.Enabled {
				r.state = stateEnabled
			}
		}
		exe, rerr := addon.Resolve(name, dirs, pathEnv)
		if rerr == nil {
			r.path = exe
		} else if p, ok := found[name]; ok {
			r.path = p
		}
		if r.state == stateEnabled {
			switch {
			case rerr != nil:
				r.status = "executable not found"
			default:
				m, lerr := addon.LoadManifest(name, exe, dirs, initgen.HandshakeEnv(name, dirs, opts, cfg.Addons[name].Settings), cfg.Core.Timeout())
				if lerr != nil {
					r.status = lerr.Error()
				} else {
					r.status = fmt.Sprintf("ok %s (protocol %d)", m.Version, m.Protocol)
				}
			}
		}
		rows = append(rows, r)
	}

	out := cmd.OutOrStdout()
	cfgPath := filepath.Join(dirs.Config, config.FileName)
	if len(rows) == 0 {
		fmt.Fprintln(out, "no add-ons configured or discovered")
		fmt.Fprintf(out, "enable with: addons.<name>.enabled: true in %s\n", cfgPath)
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tPATH\tSTATUS")
	for _, r := range rows {
		// path and status can carry add-on or cached text: no control bytes (IN-01).
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", matcher.Sanitize(r.name), r.state, matcher.Sanitize(r.path), matcher.Sanitize(r.status))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, r := range rows {
		if r.state != stateEnabled {
			fmt.Fprintf(out, "enable with: addons.%s.enabled: true in %s\n", matcher.Sanitize(r.name), cfgPath)
		}
	}
	return nil
}
