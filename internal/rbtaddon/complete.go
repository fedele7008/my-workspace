package rbtaddon

import (
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Complete answers the core's `__complete <cmd-id> -- words...` for the ids rbt
// and review.
func Complete(ctx addonsdk.Context, cmdID string, words []string) (protocol.CompleteAnswer, error) {
	return protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}, nil
}
