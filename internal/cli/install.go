package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/config"
	"my-workspace/internal/embedded"
	"my-workspace/internal/install"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
)

func init() { addCommand(newInstallCmd) }

// noEmbeddedMsg and noEmbeddedHint are the refusal of a dev build asked to
// install add-ons, one 80-column line each.
const (
	noEmbeddedMsg  = "this my-workspace build has no embedded add-ons (dev build)"
	noEmbeddedHint = "my-workspace: use a release binary to install add-ons"
)

// newInstallCmd is `my-workspace install [--addons a,b] [--yes] [--no-hook]`:
// the core copies itself into ~/.local/bin, unpacks the named add-ons it carries
// into the add-on directory, records everything in installed.yaml and enables
// the add-ons (D-01, D-02, D-06, D-18). Nothing needs the network.
func newInstallCmd() *cobra.Command {
	var (
		addons []string
		yes    bool
		noHook bool
	)
	cmd := &cobra.Command{
		Use:   "install [--addons a,b] [--yes] [--no-hook]",
		Short: "Install this my-workspace binary and its add-ons for your user",
		Long: "Copy this binary to ~/.local/bin/my-workspace, unpack the named add-ons it\n" +
			"carries into ~/.local/lib/my-workspace/addons (MW_ADDON_DIR wins), record\n" +
			"what was installed in installed.yaml under the state directory, and enable\n" +
			"the add-ons. Everything comes from the binary itself: no network is used.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInstall(cmd, addons, yes, noHook)
		},
	}
	cmd.Flags().StringSliceVar(&addons, "addons", nil, "add-ons to install, comma separated")
	cmd.Flags().BoolVar(&yes, "yes", false, "answer yes to every question")
	cmd.Flags().BoolVar(&noHook, "no-hook", false, "do not offer the shell hook")
	return cmd
}

// installFail prints msg on stderr and returns an exitError with code.
func installFail(cmd *cobra.Command, code int, format string, a ...any) error {
	msg := fmt.Sprintf(format, a...)
	fmt.Fprintf(cmd.ErrOrStderr(), "my-workspace: %s\n", matcher.Sanitize(msg))
	return &exitError{code: code, msg: msg}
}

func runInstall(cmd *cobra.Command, rawAddons []string, yes, noHook bool) error {
	_ = noHook // the hook offer arrives with a later plan; --no-hook is accepted now
	errw := cmd.ErrOrStderr()

	names, err := installNames(rawAddons)
	if err != nil {
		return err
	}
	// Everything is checked before the first write: a dev build or an add-on
	// this binary does not carry leaves the disk untouched.
	if len(names) > 0 {
		entries, _, ok := embedded.Index()
		if !ok {
			err := installFail(cmd, 1, noEmbeddedMsg)
			fmt.Fprintln(errw, noEmbeddedHint)
			return err
		}
		have := map[string]bool{}
		for _, e := range entries {
			have[e.Name] = true
		}
		for _, n := range names {
			if !have[n] {
				return installFail(cmd, 1, "add-on %s is not embedded in this build", n)
			}
		}
	}

	exe, err := resolveCorePath()
	if err != nil {
		return installFail(cmd, 1, "%v", err)
	}
	layout, err := install.DefaultLayout(os.Getenv)
	if err != nil {
		return installFail(cmd, 1, "%v", err)
	}
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return installFail(cmd, 1, "%v", err)
	}

	core, err := install.InstallCore(exe, layout)
	if err != nil {
		return installFail(cmd, 1, "%v", err)
	}
	now := time.Now().UTC()
	core.Version = Version
	core.InstalledAt = now
	fmt.Fprintf(errw, "core %s -> %s\n", matcher.Sanitize(core.Version), matcher.Sanitize(core.Path))

	placed := make(map[string]install.Component, len(names))
	for _, n := range names {
		c, err := install.PlaceEmbedded(n, layout)
		if err != nil {
			if errors.Is(err, embedded.ErrNotEmbedded) {
				return installFail(cmd, 1, "add-on %s is not embedded in this build", n)
			}
			return installFail(cmd, 1, "%v", err)
		}
		c.InstalledAt = now
		placed[n] = c
		fmt.Fprintf(errw, "add-on %s %s -> %s\n", matcher.Sanitize(n), matcher.Sanitize(c.Version), matcher.Sanitize(c.Path))
	}

	if err := install.UpdateRecord(dirs.State, func(r *install.Record) error {
		c := core
		r.Core = &c
		if len(placed) > 0 && r.Addons == nil {
			r.Addons = map[string]install.Component{}
		}
		for n, c := range placed {
			r.Addons[n] = c
		}
		return nil
	}); err != nil {
		return installFail(cmd, 1, "write the install record: %v", err)
	}

	// Enabling goes through the one enable path (clash checks, wrap rules, the
	// settings fill). A refused enable leaves the add-on installed.
	failed := false
	for _, n := range names {
		if err := runAddonsEnable(cmd, n, yes, nil, nil); err != nil {
			failed = true
			var xe *exitError
			if !errors.As(err, &xe) {
				fmt.Fprintf(errw, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
			}
			fmt.Fprintf(errw, "add-on %s is installed but not enabled; to enable it run:\n  my-workspace addons enable %s\n", n, n)
		}
	}
	if failed {
		return &exitError{code: 1}
	}
	return nil
}

// installNames splits, checks and de-duplicates the --addons values, keeping
// their order. Whether this build carries them is checked by the caller.
func installNames(raw []string) ([]string, error) {
	var names []string
	seen := map[string]bool{}
	for _, r := range raw {
		for _, n := range strings.Split(r, ",") {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			if !config.ValidAddonName(n) {
				return nil, usageErrorf("%q is not a valid add-on name (lower-case letters, digits and -, a letter first)", matcher.Sanitize(n))
			}
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	return names, nil
}
