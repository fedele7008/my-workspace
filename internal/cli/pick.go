package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"my-workspace/internal/config"
	"my-workspace/internal/paths"
	"my-workspace/internal/picker"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// openTTY opens the controlling terminal the picker draws on and reads keys
// from. It is a variable so tests replace it: a host `go test` must never grab
// a developer's terminal.
var openTTY = func() (*os.File, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) }

// newPickCmd is the hidden `pick` subcommand: the request is JSON on stdin, the
// UI is drawn on /dev/tty (never on stdout, which a shell function may be
// capturing), the answer is `{"id":"..."}` on stdout. Exit codes: 0 chosen,
// protocol.PickExitCancelled cancelled, protocol.PickExitNoTTY no terminal (the
// candidates are listed plain on stderr), 1 any other failure.
func newPickCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "pick",
		Short:  "Draw a fuzzy picker on the terminal for the JSON request on stdin (used by add-ons)",
		Hidden: true,
		Args:   exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPick(cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

func runPick(stdin io.Reader, stdout, stderr io.Writer) error {
	body, err := io.ReadAll(io.LimitReader(stdin, protocol.PickMaxBytes+1))
	if err != nil {
		return fmt.Errorf("read pick request: %w", err)
	}
	if len(body) > protocol.PickMaxBytes {
		return errors.New("pick request larger than 4 MiB")
	}
	var req protocol.PickRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return fmt.Errorf("pick request is not valid JSON: %w", err)
	}
	if err := picker.Validate(req); err != nil {
		return err
	}
	if picker.Count(req) == 0 {
		return errors.New("nothing to pick")
	}
	clean := picker.Sanitized(req)
	tty, err := openTTY()
	if err != nil {
		picker.WritePlainWith(stderr, clean, pickerOptions(loadPickUI(), os.Getenv))
		return &exitError{code: protocol.PickExitNoTTY}
	}
	defer tty.Close()
	id, err := picker.RunWith(clean, tty, os.Environ(), pickerOptions(loadPickUI(), os.Getenv))
	if errors.Is(err, addonsdk.ErrCancelled) {
		return &exitError{code: protocol.PickExitCancelled}
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(protocol.PickResult{ID: id})
}

// loadPickUI reads the `ui:` section of config.yaml tolerantly: pick runs inside
// an add-on's jump and prints no ui warnings (init, doctor and config edit
// report them), so any problem, down to an unresolvable config dir, just means
// the defaults (D-25). The add-on's environment carries MW_CONFIG_DIR, which
// paths.Resolve honours.
func loadPickUI() config.UI {
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return config.DefaultUI()
	}
	u, _ := config.LoadUI(dirs.Config)
	return u.WithDefaults()
}

// pickerOptions maps the ui settings to picker options. Every field is read
// from u, never from a constant: the former built-ins are DefaultUI values. With
// the ASCII symbol set an unchanged default cursor becomes ">" and the section
// rules and hints are ASCII, so the picker stays readable on a terminal without
// Unicode (D-24). NO_COLOR is not handled
// here: the picker's colour profile detection wins over any colour set here.
func pickerOptions(u config.UI, getenv func(string) string) picker.Options {
	u = u.WithDefaults()
	o := picker.Options{
		MaxRows:      u.Picker.MaxRows,
		Fullscreen:   u.Picker.Layout == config.LayoutFullscreen,
		PromptBottom: u.Picker.Prompt == config.PromptBottom,
		Cursor:       u.Picker.Cursor,
		Accent:       u.Colors.Accent,
		Match:        u.Colors.Match,
		Selected:     u.Colors.Selected,
		Mono:         u.Theme == config.ThemeMono,
		HighContrast: u.Theme == config.ThemeHighContrast,
		ASCII:        config.ResolveSymbols(u.Symbols, getenv).IsASCII(),
	}
	if o.Cursor == config.DefaultCursor && o.ASCII {
		o.Cursor = ">"
	}
	return o
}
