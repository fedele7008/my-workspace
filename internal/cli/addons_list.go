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
	"my-workspace/internal/install"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// Cell values of `addons list` (adopted column rules, Plan 10).
const (
	listYes       = "yes"
	listNo        = "no"
	listNone      = "-"
	listOnPath    = "path"
	listManual    = "manual"
	listPATH      = "PATH"
	listAvailable = "available (embedded)"
)

// newAddonsListCmd is `addons list` (D-10): one row per add-on known from the
// install record, the managed add-on dirs, PATH, config.yaml and the copies
// this core carries, with whether it is installed and enabled, its version and
// where it came from. Bare `addons` keeps its own listing (adopted open
// question 3).
func newAddonsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List add-ons: installed, enabled, version and where each came from",
		Long: "List every add-on my-workspace knows: installed ones (in the add-on dir or\n" +
			"only on PATH), the ones config.yaml names and the ones this binary carries.\n\n" +
			"installed is yes, path (found only on PATH, not managed) or no; enabled is\n" +
			"yes, no or - when not installed; version comes from the install record, else\n" +
			"from an enabled add-on itself, else from the copy this binary carries; source\n" +
			"is where the record says it came from, manual (present but not recorded),\n" +
			"PATH, or available (embedded). Only enabled add-ons are run (to read their\n" +
			"version), and nothing is downloaded.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAddonsList(cmd)
		},
	}
}

// listRow is one row of `addons list`.
type listRow struct{ name, installed, enabled, version, source string }

// runAddonsList prints the table on stdout (data) and problems on stderr. It
// reads directory entries, the record, config.yaml and the embedded index; the
// only add-ons it runs are enabled, unrecorded ones, for their manifest
// (through the cache, like bare `addons`), and it never uses the network
// (T-04.2-28).
func runAddonsList(cmd *cobra.Command) error {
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
	rec, err := install.LoadRecord(dirs.State)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
		rec = install.Record{}
	}
	pathEnv := os.Getenv("PATH")

	// managed: in a dir my-workspace installs into (or the add-on dirs the
	// core searches before PATH); onPath: found only in a PATH entry.
	managed := map[string]string{}
	if l, err := install.ResolveLayout("", os.Getenv); err == nil {
		for _, f := range install.Inventory(managedWithRecord(install.ManagedDirs(l), rec)) {
			if _, ok := managed[f.Name]; !ok {
				managed[f.Name] = f.Path
			}
		}
	}
	pathDirs := map[string]bool{}
	for _, d := range filepath.SplitList(pathEnv) {
		if d != "" && filepath.IsAbs(d) {
			pathDirs[filepath.Clean(d)] = true
		}
	}
	onPath := map[string]bool{}
	for _, f := range addon.Discover(dirs, pathEnv) {
		if _, ok := managed[f.Name]; ok {
			continue
		}
		if pathDirs[filepath.Dir(f.Path)] {
			onPath[f.Name] = true
		} else {
			managed[f.Name] = f.Path
		}
	}
	carried := map[string]string{}
	if entries, _, ok := embeddedIndex(); ok {
		for _, en := range entries {
			carried[en.Name] = en.Version
		}
	}

	names := map[string]bool{}
	for n := range onPath {
		names[n] = true
	}
	for n := range managed {
		names[n] = true
	}
	for n := range carried {
		names[n] = true
	}
	for n := range rec.Addons {
		names[n] = true
	}
	for n := range cfg.Addons {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		if config.ValidAddonName(n) {
			sorted = append(sorted, n)
		}
	}
	sort.Strings(sorted)

	core, _ := os.Executable()
	sh, _ := dialect.Parse(os.Getenv(protocol.EnvShell))
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}

	rows := make([]listRow, 0, len(sorted))
	for _, n := range sorted {
		r := listRow{name: n, installed: listNo, enabled: listNone, version: listNone, source: listNone}
		c, recorded := rec.Addons[n]
		_, isManaged := managed[n]
		switch {
		case recorded || isManaged:
			r.installed = listYes
		case onPath[n]:
			r.installed = listOnPath
		}
		enabled := cfg.Addons[n].Enabled
		if r.installed != listNo {
			r.enabled = listNo
			if enabled {
				r.enabled = listYes
			}
		}
		switch {
		case recorded && c.Version != "":
			r.version = c.Version
		case r.installed != listNo && enabled:
			// Only an enabled add-on may run, and only for its manifest.
			if exe, err := addon.Resolve(n, dirs, pathEnv); err == nil {
				m, err := addon.LoadManifest(n, exe, dirs, initgen.HandshakeEnv(n, dirs, opts, cfg.Addons[n].Settings), cfg.Core.Timeout())
				if err == nil {
					r.version = m.Version
				} else {
					fmt.Fprintf(stderr, "my-workspace: add-on %s: %s\n", n, matcher.Sanitize(err.Error()))
				}
			}
		case r.installed == listNo && carried[n] != "":
			r.version = carried[n]
		}
		switch {
		case recorded && c.Source != "":
			r.source = c.Source
		case r.installed == listYes:
			r.source = listManual
		case r.installed == listOnPath:
			r.source = listPATH
		case carried[n] != "":
			r.source = listAvailable
		}
		rows = append(rows, r)
	}

	out := cmd.OutOrStdout()
	if len(rows) == 0 {
		fmt.Fprintln(out, "no add-ons installed, configured or available")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "name\tinstalled\tenabled\tversion\tsource")
	for _, r := range rows {
		// version and source can carry add-on or recorded text: no control
		// bytes (IN-01).
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", matcher.Sanitize(r.name), r.installed, r.enabled,
			matcher.Sanitize(r.version), matcher.Sanitize(r.source))
	}
	return tw.Flush()
}
