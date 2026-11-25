package rbtaddon

import (
	"time"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// rbtProbeTimeout bounds each call of real rbt that doctor makes.
var rbtProbeTimeout = 3 * time.Second

// runRbt runs real rbt at path with args. (RED stub: the behaviour comes next.)
var runRbt = func(path string, timeout time.Duration, args ...string) (stdout, stderr string, err error) {
	return "", "", nil
}

// parseRbtHelpVerbs lists the verbs in the text of `rbt help`. (RED stub.)
func parseRbtHelpVerbs(text string) []string { return nil }

// Doctor is the add-on's `__doctor` handler. (RED stub.)
func Doctor(ctx addonsdk.Context) ([]protocol.DoctorCheck, error) { return nil, nil }
