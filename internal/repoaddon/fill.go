package repoaddon

import (
	"os"
	"path/filepath"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Fill is the add-on's `__fill` handler (D-32): before `my-workspace config edit
// repo` opens repo.yaml, it adds every missing profile key and comment to each
// usable entry through Store.Fill, under the store's lock with the atomic write,
// and answers Changed truthfully. It never changes a value. A missing file is no
// change and is not created. An unknown file id, a path that is not absolute and
// a file it cannot read or parse are problems (the core shows them as warnings)
// and the file is left as it is.
func Fill(ctx addonsdk.Context, req protocol.FillRequest) (protocol.FillAnswer, error) {
	if req.File != profilesFileID {
		return protocol.FillAnswer{Problems: []string{"unknown file " + matcher.Sanitize(req.File)}}, nil
	}
	if !filepath.IsAbs(req.Path) {
		return protocol.FillAnswer{Problems: []string{"the path must be absolute; repo.yaml left as it is"}}, nil
	}
	store := &Store{Path: req.Path, Home: os.Getenv("HOME")}
	changed, err := store.Fill()
	if err != nil {
		return protocol.FillAnswer{Problems: []string{matcher.Sanitize(err.Error()) + "; left as it is"}}, nil
	}
	return protocol.FillAnswer{Changed: changed}, nil
}
