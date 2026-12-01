//go:build !linux

package ttyio

// foregroundGroup is false where the foreground check is not implemented, so
// a typed-name confirm there is always blocked (fail closed): the project is
// Linux-only, and a port must add its own check before it can confirm.
func foregroundGroup(uintptr) bool { return false }
