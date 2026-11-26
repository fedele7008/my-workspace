package rbtaddon

import (
	"path/filepath"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	registerHook(func(_ *protocol.Manifest, h *addonsdk.Handlers) {
		// The SDK declares protocol.FeatureFill by itself once Fill is set.
		h.Fill = Fill
	})
}

// Fill is the add-on's `__fill` handler (D-31, D-32): before `my-workspace config
// edit rbt` opens rbt.yaml it adds every missing key and comment to each usable
// profile entry, and the default key, through ProfileStore.Fill, under the
// store's lock with the atomic write, and answers Changed truthfully. It never
// changes a value. rbt.reviews.yaml (the reviews file) is data the add-on
// records, not configuration, so it is answered unchanged and never touched. A
// missing rbt.yaml is no change and is not created. An unknown file id, a path
// that is not absolute and a file it cannot read or parse are problems (the core
// shows them as warnings) and the file is left as it is. The answer carries only
// Changed and problems, never a value of the file (the api_token included).
func Fill(_ addonsdk.Context, req protocol.FillRequest) (protocol.FillAnswer, error) {
	switch req.File {
	case reviewsFileID:
		return protocol.FillAnswer{}, nil
	case profilesFileID:
	default:
		return protocol.FillAnswer{Problems: []string{"unknown file " + matcher.Sanitize(req.File)}}, nil
	}
	if !filepath.IsAbs(req.Path) {
		return protocol.FillAnswer{Problems: []string{"the path must be absolute; rbt.yaml left as it is"}}, nil
	}
	changed, err := (&ProfileStore{Path: req.Path}).Fill()
	if err != nil {
		return protocol.FillAnswer{Problems: []string{matcher.Sanitize(err.Error()) + "; left as it is"}}, nil
	}
	return protocol.FillAnswer{Changed: changed}, nil
}
