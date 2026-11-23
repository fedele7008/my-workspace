//go:build !linux

package picker

// Off Linux the portable default of rawPending in typeahead.go applies: no raw
// switch of our own and a pending count of 0, so every LF is Ctrl-J. The core
// targets Linux; the macOS development host only builds and unit-tests.
