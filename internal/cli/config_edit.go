package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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

// editChoice asks what to do with a config.yaml that does not load and returns
// 'e' (edit again), 'r' (restore the backup) or 'k' (keep it). It is a variable
// so tests answer without a terminal.
var editChoice = askEditChoice

// editQuestion is the prompt shown on the terminal after a broken edit.
const editQuestion = "config.yaml is broken. [e]dit again, [r]estore the backup, [k]eep it as it is? [e] "

// editMaxAsks is how often an unrecognised answer is asked again before the file
// is kept as it is.
const editMaxAsks = 3

// askEditChoice asks on the terminal itself.
func askEditChoice(tty *os.File) byte { return askChoice(tty, tty) }

// askChoice writes the question to w and reads one line from r. Empty means e;
// an unrecognised answer asks again, and after editMaxAsks tries, like end of
// input, the answer is k: the file is left as the user saved it, never changed by
// a guess.
func askChoice(r io.Reader, w io.Writer) byte {
	br := bufio.NewReader(r)
	for range editMaxAsks {
		fmt.Fprint(w, editQuestion)
		line, err := br.ReadString('\n')
		if err != nil && line == "" {
			return 'k'
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "", "e", "edit":
			return 'e'
		case "r", "restore":
			return 'r'
		case "k", "keep":
			return 'k'
		}
	}
	return 'k'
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

	for {
		runErr := formrun.RunEditor(argv, cfgPath, 0, tty)
		interrupted := errors.Is(runErr, formrun.ErrInterrupted)
		if runErr != nil && !interrupted {
			return runErr
		}

		after, err := fsutil.ReadResolved(cfgPath, config.MaxFileBytes)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read %s: %w", cfgPath, err)
		}
		if bytes.Equal(before, after) && !interrupted {
			if saved {
				_ = os.RemoveAll(session.Dir())
			}
			fmt.Fprintln(stderr, "no changes")
			return nil
		}

		_, warns, err := config.Load(dirs.Config)
		var broken *config.BrokenError
		switch {
		case err == nil:
			diag.Write(stderr, warns)
			fmt.Fprintf(stderr, "config.yaml checked: ok (backup: %s)\n", session.Dir())
			if interrupted {
				return &exitError{code: exitInterrupted, msg: "interrupted"}
			}
			return nil
		case !errors.As(err, &broken):
			return err
		}

		fmt.Fprintf(stderr, "my-workspace: %v\n", broken)
		if interrupted {
			fmt.Fprintf(stderr, "my-workspace: interrupted; config.yaml is still broken, new shells replay the last good init until it is fixed; the file before your edit is in %s\n", session.Dir())
			return &exitError{code: exitInterrupted, msg: "interrupted"}
		}
		switch editChoice(tty) {
		case 'e':
			continue
		case 'r':
			err := fsutil.UpdateFile(cfgPath, 0o600, config.MaxFileBytes, func([]byte) ([]byte, error) { return before, nil })
			if err != nil {
				return fmt.Errorf("restore %s: %w", cfgPath, err)
			}
			fmt.Fprintf(stderr, "restored config.yaml from %s\n", filepath.Join(session.Dir(), config.FileName))
			return nil
		default:
			where := "config.yaml"
			if broken.Line > 0 {
				where = fmt.Sprintf("config.yaml line %d", broken.Line)
			}
			fmt.Fprintf(stderr, "my-workspace: kept as it is, still broken at %s; new shells replay the last good init until it is fixed; the file before your edit is in %s\n", where, session.Dir())
			return &exitError{code: 1, msg: "config.yaml is broken"}
		}
	}
}

// exitInterrupted is the status of a command ended by Ctrl-C or SIGTERM
// (128 + SIGINT).
const exitInterrupted = 130
