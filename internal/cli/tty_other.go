//go:build !linux

package cli

// termState is the terminal snapshot of tty_linux.go. Core targets Linux only;
// elsewhere (the macOS development host) nothing is snapshotted or restored.
type termState struct{}

func snapshotTerminal() *termState { return nil }

func (s *termState) restore() {}

func (s *termState) close() {}
