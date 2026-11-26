package addon

import (
	"encoding/json"
	"time"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// RunFill asks the add-on at exe to fill one of its declared files (D-32): it
// runs `<exe> __fill` under the hardened runner (own process group, group kill
// at timeout, stdout capped at protocol.FillAnswerLimit, stderr discarded) with
// req on stdin and decodes exactly one JSON value, like RunValidate. The
// add-on writes the file itself, under its own lock; the core only reports what
// it answered. The problems are untrusted text for the user's terminal: at most
// protocol.ValidateMaxProblems are kept, each passes matcher.Sanitize and is cut
// at 500 runes, and an empty one is dropped. A failure is an error shaped like
// the other hardened calls (`timed out after`, `exit status N`, `answer larger
// than 64 KiB`, `answer is not JSON`) and never repeats text the add-on printed.
// Callers pass core.addon_timeout.
func RunFill(exe string, env []string, req protocol.FillRequest, timeout time.Duration) (protocol.FillAnswer, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return protocol.FillAnswer{}, err
	}
	out, err := runHardenedIn(exe, []string{protocol.VerbFill}, env, body, timeout, protocol.FillAnswerLimit)
	if err != nil {
		return protocol.FillAnswer{}, callError(err, "64 KiB")
	}
	var ans protocol.FillAnswer
	if err := decodeOne(out, &ans); err != nil {
		return protocol.FillAnswer{}, err
	}
	var problems []string
	for _, p := range ans.Problems {
		if len(problems) == protocol.ValidateMaxProblems {
			break
		}
		if clean := cutRunes(matcher.Sanitize(p), validateMessageMax); clean != "" {
			problems = append(problems, clean)
		}
	}
	return protocol.FillAnswer{Changed: ans.Changed, Problems: problems}, nil
}
