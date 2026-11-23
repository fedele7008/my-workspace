package addon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// CompleteTimeout is the deadline of one completion call (RESEARCH A8): a Tab
// must come back, with candidates or with nothing, in well under a second. The
// core uses the smaller of it and core.addon_timeout.
const CompleteTimeout = 500 * time.Millisecond

// RunComplete asks the add-on at exe for the completions of words: it runs
// `<exe> __complete <cmd-id> -- <words...>` under the hardened runner (own
// process group, group kill at timeout, stdin /dev/null, stdout capped at
// protocol.CompleteAnswerLimit, stderr discarded) and decodes exactly one JSON
// value. The answer is untrusted text that ends up in the user's command line, so
// it is bounded and cleaned here and never relayed raw: at most
// protocol.CompleteMaxCandidates candidates are kept; a candidate whose value is
// empty, longer than protocol.CompleteMaxField runes, changed by matcher.Sanitize
// (a control character, an escape, invalid UTF-8) or holding a tab or a newline is
// dropped; a description has its tabs and line breaks turned into spaces, passes
// matcher.Sanitize and is cut at protocol.CompleteMaxField runes.
//
// A failure is an error shaped like the other hardened calls (`timed out after`,
// `exit status N`, `answer larger than 256 KiB`, `answer is not JSON`) and never
// repeats text the add-on printed.
func RunComplete(exe string, env []string, cmdID string, words []string, timeout time.Duration) (protocol.CompleteAnswer, error) {
	args := append([]string{protocol.VerbComplete, cmdID, "--"}, words...)
	out, err := runHardenedIn(exe, args, env, nil, timeout, protocol.CompleteAnswerLimit)
	if err != nil {
		return protocol.CompleteAnswer{}, callError(err, "256 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var ans protocol.CompleteAnswer
	if err := dec.Decode(&ans); err != nil {
		return protocol.CompleteAnswer{}, errors.New("answer is not JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return protocol.CompleteAnswer{}, errors.New("answer is not JSON")
	}

	kept := make([]protocol.CompleteCandidate, 0, min(len(ans.Candidates), protocol.CompleteMaxCandidates))
	for _, c := range ans.Candidates {
		if len(kept) == protocol.CompleteMaxCandidates {
			break
		}
		if !cleanCandidateValue(c.Value) {
			continue
		}
		desc := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(c.Description)
		kept = append(kept, protocol.CompleteCandidate{
			Value:       c.Value,
			Description: cutRunes(matcher.Sanitize(desc), protocol.CompleteMaxField),
		})
	}
	return protocol.CompleteAnswer{Candidates: kept, NoSpace: ans.NoSpace}, nil
}

// cleanCandidateValue reports whether v may become a word in the user's command
// line: non-empty, at most protocol.CompleteMaxField runes, unchanged by
// matcher.Sanitize and free of the characters the core's own line format uses.
func cleanCandidateValue(v string) bool {
	if v == "" || utf8.RuneCountInString(v) > protocol.CompleteMaxField {
		return false
	}
	if strings.ContainsAny(v, "\t\n\r") {
		return false
	}
	return matcher.Sanitize(v) == v
}
