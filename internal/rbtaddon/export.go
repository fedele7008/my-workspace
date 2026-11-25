package rbtaddon

import (
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// payloadSchema is the version of the rbt payload (the files Export sends and
// Import reads back).
const payloadSchema = 1

// cookiePayloadPath is where the rbt login cookie travels in a bundle, and the only
// path Import accepts for it.
const cookiePayloadPath = "cookies/rbtools-cookies"

// Export is the add-on's `__export` handler. Stub: the behaviour arrives with the
// tests that pin it.
func Export(ctx addonsdk.Context, req protocol.ExportRequest) (protocol.ExportResult, error) {
	return protocol.ExportResult{Schema: 1, PayloadSchema: payloadSchema, Files: []protocol.PayloadFile{}}, nil
}
