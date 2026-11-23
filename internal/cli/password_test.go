package cli

import (
	"os"
	"testing"

	"my-workspace/internal/ttyio"
)

// TestMain keeps every test in this package off the developer's real terminal:
// the terminal prompt answers "no terminal" unless a test replaces it.
func TestMain(m *testing.M) {
	readTerminalPassword = func(string) (string, error) { return "", ttyio.ErrNoTTY }
	os.Exit(m.Run())
}
