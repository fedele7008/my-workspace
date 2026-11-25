package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// The ids of the two files in the manifest's files declaration.
const (
	profilesFileID = "profiles"
	reviewsFileID  = "reviews"
)

// ConfigFiles is the manifest `files` declaration: the two files this add-on owns,
// which `my-workspace config edit rbt` can open and have checked (03.2 D-15). The
// paths are relative to the config directory.
var ConfigFiles = []protocol.ConfigFile{
	{ID: profilesFileID, Path: "rbt.yaml", Summary: "rbt profiles and links"},
	{ID: reviewsFileID, Path: recordsFile, Summary: "review aliases and bugs"},
}

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Files = append(m.Files, ConfigFiles...)
		h.Validate = Validate
	})
}

// problemLineRE splits the stores' `rbt.yaml line N: message` and
// `rbt.reviews.yaml: message` texts into the line and the message; the core adds
// the file name and line again when it prints the problem.
var problemLineRE = regexp.MustCompile(`^rbt(?:\.reviews)?\.yaml(?: line (\d+))?: (.*)$`)

func problemOf(text string) protocol.ValidateProblem {
	if m := problemLineRE.FindStringSubmatch(text); m != nil {
		line := 0
		if m[1] != "" {
			line, _ = strconv.Atoi(m[1])
		}
		return protocol.ValidateProblem{Line: line, Message: matcher.Sanitize(m[2])}
	}
	return protocol.ValidateProblem{Message: matcher.Sanitize(text)}
}

// Validate is the add-on's `__validate` handler (03.2 D-16): it reads the file the
// core resolved for req.File and runs the same decoding the add-on uses at run
// time. A file that is not there is fine (nothing recorded yet). A file that does
// not decode, or that repeats a top-level key (the second would be silently
// ignored), is not ok and gives its problem with the line; every note the loader
// makes (an entry it ignores, an unknown key it keeps, a missing schema) is a
// problem too, but the answer stays ok. It never changes the file.
func Validate(ctx addonsdk.Context, req protocol.ValidateRequest) (protocol.ValidateAnswer, error) {
	label := ""
	switch req.File {
	case profilesFileID:
		label = "rbt.yaml"
	case reviewsFileID:
		label = recordsFile
	default:
		return protocol.ValidateAnswer{}, fmt.Errorf("unknown file id %q", matcher.Sanitize(req.File))
	}
	if !filepath.IsAbs(req.Path) {
		return protocol.ValidateAnswer{}, errors.New("the path must be absolute")
	}
	notOK := func(text string) protocol.ValidateAnswer {
		return protocol.ValidateAnswer{OK: false, Problems: []protocol.ValidateProblem{problemOf(text)}}
	}
	data, err := fsutil.ReadResolved(req.Path, StoreMax)
	if errors.Is(err, os.ErrNotExist) {
		return protocol.ValidateAnswer{OK: true}, nil
	}
	if err != nil {
		return notOK(err.Error()), nil
	}
	doc, _, err := parseDocFor(label, data)
	if err != nil {
		return notOK(err.Error()), nil
	}
	if doc == nil {
		return protocol.ValidateAnswer{OK: true}, nil
	}
	root := doc.Content[0]
	var warns []string
	if req.File == profilesFileID {
		m, err := buildModel(root)
		if err != nil {
			return notOK(err.Error()), nil
		}
		warns = m.warns
	} else {
		m, err := buildRecModel(root)
		if err != nil {
			return notOK(err.Error()), nil
		}
		warns = m.warns
	}

	var problems []protocol.ValidateProblem
	ok := true
	seen := map[string]bool{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k := root.Content[i]
		if seen[k.Value] {
			ok = false
			problems = append(problems, protocol.ValidateProblem{Line: k.Line, Message: fmt.Sprintf("duplicate key %s; the later one would be ignored", matcher.Sanitize(k.Value))})
		}
		seen[k.Value] = true
	}
	for _, w := range warns {
		problems = append(problems, problemOf(w))
	}
	return protocol.ValidateAnswer{OK: ok, Problems: problems}, nil
}
