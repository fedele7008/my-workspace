package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"

	"my-workspace/internal/config"
	"my-workspace/internal/doctor"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
)

func init() { addCommand(newDoctorCmd) }

// Exit statuses of `doctor`: 0 healthy, 1 warnings only, 3 at least one error.
// 2 stays with the usage errors.

// newDoctorCmd is `my-workspace doctor`: one pass over the rc hook of each
// shell, init freshness, config.yaml, the enabled add-ons and the command
// names, with the exact fix for every problem. Without --fix it only measures:
// nothing is written, no shell is started and no rc file is sourced (DOC-01,
// D-18). With --fix it repairs the core setup after showing the plan (D-22).
func newDoctorCmd() *cobra.Command {
	var asJSON, fix, yes, online bool
	cmd := &cobra.Command{
		Use:   "doctor [--json] [--online] [--fix [--yes]]",
		Short: "Check that the setup is healthy and say how to fix what is not",
		Long: "Check the shell hook of each shell on PATH, whether init is up to date,\n" +
			"config.yaml, the enabled add-ons and the command names, and print the exact\n" +
			"fix for every problem. Nothing is changed.\n\n" +
			"With --fix the core problems are repaired: a missing config.yaml is created,\n" +
			"the rc hook is installed or refreshed and stale init snapshots are rewritten.\n" +
			"The plan is shown first and applied after --yes (or y on the terminal); rc\n" +
			"files are copied into a backup folder first. Add-on problems keep only their\n" +
			"fix commands: add-on data is never touched.\n\n" +
			"With --online the add-ons may also check against the network (the repo\n" +
			"add-on asks each remote with git ls-remote). That is slower: an add-on may\n" +
			"take up to a minute, and several add-ons are asked at the same time.\n\n" +
			"With --json the report is printed as a JSON array, one object per check\n" +
			"(id, section, status, message, fix, addon), with the same exit status; the\n" +
			"fix plan then goes to stderr.\n\n" +
			"Exit status: 0 everything is ok, 1 warnings only, 3 at least one error;\n" +
			"with --fix and no terminal and no --yes: 75, nothing changed.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if yes && !fix {
				return usageErrorf("--yes only goes with --fix")
			}
			corePath, err := resolveCorePath()
			if err != nil {
				return err
			}
			env := doctor.Env{Getenv: os.Getenv, CorePath: corePath, CoreVersion: Version, Online: online}
			checks := doctor.Run(env)
			if fix {
				return runDoctorFix(cmd, env, checks, asJSON, yes)
			}
			return printReport(cmd, checks, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the report as a JSON array")
	cmd.Flags().BoolVar(&online, "online", false, "also let add-ons check against the network (slower; repo runs git ls-remote per profile)")
	cmd.Flags().BoolVar(&fix, "fix", false, "repair the core setup after showing the plan")
	cmd.Flags().BoolVar(&yes, "yes", false, "with --fix: apply without asking")
	return cmd
}

// printReport prints the report and returns the exit status it earns.
func printReport(cmd *cobra.Command, checks []doctor.Check, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		if err := doctor.RenderJSON(out, checks); err != nil {
			return err
		}
	} else {
		doctor.RenderTextWith(out, checks, useColor(out, os.Environ()), reportMarks())
	}
	if code := doctor.ExitCode(checks); code != 0 {
		return &exitError{code: code}
	}
	return nil
}

// reportMarks resolves the status marks once from ui.symbols and the locale
// (D-24). Only the ui section is read, and any problem with it (or with the
// file as a whole) yields the default setting: the report itself says what is
// wrong with config.yaml (D-25).
func reportMarks() doctor.Marks {
	setting := config.DefaultUI().Symbols
	if dirs, _, err := paths.Resolve(os.Getenv); err == nil {
		ui, _ := config.LoadUI(dirs.Config)
		setting = ui.WithDefaults().Symbols
	}
	return doctor.MarksFrom(config.ResolveSymbols(setting, os.Getenv))
}

// runDoctorFix is `doctor --fix`: plan, show, get consent, apply, report again.
// The plan and its previews go to stdout, except with --json, where stdout
// holds the JSON report alone.
func runDoctorFix(cmd *cobra.Command, env doctor.Env, checks []doctor.Check, asJSON, yes bool) error {
	info := cmd.OutOrStdout()
	if asJSON {
		info = cmd.ErrOrStderr()
	}
	stderr := cmd.ErrOrStderr()
	fixes, err := doctor.PlanFixes(env, checks)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: doctor --fix: %s\n", matcher.Sanitize(err.Error()))
		if rerr := printReport(cmd, checks, asJSON); rerr != nil {
			return rerr
		}
		return &exitError{code: 1}
	}
	if len(fixes) == 0 {
		fmt.Fprintln(info, "doctor: nothing to fix automatically")
		return printReport(cmd, checks, asJSON)
	}
	fmt.Fprintln(info, "doctor --fix will:")
	for _, f := range fixes {
		fmt.Fprintf(info, "  - %s\n", matcher.Sanitize(f.What))
	}
	for _, f := range fixes {
		if f.Preview != nil {
			fmt.Fprintln(info)
			f.Preview(info)
		}
	}
	if !yes {
		ok, haveTTY := confirmApply("Apply these fixes? [y/N] ")
		switch {
		case !haveTTY:
			fmt.Fprintln(stderr, "run again with --yes, or on a terminal, to apply")
			return &exitError{code: exitNoTerminal}
		case !ok:
			fmt.Fprintln(stderr, "nothing was changed")
			return &exitError{code: 1}
		}
	}

	applied := 0
	var failure error
	for _, f := range fixes {
		if err := f.Apply(); err != nil {
			failure = fmt.Errorf("%s: %w", f.What, err)
			break
		}
		applied++
	}
	suffix := "es"
	if applied == 1 {
		suffix = ""
	}
	fmt.Fprintf(info, "\ndoctor: applied %d fix%s\n", applied, suffix)
	if dir := doctor.BackupDir(fixes); dir != "" {
		fmt.Fprintf(info, "doctor: backup in %s\n", matcher.Sanitize(dir))
	}
	if failure != nil {
		fmt.Fprintf(stderr, "my-workspace: doctor --fix: %s\n", matcher.Sanitize(failure.Error()))
	}
	fmt.Fprintln(info)
	rerr := printReport(cmd, doctor.Run(env), asJSON)
	if failure != nil {
		if ee, ok := rerr.(*exitError); ok && ee.code > 1 {
			return rerr
		}
		return &exitError{code: 1}
	}
	return rerr
}

// useColor reports whether the report may be coloured: only when w is a terminal
// that understands at least ANSI colour, with NO_COLOR unset (colorprofile
// honours it, TERM=dumb and pipes).
func useColor(w io.Writer, environ []string) bool {
	return colorprofile.Detect(w, environ) >= colorprofile.ANSI
}
