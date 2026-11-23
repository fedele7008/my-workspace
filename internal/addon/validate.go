package addon

import (
	"encoding/json"
	"time"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// validateMessageMax is how many runes of one problem message are kept.
const validateMessageMax = 500

// RunValidate asks the add-on at exe to check one of its declared files: it runs
// `<exe> __validate` under the hardened runner (own process group, group kill at
// timeout, stdout capped at protocol.ValidateAnswerLimit, stderr discarded) with
// req on stdin and decodes exactly one JSON value. The answer is untrusted text
// for the user's terminal, so it is bounded and cleaned here: at most
// protocol.ValidateMaxProblems problems are kept, a message passes
// matcher.Sanitize and is cut at 500 runes, and a negative line is dropped to 0.
// A failure is an error shaped like the other hardened calls (`timed out after`,
// `exit status N`, `answer larger than 64 KiB`, `answer is not JSON`) and never
// repeats text the add-on printed. Callers pass core.addon_timeout.
func RunValidate(exe string, env []string, req protocol.ValidateRequest, timeout time.Duration) (protocol.ValidateAnswer, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return protocol.ValidateAnswer{}, err
	}
	out, err := runHardenedIn(exe, []string{protocol.VerbValidate}, env, body, timeout, protocol.ValidateAnswerLimit)
	if err != nil {
		return protocol.ValidateAnswer{}, callError(err, "64 KiB")
	}
	var ans protocol.ValidateAnswer
	if err := decodeOne(out, &ans); err != nil {
		return protocol.ValidateAnswer{}, err
	}
	problems := ans.Problems
	if len(problems) > protocol.ValidateMaxProblems {
		problems = problems[:protocol.ValidateMaxProblems]
	}
	cleaned := make([]protocol.ValidateProblem, 0, len(problems))
	for _, p := range problems {
		line := p.Line
		if line < 0 {
			line = 0
		}
		cleaned = append(cleaned, protocol.ValidateProblem{
			Line:    line,
			Message: cutRunes(matcher.Sanitize(p.Message), validateMessageMax),
		})
	}
	if len(cleaned) == 0 {
		cleaned = nil
	}
	return protocol.ValidateAnswer{OK: ans.OK, Problems: cleaned}, nil
}
