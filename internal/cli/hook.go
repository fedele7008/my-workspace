package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/backup"
	"my-workspace/internal/dialect"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/internal/rchook"
	"my-workspace/internal/ttyio"
)

func init() { addCommand(newHookCmd) }

// exitNoTerminal is the exit status of a command that needs the user's answer
// on a terminal and has none (the same status the bundle password uses).
const exitNoTerminal = 75

// newHookCmd is `my-workspace hook install|remove [shell...] [--yes]`: it adds
// or removes the shell hook in the rc file of the named shell (D-14). The change
// is always shown first; it is applied only after `y` on the terminal or with
// --yes, after the old file has been copied into a backup folder.
func newHookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hook",
		Short: "Add or remove the my-workspace hook in a shell rc file",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageErrorf("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageErrorf("a subcommand is required (hook install, hook remove)")
		},
	}
	cmd.AddCommand(newHookSubCmd(false), newHookSubCmd(true))
	return cmd
}

func newHookSubCmd(remove bool) *cobra.Command {
	var yes bool
	use, short, long := "install [bash|zsh|fish ...] [--yes]",
		"Add the my-workspace hook to a shell's rc file",
		"Add one marked block holding the init line to the rc file of each named shell\n"+
			"(default: the shell in $SHELL): ~/.bashrc, ${ZDOTDIR:-~}/.zshrc or\n"+
			"${XDG_CONFIG_HOME:-~/.config}/fish/config.fish. The change is shown first and\n"+
			"applied after `y` on the terminal or with --yes; the old file is copied into a\n"+
			"backup folder under the state directory. Running it again changes nothing."
	name := "install"
	if remove {
		name = "remove"
		use, short = "remove [bash|zsh|fish ...] [--yes]", "Remove the my-workspace hook from a shell's rc file"
		long = "Remove the marked block from the rc file of each named shell (default: the\n" +
			"shell in $SHELL). Nothing outside the block is changed. The change is shown\n" +
			"first and applied after `y` on the terminal or with --yes, and the old file\n" +
			"is copied into a backup folder first."
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHook(cmd, name, remove, args, yes)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "apply the change without asking")
	return cmd
}

// hookShells is the shells a hook command works on: the named ones, else the
// shell in MW_SHELL, else the one $SHELL names. It never means every shell.
func hookShells(name string, args []string) ([]dialect.Shell, error) {
	var shells []dialect.Shell
	seen := map[dialect.Shell]bool{}
	for _, a := range args {
		sh, err := dialect.Parse(a)
		if err != nil {
			return nil, usageErrorf("%v", err)
		}
		if !seen[sh] {
			seen[sh] = true
			shells = append(shells, sh)
		}
	}
	if len(shells) > 0 {
		return shells, nil
	}
	for _, v := range []string{os.Getenv("MW_SHELL"), filepath.Base(os.Getenv("SHELL"))} {
		if sh, err := dialect.Parse(v); err == nil {
			return []dialect.Shell{sh}, nil
		}
	}
	return nil, usageErrorf("name the shell: hook %s bash|zsh|fish", name)
}

// confirmApply asks on the terminal whether to go ahead; the cli test package's
// TestMain replaces it so no unit test prompts on a developer's real terminal.
var confirmApply = ttyio.Confirm

func runHook(cmd *cobra.Command, name string, remove bool, args []string, yes bool) error {
	stderr := cmd.ErrOrStderr()
	shells, err := hookShells(name, args)
	if err != nil {
		return err
	}
	corePath := ""
	if !remove {
		if corePath, err = resolveCorePath(); err != nil {
			return err
		}
	}
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return err
	}

	// Compute every plan before anything is written: one refusal stops them all.
	plans, failed := planHooks(stderr, shells, corePath, remove)
	if failed {
		return &exitError{code: 1}
	}

	home := os.Getenv("HOME")
	changing := 0
	for _, p := range plans {
		rchook.Preview(stderr, p, home)
		if p.Action.Changes() {
			changing++
		}
	}
	if changing == 0 {
		return nil
	}

	if !yes {
		ok, haveTTY := confirmApply("Apply these changes? [y/N] ")
		switch {
		case !haveTTY:
			fmt.Fprintln(stderr, "run again with --yes, or on a terminal, to apply")
			return &exitError{code: exitNoTerminal}
		case !ok:
			fmt.Fprintln(stderr, "nothing was changed")
			return &exitError{code: 1}
		}
	}

	return applyHooks(stderr, dirs.State, plans, remove)
}

// planHooks computes the hook plan of every shell in shells: the block calling
// the core at corePath for an install, the block's removal when remove is set
// (corePath is not used then). A shell whose plan fails (an unterminated block,
// an unreadable rc file) is reported on stderr and left out; failed reports
// that some shell was. Nothing is written. hook, install and uninstall share it,
// so install can hook the installed core rather than the copy it runs from.
func planHooks(stderr io.Writer, shells []dialect.Shell, corePath string, remove bool) ([]rchook.Plan, bool) {
	plans := make([]rchook.Plan, 0, len(shells))
	failed := false
	for _, sh := range shells {
		var (
			p   rchook.Plan
			err error
		)
		if remove {
			p, err = rchook.PlanRemove(sh, os.Getenv)
		} else {
			p, err = rchook.PlanInstall(sh, corePath, os.Getenv)
		}
		if err != nil {
			fmt.Fprintf(stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
			failed = true
			continue
		}
		plans = append(plans, p)
	}
	return plans, failed
}

// applyHooks writes every plan that changes its rc file, the old bytes first
// copied into one backup session under stateDir, and reports each file and the
// backup folder on stderr. It stops at the first write that fails.
func applyHooks(stderr io.Writer, stateDir string, plans []rchook.Plan, remove bool) error {
	session := backup.New(stateDir, time.Now())
	verb := "installed in"
	if remove {
		verb = "removed from"
	}
	for _, p := range plans {
		if !p.Action.Changes() {
			continue
		}
		if err := rchook.Apply(p, session); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "hook: %s %s\n", verb, matcher.Sanitize(p.Path))
	}
	if session.Used() {
		fmt.Fprintf(stderr, "hook: backup in %s\n", matcher.Sanitize(session.Dir()))
	}
	return nil
}
