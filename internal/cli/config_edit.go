package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/backup"
	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/formrun"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/paths"
)

// newConfigEditCmd opens the core's config.yaml in the user's editor and checks
// the result (FB-08, D-15, D-16). Everything is said on stderr; stdout stays
// empty so a shell function that captures it is never confused.
func newConfigEditCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "edit",
		Short: "Open config.yaml in $VISUAL, else $EDITOR, else vi, and check it afterwards",
		Long: "Open the core's config.yaml in $VISUAL, else $EDITOR, else vi. The editor runs\n" +
			"directly on your terminal, never through a shell. The file is backed up first\n" +
			"and checked when the editor exits; a broken file is reported with its line and\n" +
			"you choose to edit again, restore the backup or keep it.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfigEdit(cmd.ErrOrStderr())
		},
	}
}

func runConfigEdit(stderr io.Writer) error {
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(dirs.Config, config.FileName)

	tty, err := openTTY()
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: config edit needs a terminal; edit %s directly\n", cfgPath)
		return &exitError{code: 1, msg: "config edit needs a terminal"}
	}
	defer tty.Close()

	if _, err := os.Lstat(cfgPath); errors.Is(err, os.ErrNotExist) {
		if _, err := config.WriteStarter(dirs.Config); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "my-workspace: %s did not exist; wrote the starter file\n", cfgPath)
	}

	before, err := fsutil.ReadResolved(cfgPath, config.MaxFileBytes)
	if err != nil {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	session := backup.New(dirs.State, time.Now())
	saved, err := session.Save(cfgPath, config.FileName)
	if err != nil {
		return err
	}

	argv := formrun.ChooseEditor(os.Getenv, "vi")
	if err := formrun.RunEditor(argv, cfgPath, 0, tty); err != nil {
		return err
	}

	after, err := fsutil.ReadResolved(cfgPath, config.MaxFileBytes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	if bytes.Equal(before, after) {
		if saved {
			_ = os.RemoveAll(session.Dir())
		}
		fmt.Fprintln(stderr, "no changes")
		return nil
	}
	_, warns, err := config.Load(dirs.Config)
	if err != nil {
		return err
	}
	diag.Write(stderr, warns)
	fmt.Fprintf(stderr, "config.yaml checked: ok (backup: %s)\n", session.Dir())
	return nil
}
