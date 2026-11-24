//go:build !linux

package cli

import "time"

// adoptOrphans has nothing to adopt off Linux: there is no child subreaper, so a
// later macOS port needs another way to find the add-on's leftovers (the project
// may add macOS later, so keep this file the only place that knows). Until then
// the picker's own hang-up handling is the only defence.
func adoptOrphans() (stop func()) { return func() {} }

// stopLeftovers does nothing off Linux (see adoptOrphans).
func stopLeftovers(grace, limit time.Duration) {}
