package cli

import (
	"io"
	"os"

	"github.com/spf13/cobra"

	"my-workspace/internal/doctor"
)

func init() { addCommand(newDoctorCmd) }

// Exit statuses of `doctor`: 0 healthy, 1 warnings only, 3 at least one error.
// 2 stays with the usage errors.

// newDoctorCmd is `my-workspace doctor`: one pass over the rc hook of each
// shell, init freshness, config.yaml, the enabled add-ons and the command
// names, with the exact fix for every problem. It only measures: nothing is
// written, no shell is started and no rc file is sourced (DOC-01, D-18).
func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check that the setup is healthy and say how to fix what is not",
		Long: "Check the shell hook of each shell on PATH, whether init is up to date,\n" +
			"config.yaml, the enabled add-ons and the command names, and print the exact\n" +
			"fix for every problem. Nothing is changed.\n\n" +
			"Exit status: 0 everything is ok, 1 warnings only, 3 at least one error.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			corePath, err := resolveCorePath()
			if err != nil {
				return err
			}
			checks := doctor.Run(doctor.Env{Getenv: os.Getenv, CorePath: corePath, CoreVersion: Version})
			doctor.RenderText(cmd.OutOrStdout(), checks, false)
			if code := doctor.ExitCode(checks); code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
}

// useColor is not implemented yet (RED stub).
func useColor(w io.Writer, environ []string) bool { return false }
