package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
			return usageErrorf("a subcommand is required (config init)")
		},
	}
	cmd.AddCommand(newConfigInitCmd())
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
			if err := os.MkdirAll(dirs.Config, 0o700); err != nil {
				return fmt.Errorf("create config dir: %w", err)
			}
			path := filepath.Join(dirs.Config, config.FileName)
			f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				if errors.Is(err, os.ErrExist) {
					fmt.Fprintf(cmd.ErrOrStderr(), "my-workspace: %s already exists; not overwritten\n", path)
					return &exitError{code: 1, msg: "config.yaml already exists"}
				}
				return fmt.Errorf("create %s: %w", path, err)
			}
			_, werr := f.WriteString(config.StarterYAML)
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				return fmt.Errorf("write %s: %w", path, werr)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), path)
			return err
		},
	}
}
