package cli

import (
	"errors"
	"os"

	"github.com/spf13/cobra"

	"my-workspace/internal/picker"
	"my-workspace/pkg/protocol"
)

// chooseUninstallAddon asks which add-on to uninstall with the core's picker
// on tty and returns the picked item's ID. req is already Sanitized. Tests
// replace it.
var chooseUninstallAddon = func(tty *os.File, req protocol.PickRequest) (string, error) {
	return picker.RunWith(req, tty, os.Environ(), pickerOptions(loadPickUI(), os.Getenv))
}

// newAddonsUninstallCmd is `addons uninstall` (filled in by Task 3).
func newAddonsUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "uninstall",
		RunE: func(*cobra.Command, []string) error { return errors.New("not yet") },
	}
}
