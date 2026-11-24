package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/dialect"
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
	var dryRun, yes, noClone, resume bool
	var workRoot, shellList string
	cmd := &cobra.Command{
		Use:   "import FILE | --resume",
		Short: "Restore a workspace from a bundle written by export",
		Long: "Open FILE (a bundle written by `my-workspace export`), write config.yaml\n" +
			"when this machine has none, and let every add-on that is enabled here take\n" +
			"its part of the bundle. Files an import changes are first copied into a\n" +
			"timestamped folder under the state directory.\n\n" +
			"Repositories whose folder is missing here are cloned again from the remote\n" +
			"and ref stored in their profile, and the shell hook is put back for the\n" +
			"shells the bundle recorded. On a terminal you pick the repositories and\n" +
			"confirm the hook; --yes answers yes to both, --no-clone registers the\n" +
			"profiles without cloning, and --shell bash,zsh,fish names the shells to\n" +
			"hook instead of the recorded ones. Without a terminal and without --yes\n" +
			"only profiles and settings are imported. A folder that already exists is\n" +
			"never written into silently: on a terminal, a repository whose working tree\n" +
			"is in the bundle asks you to skip it, restore next to it as DIR.imported, or\n" +
			"overwrite (the old folder is first moved into the backup folder); without a\n" +
			"terminal, and with --yes, it is skipped and reported.\n\n" +
			"With --dry-run nothing is changed: the report shows what an import would do,\n" +
			"and no file, folder or backup is created.\n\n" +
			"A bundle written with `export --with-binaries` carries programs. The program\n" +
			"of an enabled add-on that this machine does not have yet is installed and\n" +
			"run only after you say yes: y at the question on the terminal, or --yes.\n" +
			"Without a yes it is neither installed nor run, and the add-on's data is kept\n" +
			"aside like that of any add-on that cannot take it yet. The program of an\n" +
			"add-on that is off is not installed. --dry-run says it would ask. The core\n" +
			"program is copied to ~/.local/bin/my-workspace when that file is missing;\n" +
			"import never runs it.\n\n" +
			"An add-on whose data cannot be imported yet (not installed, disabled in\n" +
			"config.yaml, without an import hook, or its program from the bundle not\n" +
			"confirmed) has its data kept aside, encrypted, in the state directory. Once\n" +
			"you have installed and enabled it, run `my-workspace import --resume` (no\n" +
			"FILE) to apply the kept data; it takes the same flags as import. When the\n" +
			"kept bundle carries the add-on's program and the add-on is enabled but not\n" +
			"installed, --resume asks the same question before it installs and runs that\n" +
			"program (--yes answers yes), and it never installs the core.\n\n" +
			"The bundle password comes from the MW_BUNDLE_PASSWORD environment variable\n" +
			"(or a terminal prompt); it is never taken as an argument.",
		Args: func(cmd *cobra.Command, args []string) error {
			if (resume && len(args) != 0) || (!resume && len(args) != 1) {
				return usageErrorf("import takes one bundle FILE, or --resume without one")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			stderr := cmd.ErrOrStderr()
			root, err := expandWorkRoot(workRoot, os.Getenv("HOME"))
			if err != nil {
				return err
			}
			shells, err := parseShellList(shellList)
			if err != nil {
				return err
			}
			corePath, err := resolveCorePath()
			if err != nil {
				return err
			}
			var path, password string
			var askPassword func() (string, error)
			if resume {
				// Asked only when something is pending.
				askPassword = func() (string, error) { return bundlePassword(stderr, false) }
			} else {
				path = args[0]
				if password, err = bundlePassword(stderr, false); err != nil {
					return reportExit(stderr, err)
				}
			}
			terminal := haveTerminal()
			var ask func(id, target string) (portable.TreeChoice, bool)
			if terminal && !yes && !dryRun {
				ask = askTree
			}
			sum, err := portable.Import(portable.ImportOptions{
				Path:        path,
				Password:    password,
				Resume:      resume,
				AskPassword: askPassword,
				Getenv:      os.Getenv,
				CorePath:    corePath,
				CoreVersion: Version,
				DryRun:      dryRun,
				WorkRoot:    root,
				Yes:         yes,
				NoClone:     noClone,
				Shells:      shells,
				Interactive: terminal,
				Confirm:     confirmApply,
				AskTree:     ask,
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
				return reportExit(stderr, err)
			}
			if sum.Failed > 0 {
				return reportExit(stderr, &exitError{code: 1, msg: fmt.Sprintf("import: %d add-on(s) failed", sum.Failed)})
			}
			if sum.Failures > 0 {
				return reportExit(stderr, &exitError{code: 1, msg: fmt.Sprintf("import: %d step(s) failed", sum.Failures)})
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show every change the import would make, and change nothing")
	cmd.Flags().BoolVar(&yes, "yes", false, "clone every missing repository, install the shell hook, and install and run the add-on programs the bundle carries for enabled add-ons, without asking")
	cmd.Flags().BoolVar(&resume, "resume", false, "apply the data earlier imports kept aside, for add-ons that are now installed and enabled, and (after the same question as import, or --yes) for enabled add-ons whose program the kept bundle carries; takes no FILE")
	cmd.Flags().BoolVar(&noClone, "no-clone", false, "register the profiles without cloning the missing repositories")
	cmd.Flags().StringVar(&shellList, "shell", "", "install the hook for these shells (`LIST` of bash, zsh, fish, comma-separated) instead of the ones the bundle recorded")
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

// haveTerminal reports whether the controlling terminal can be opened, which is
// what lets import ask the user questions.
func haveTerminal() bool {
	tty, err := openTTY()
	if err != nil {
		return false
	}
	_ = tty.Close()
	return true
}

// askTreeTries is how many times askTree asks before it takes the safe answer.
const askTreeTries = 3

// askTree is the per-tree question of a terminal import (D-21): the tree's folder
// already exists, so the user skips it, restores next to it as <dir>.imported, or
// overwrites it (the core moves the old folder into the backup first). It writes
// the question on /dev/tty and reads one line from it, in the terminal's normal
// line mode, like ttyio.Confirm. An empty answer is skip; an answer that is none of
// the three is asked again, and after askTreeTries the answer is skip. Only `o` or
// `overwrite` overwrites. haveTTY is false when there is no terminal.
func askTree(id, target string) (portable.TreeChoice, bool) {
	tty, err := openTTY()
	if err != nil {
		return portable.TreeSkip, false
	}
	defer tty.Close()
	return askTreeOn(tty, id, target, os.Getenv("HOME"))
}

// askTreeOn is askTree on an already open terminal.
func askTreeOn(tty io.ReadWriter, id, target, home string) (portable.TreeChoice, bool) {
	where := matcher.Sanitize(tildePath(target, home))
	prompt := fmt.Sprintf("tree %s: %s already exists. [s]kip, restore [n]ext to it as %s.imported, or [o]verwrite (the old folder moves to the backup)? [s] ",
		matcher.Sanitize(id), where, matcher.Sanitize(filepath.Base(target)))
	r := bufio.NewReaderSize(tty, 4<<10)
	for range askTreeTries {
		if _, err := io.WriteString(tty, prompt); err != nil {
			return portable.TreeSkip, false
		}
		line, err := r.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) && len(line) == 0 {
			return portable.TreeSkip, true
		}
		switch strings.ToLower(strings.TrimSpace(string(line))) {
		case "", "s", "skip":
			return portable.TreeSkip, true
		case "n", "next":
			return portable.TreeBeside, true
		case "o", "overwrite":
			return portable.TreeOverwrite, true
		}
		_, _ = io.WriteString(tty, "please answer s, n or o\n")
	}
	return portable.TreeSkip, true
}

// parseShellList is the --shell value as shell names: comma-separated, each one
// a shell dialect.Parse knows. An empty value is no list.
func parseShellList(value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	var out []string
	for _, n := range strings.Split(value, ",") {
		sh, err := dialect.Parse(strings.TrimSpace(n))
		if err != nil {
			return nil, usageErrorf("import: --shell: %v", err)
		}
		out = append(out, string(sh))
	}
	return out, nil
}
