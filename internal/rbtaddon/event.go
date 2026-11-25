package rbtaddon

import (
	"encoding/json"
	"errors"

	"my-workspace/pkg/addonsdk"
)

// Event is the add-on's `__event` handler. (RED stub: the behaviour comes next.)
func Event(ctx addonsdk.Context, event string, data json.RawMessage) ([]string, error) {
	return nil, errors.New("not implemented")
}
