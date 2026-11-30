package cli

import (
	"errors"
	"os"

	"github.com/spf13/cobra"

	"my-workspace/internal/picker"
	"my-workspace/pkg/protocol"
)

// chooseInstallAddon asks which add-on to install with the core's picker on
// tty and returns the picked item's ID. req is already Sanitized. Tests
// replace it.
var chooseInstallAddon = func(tty *os.File, req protocol.PickRequest) (string, error) {
	return picker.RunWith(req, tty, os.Environ(), pickerOptions(loadPickUI(), os.Getenv))
}

// newAddonsInstallCmd is `addons install` (filled in by Task 2).
func newAddonsInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "install",
		RunE: func(*cobra.Command, []string) error { return errors.New("not yet") },
	}
}
