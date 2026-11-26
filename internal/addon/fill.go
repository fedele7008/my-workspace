package addon

import (
	"errors"
	"time"

	"my-workspace/pkg/protocol"
)

// RunFill is a stub until Plan 04.4-12 Task 2 GREEN.
func RunFill(exe string, env []string, req protocol.FillRequest, timeout time.Duration) (protocol.FillAnswer, error) {
	return protocol.FillAnswer{}, errors.New("not implemented")
}
