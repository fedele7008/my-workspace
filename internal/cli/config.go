package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"my-workspace/internal/config"
	"my-workspace/internal/paths"
)

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Manage the core's config.yaml",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageErrorf("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageErrorf("a subcommand is required (config init | config edit)")
		},
	}
	cmd.AddCommand(newConfigInitCmd(), newConfigEditCmd())
	return cmd
}

// newConfigInitCmd writes the commented starter config.yaml. The core writes to
// the config dir in only two places (D-09): config init never overwrites (O_EXCL
// makes an existing file, or a symlink in its place, a refusal), and `import` is
// the only other core writer of config.yaml, which it changes only by adding
// absent leaves under the file lock after a backup (D-13, D-16).
func newConfigInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Write a commented starter config.yaml (never overwrites)",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			dirs, _, err := paths.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			path, err := config.WriteStarter(dirs.Config)
			if err != nil {
				if errors.Is(err, os.ErrExist) {
					fmt.Fprintf(cmd.ErrOrStderr(), "my-workspace: %s already exists; not overwritten\n", path)
					return &exitError{code: 1, msg: "config.yaml already exists"}
				}
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), path)
			return err
		},
	}
}
