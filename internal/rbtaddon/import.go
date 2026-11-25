package rbtaddon

import (
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Import is the add-on's `__import` handler. Stub: the behaviour arrives with the
// tests that pin it.
func Import(ctx addonsdk.Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
	return protocol.ImportResult{Schema: 1, Changes: []protocol.Change{}}, nil
}

// writeCookieIfAbsent writes the cookie file under home. Stub.
func writeCookieIfAbsent(home string, data []byte) (written bool, err error) {
	return false, nil
}
