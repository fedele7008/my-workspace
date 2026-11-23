package repoaddon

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

// profilesFileID is the id of repo.yaml in the manifest's files declaration.
const profilesFileID = "profiles"

// ConfigFiles is the manifest `files` declaration: the one file this add-on owns,
// which `my-workspace config edit repo` can open and have checked (D-15).
var ConfigFiles = []protocol.ConfigFile{{ID: profilesFileID, Path: "repo.yaml", Summary: "repo profiles"}}

// problemLineRE splits the store's `repo.yaml line N: message` and
// `repo.yaml: message` texts into the line and the message; the core adds the
// file name and line again when it prints the problem.
var problemLineRE = regexp.MustCompile(`^repo\.yaml(?: line (\d+))?: (.*)$`)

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

// Validate is the add-on's `__validate` handler (D-16): it reads the file the
// core resolved for req.File and runs the same decoding the add-on uses at run
// time. A file that is not there is fine (no profiles yet). A file that does not
// decode, or that repeats a top-level key (the second would be silently ignored),
// is not ok and gives one problem with its line; every note the store makes while
// loading (an entry it ignores, an unknown key it keeps, a missing schema) is a
// problem too, but the answer stays ok. It never changes the file.
func Validate(ctx addonsdk.Context, req protocol.ValidateRequest) (protocol.ValidateAnswer, error) {
	if req.File != profilesFileID {
		return protocol.ValidateAnswer{}, fmt.Errorf("unknown file id %q", matcher.Sanitize(req.File))
	}
	if !filepath.IsAbs(req.Path) {
		return protocol.ValidateAnswer{}, errors.New("the path must be absolute")
	}
	data, err := fsutil.ReadResolved(req.Path, StoreMax)
	if errors.Is(err, os.ErrNotExist) {
		return protocol.ValidateAnswer{OK: true}, nil
	}
	if err != nil {
		return protocol.ValidateAnswer{OK: false, Problems: []protocol.ValidateProblem{{Message: matcher.Sanitize(err.Error())}}}, nil
	}

	store := &Store{Path: req.Path, Home: os.Getenv("HOME")}
	_, warns, err := store.decode(data)
	if err != nil {
		return protocol.ValidateAnswer{OK: false, Problems: []protocol.ValidateProblem{problemOf(err.Error())}}, nil
	}

	var problems []protocol.ValidateProblem
	ok := true
	if st, perr := parse(data); perr == nil && st.root != nil {
		seen := map[string]bool{}
		for i := 0; i+1 < len(st.root.Content); i += 2 {
			k := st.root.Content[i]
			if seen[k.Value] {
				ok = false
				problems = append(problems, protocol.ValidateProblem{Line: k.Line, Message: fmt.Sprintf("duplicate key %s; the later one would be ignored", matcher.Sanitize(k.Value))})
			}
			seen[k.Value] = true
		}
	}
	for _, w := range warns {
		problems = append(problems, problemOf(w))
	}
	return protocol.ValidateAnswer{OK: ok, Problems: problems}, nil
}
