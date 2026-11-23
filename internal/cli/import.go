package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/matcher"
	"my-workspace/internal/portable"
)

func init() { addCommand(newImportCmd) }

// newImportCmd is `my-workspace import FILE`: it opens a bundle written by
// `export`, writes config.yaml when this machine has none, and hands each
// add-on's part to the add-on's own `__import` call. The add-on runs as an
// interactive pass-through in a process group of its own (D-02): it can talk to
// the user on the terminal, it has no timeout, and when the call ends or is
// cancelled nothing it started outlives it.
func newImportCmd() *cobra.Command {
	var dryRun bool
	var workRoot string
	cmd := &cobra.Command{
		Use:   "import FILE",
		Short: "Restore a workspace from a bundle written by export",
		Long: "Open FILE (a bundle written by `my-workspace export`), write config.yaml\n" +
			"when this machine has none, and let every add-on that is enabled here take\n" +
			"its part of the bundle. Files an import changes are first copied into a\n" +
			"timestamped folder under the state directory.\n\n" +
			"With --dry-run nothing is changed: the report shows what an import would do,\n" +
			"and no file, folder or backup is created.\n\n" +
			"The bundle password comes from the MW_BUNDLE_PASSWORD environment variable\n" +
			"(or a terminal prompt); it is never taken as an argument.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stderr := cmd.ErrOrStderr()
			root, err := expandWorkRoot(workRoot, os.Getenv("HOME"))
			if err != nil {
				return err
			}
			password, err := bundlePassword(stderr, false)
			if err != nil {
				return reportExit(stderr, err)
			}
			corePath, err := resolveCorePath()
			if err != nil {
				return err
			}
			sum, err := portable.Import(portable.ImportOptions{
				Path:        args[0],
				Password:    password,
				Getenv:      os.Getenv,
				CorePath:    corePath,
				CoreVersion: Version,
				DryRun:      dryRun,
				WorkRoot:    root,
				Stdout:      cmd.OutOrStdout(),
				Stderr:      stderr,
				Run: func(child *exec.Cmd, afterStart func()) (int, error) {
					return runPassthrough(child, afterStart, true)
				},
			})
			if err != nil {
				var xe *portable.ExitError
				if errors.As(err, &xe) {
					return reportExit(stderr, &exitError{code: xe.Code, msg: xe.Msg})
				}
				return err
			}
			if sum.Failed > 0 {
				return reportExit(stderr, &exitError{code: 1, msg: fmt.Sprintf("import: %d add-on(s) failed", sum.Failed)})
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show every change the import would make, and change nothing")
	cmd.Flags().StringVar(&workRoot, "work-root", "", "put imported profiles that were under the bundle's work root under `DIR` (absolute, or starting with ~) instead of this machine's work_root; the work_root setting itself is not changed")
	return cmd
}

// expandWorkRoot is the --work-root value ready for the import: a leading ~ is
// expanded against home, and the result must be an absolute path (it is a place
// profiles will point at, so a relative one would mean something new in every
// shell). An empty value is no override.
func expandWorkRoot(value, home string) (string, error) {
	if value == "" {
		return "", nil
	}
	dir := value
	switch {
	case dir == "~":
		dir = home
	case strings.HasPrefix(dir, "~/"):
		dir = filepath.Join(home, dir[2:])
	}
	if !filepath.IsAbs(dir) {
		return "", usageErrorf("import: --work-root %q must be an absolute path or start with ~", matcher.Sanitize(value))
	}
	return filepath.Clean(dir), nil
}
