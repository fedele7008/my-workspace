// Package cli holds the cobra command tree of the my-workspace core.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/pkg/protocol"
)

// Version is the core version. cmd/my-workspace sets it from a variable that
// -ldflags -X can override at release time.
var Version = "dev"

// usageError marks a command-line usage problem: Run prints usage to stderr
// and exits 2 with nothing on stdout.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usageErrorf(format string, a ...any) error {
	return &usageError{msg: fmt.Sprintf(format, a...)}
}

// exactArgs is cobra.ExactArgs with the failure classified as a usage error.
func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return usageErrorf("%s: accepts %d arg(s), received %d", cmd.CommandPath(), n, len(args))
		}
		return nil
	}
}

// extraCommands are the commands registered from init() of the file that defines
// them, so adding a command never edits this file again.
var extraCommands []func() *cobra.Command

// addCommand registers a command constructor for NewRoot. Call it from init().
func addCommand(f func() *cobra.Command) { extraCommands = append(extraCommands, f) }

// resolveCorePath is the absolute, symlink-free path of the running core binary:
// the path add-ons are told in MW_CORE and the one a generated shell function
// calls. init, export, import, hook and doctor share it.
func resolveCorePath() (string, error) {
	corePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate core binary: %w", err)
	}
	if corePath, err = filepath.EvalSymlinks(corePath); err != nil {
		return "", fmt.Errorf("resolve core binary path: %w", err)
	}
	return corePath, nil
}

// NewRoot builds the root command with the init and version subcommands.
func NewRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "my-workspace",
		Short:         "Personal workspace helper: shell integration core",
		SilenceUsage:  true,
		SilenceErrors: true,
		// Bare invocation and unknown subcommands are usage errors, not success.
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageErrorf("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return usageErrorf("a subcommand is required")
		},
	}
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return &usageError{msg: err.Error()}
	})
	root.SetHelpFunc(rootHelp)
	// cobra's own `completion` command would complete the binary's name, not the
	// user's function names; the entry stub asks `__complete` instead.
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(newVersionCmd(), newInitCmd(), newRunCmd(), newConfigCmd(), newAddonsCmd(), newQueryCmd(), newPickCmd())
	for _, f := range extraCommands {
		root.AddCommand(f())
	}
	registerCompletions(root)
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the core version",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "my-workspace %s (protocol %d)\n", Version, protocol.Version)
			return err
		},
	}
}

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init <bash|zsh|fish>",
		Short: "Print the shell integration script for the given shell",
		Long: "Print the shell integration script for the given shell.\n\n" +
			"Add one line to your rc file:\n" +
			"  bash, zsh:  eval \"$(my-workspace init <shell>)\"\n" +
			"  fish:       my-workspace init fish | source",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sh, err := dialect.Parse(args[0])
			if err != nil {
				return &usageError{msg: err.Error()}
			}
			corePath, err := os.Executable()
			if err != nil {
				return fmt.Errorf("locate core binary: %w", err)
			}
			if corePath, err = filepath.EvalSymlinks(corePath); err != nil {
				return fmt.Errorf("resolve core binary path: %w", err)
			}
			// Generate reads config.yaml from the dirs the environment names and
			// reports problems on stderr, one line each (D-10).
			script := initgen.Generate(initgen.Options{
				Shell:       sh,
				CorePath:    corePath,
				CoreVersion: Version,
				Getenv:      os.Getenv,
				Stderr:      cmd.ErrOrStderr(),
			})
			// Everything on stdout is eval'd by the shell: write the whole script
			// exactly once (Pitfall 14).
			_, err = cmd.OutOrStdout().Write(script)
			return err
		},
	}
}

// Run executes the CLI with explicit streams and returns the process exit code:
// 0 on success, 2 for usage errors (usage on stderr, nothing on stdout) and 1
// for any other failure.
func Run(args []string, stdout, stderr io.Writer) int {
	return runWithStdin(args, nil, stdout, stderr)
}

// runWithStdin is Run with an explicit stdin (nil keeps the process's own), so
// tests can feed a command a request without touching os.Stdin.
func runWithStdin(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root := NewRoot()
	// Usage, help and every CommandPath-based message show the name the user
	// types, not the binary's (D-04).
	root.Use = entryName(os.Getenv)
	if stdin != nil {
		root.SetIn(stdin)
	}
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	var xe *exitError
	if errors.As(err, &xe) {
		return xe.code
	}
	var ue *usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(stderr, "my-workspace: %s\n\n%s", ue.msg, cmd.UsageString())
		return 2
	}
	fmt.Fprintf(stderr, "my-workspace: %v\n", err)
	return 1
}

// Main runs the CLI against the process streams and returns the exit code.
func Main() int {
	return Run(os.Args[1:], os.Stdout, os.Stderr)
}
