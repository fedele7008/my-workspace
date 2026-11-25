package rbtaddon

import (
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// ConfigFiles is the manifest `files` declaration. (RED stub: it declares nothing yet.)
var ConfigFiles []protocol.ConfigFile

// Validate is the add-on's `__validate` handler. (RED stub.)
func Validate(ctx addonsdk.Context, req protocol.ValidateRequest) (protocol.ValidateAnswer, error) {
	return protocol.ValidateAnswer{}, nil
}
