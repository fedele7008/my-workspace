package rbtaddon

import (
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Fill is the add-on's `__fill` handler; not written yet.
func Fill(ctx addonsdk.Context, req protocol.FillRequest) (protocol.FillAnswer, error) {
	return protocol.FillAnswer{}, nil
}
