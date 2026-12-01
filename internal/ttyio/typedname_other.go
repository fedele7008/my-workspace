//go:build !linux

package ttyio

import "errors"

// foregroundGroup is false where the foreground check is not implemented, so
// a typed-name confirm there is always blocked (fail closed): the project is
// Linux-only, and a port must add its own check before it can confirm.
func foregroundGroup(uintptr) bool { return false }

// discardTypeAhead is an error where the flush is not implemented, so a
// typed-name confirm there fails closed (it is already blocked by
// foregroundGroup).
func discardTypeAhead(uintptr) error { return errors.New("no type-ahead flush on this system") }
