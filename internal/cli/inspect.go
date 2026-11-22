package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"my-workspace/internal/portable"
)

func init() { addCommand(newInspectCmd) }

// newInspectCmd is `my-workspace inspect FILE [--show-secrets] [--extract DIR]`:
// it opens a bundle and prints what is inside without importing anything. The
// report goes to stdout; credentials are masked unless --show-secrets is given.
// Only --extract writes, and only beneath DIR.
func newInspectCmd() *cobra.Command {
	var (
		showSecrets bool
		extract     string
	)
	cmd := &cobra.Command{
		Use:   "inspect FILE [--show-secrets] [--extract DIR]",
		Short: "Show what a bundle written by export contains",
		Long: "Open FILE (a bundle written by `my-workspace export`) and print who made it,\n" +
			"its add-ons, whether every file matches its checksum, which secrets it carries,\n" +
			"the config text and each add-on's table. Nothing on this machine is changed.\n" +
			"Credentials are shown as *** unless --show-secrets is given.\n\n" +
			"--extract DIR writes the decrypted files into DIR, which must not exist or be\n" +
			"empty. The files hold secrets in plain text: delete DIR when done.\n\n" +
			"The bundle password comes from the MW_BUNDLE_PASSWORD environment variable\n" +
			"(or a terminal prompt); it is never taken as an argument.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stderr := cmd.ErrOrStderr()
			password, err := bundlePassword(stderr, false)
			if err != nil {
				return reportExit(stderr, err)
			}
			err = portable.Inspect(portable.InspectOptions{
				Path:        args[0],
				Password:    password,
				ShowSecrets: showSecrets,
				Extract:     extract,
				Stdout:      cmd.OutOrStdout(),
				Stderr:      stderr,
			})
			if err != nil {
				var xe *portable.ExitError
				if errors.As(err, &xe) {
					return reportExit(stderr, &exitError{code: xe.Code, msg: xe.Msg})
				}
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&showSecrets, "show-secrets", false, "print credentials in plain text")
	cmd.Flags().StringVar(&extract, "extract", "", "write the decrypted files into `DIR` (new or empty)")
	return cmd
}
