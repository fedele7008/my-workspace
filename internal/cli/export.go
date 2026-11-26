package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/matcher"
	"my-workspace/internal/portable"
	"my-workspace/pkg/protocol"
)

func init() { addCommand(newExportCmd) }

// newExportCmd is `my-workspace export [FILE] [--force]`: it writes the whole
// workspace (config.yaml plus every enabled add-on's state) into one
// password-encrypted bundle. It prints the bundle path on stdout and everything
// else on stderr.
func newExportCmd() *cobra.Command {
	var force, withBinaries bool
	var withTrees string
	cmd := &cobra.Command{
		Use:   "export [FILE] [--force] [--with-binaries] [--with-rbt-cookies] [--with-rbt-tokens] [--with-trees[=a,b]]",
		Short: "Write the workspace into one password-protected bundle",
		Long: "Write config.yaml and the state of every enabled add-on into one encrypted\n" +
			"bundle (FILE, default my-workspace-<date>-<time>.mwbundle in the current\n" +
			"directory). An existing FILE is never replaced unless --force is given.\n\n" +
			"--with-binaries also packs this my-workspace and the exported add-ons, so a\n" +
			"machine with the same operating system and CPU can install them from the\n" +
			"bundle on import. Import never replaces a program you have. Import\n" +
			"asks before it installs and runs an add-on program from the bundle (--yes\n" +
			"answers yes), and the program of an add-on that is off in config.yaml is\n" +
			"not installed. Without a yes the program is neither installed nor run, and\n" +
			"the add-on's data waits for `my-workspace import --resume`. The core\n" +
			"program is copied to ~/.local/bin/my-workspace when missing, and import\n" +
			"never runs it.\n\n" +
			"--with-rbt-cookies also packs rbt's login cookie (~/.rbtools-cookies) inside\n" +
			"the encrypted bundle. Without it no login travels. Import writes the cookie\n" +
			"only when the new machine has none, and never replaces a login it has.\n\n" +
			"--with-rbt-tokens also packs the api_token of each rbt profile inside the\n" +
			"encrypted bundle, and the export and inspect name it without showing it.\n" +
			"Without it every api_token is sent blank, with one warning per profile.\n" +
			"Import never replaces a token the new machine already has.\n\n" +
			"--with-trees also packs repo working trees byte for byte: everything in the\n" +
			"folder, .git, untracked and ignored files included. Bare --with-trees packs\n" +
			"every repo; on a terminal it first shows a checklist with every repo ticked\n" +
			"and its size, and what you untick is left out. --with-trees=a,b packs only\n" +
			"those aliases, with no checklist (write the = sign, otherwise the next word\n" +
			"is taken as FILE). Packing shows its progress, and Ctrl-C stops it and\n" +
			"removes everything it wrote. There is no size limit. A bundle with trees can\n" +
			"only be read by this version or a newer one.\n\n" +
			"The bundle password comes from the MW_BUNDLE_PASSWORD environment variable\n" +
			"(or a terminal prompt); it is never taken as an argument.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageErrorf("%s: accepts at most 1 arg(s), received %d", cmd.CommandPath(), len(args))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			stderr := cmd.ErrOrStderr()
			var out string
			if len(args) == 1 {
				out = args[0]
			}
			extras := exportExtras(cmd)
			var trees *portable.TreeSelection
			if cmd.Flags().Changed("with-trees") {
				var err error
				if trees, err = parseTreeSelection(withTrees); err != nil {
					return err
				}
			}
			password, err := bundlePassword(stderr, true)
			if err != nil {
				return reportExit(stderr, err)
			}
			corePath, err := resolveCorePath()
			if err != nil {
				return err
			}
			// A bare --with-trees asks which repos to pack when there is a terminal;
			// failing to open one only means there is nobody to ask.
			var tty *os.File
			if trees != nil && trees.Bare {
				if f, terr := openTTY(); terr == nil {
					tty = f
					defer tty.Close()
				}
			}
			_, err = portable.Export(portable.ExportOptions{
				Out:          out,
				Force:        force,
				WithBinaries: withBinaries,
				Extras:       extras,
				Trees:        trees,
				Ctx:          cmd.Context(),
				TTY:          tty,
				Password:     password,
				Getenv:       os.Getenv,
				CorePath:     corePath,
				CoreVersion:  Version,
				Stdout:       cmd.OutOrStdout(),
				Stderr:       stderr,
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
	cmd.Flags().BoolVar(&force, "force", false, "replace FILE when it already exists")
	cmd.Flags().BoolVar(&withBinaries, "with-binaries", false, "also pack this my-workspace and the exported add-ons (same OS and CPU only; import asks before it installs and runs an add-on from the bundle)")
	cmd.Flags().Bool("with-rbt-cookies", false, "also pack rbt's login cookie (~/.rbtools-cookies) inside the encrypted bundle")
	cmd.Flags().Bool("with-rbt-tokens", false, "also pack rbt profile API tokens (api_token) inside the encrypted bundle")
	cmd.Flags().StringVar(&withTrees, "with-trees", "", "also pack repo working trees byte for byte: all of them, or only the aliases in --with-trees=a,b (use =)")
	cmd.Flags().Lookup("with-trees").NoOptDefVal = "*"
	return cmd
}

// exportExtras is the list of protocol extras the export flags ask the add-ons
// for (ExportRequest.Extras).
func exportExtras(cmd *cobra.Command) []string {
	var extras []string
	if on, _ := cmd.Flags().GetBool("with-rbt-cookies"); on {
		extras = append(extras, protocol.ExportExtraRbtCookies)
	}
	if on, _ := cmd.Flags().GetBool("with-rbt-tokens"); on {
		extras = append(extras, protocol.ExportExtraRbtTokens)
	}
	return extras
}

// parseTreeSelection reads the value of --with-trees: "*" (the bare flag) is every
// tree, otherwise a comma list of aliases. An empty list is a usage error.
func parseTreeSelection(v string) (*portable.TreeSelection, error) {
	if v == "*" {
		return &portable.TreeSelection{All: true, Bare: true}, nil
	}
	var ids []string
	for _, id := range strings.Split(v, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, usageErrorf("--with-trees needs at least one alias after =, or no value to pack every tree")
	}
	return &portable.TreeSelection{IDs: ids}, nil
}

// reportExit prints the message of an exitError on stderr, once, and returns it
// unchanged so Run ends with its code.
func reportExit(stderr io.Writer, err error) error {
	var xe *exitError
	if errors.As(err, &xe) && xe.msg != "" {
		fmt.Fprintf(stderr, "my-workspace: %s\n", matcher.Sanitize(xe.msg))
	}
	return err
}
