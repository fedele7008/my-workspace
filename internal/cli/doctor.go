package cli

import (
	"io"
	"os"

	"github.com/charmbracelet/colorprofile"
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
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor [--json]",
		Short: "Check that the setup is healthy and say how to fix what is not",
		Long: "Check the shell hook of each shell on PATH, whether init is up to date,\n" +
			"config.yaml, the enabled add-ons and the command names, and print the exact\n" +
			"fix for every problem. Nothing is changed.\n\n" +
			"With --json the same report is printed as a JSON array, one object per check\n" +
			"(id, section, status, message, fix, addon), with the same exit status.\n\n" +
			"Exit status: 0 everything is ok, 1 warnings only, 3 at least one error.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			corePath, err := resolveCorePath()
			if err != nil {
				return err
			}
			checks := doctor.Run(doctor.Env{Getenv: os.Getenv, CorePath: corePath, CoreVersion: Version})
			out := cmd.OutOrStdout()
			if asJSON {
				if err := doctor.RenderJSON(out, checks); err != nil {
					return err
				}
			} else {
				doctor.RenderText(out, checks, useColor(out, os.Environ()))
			}
			if code := doctor.ExitCode(checks); code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the report as a JSON array")
	return cmd
}

// useColor reports whether the report may be coloured: only when w is a terminal
// that understands at least ANSI colour, with NO_COLOR unset (colorprofile
// honours it, TERM=dumb and pipes).
func useColor(w io.Writer, environ []string) bool {
	return colorprofile.Detect(w, environ) >= colorprofile.ANSI
}
