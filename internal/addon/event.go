package addon

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// eventTextRunes is the longest message or warning of an event answer the core
// keeps, in runes.
const eventTextRunes = 500

// RunEvent tells the add-on at exe about one event: it runs `<exe> __event
// <event>` under the hardened runner (own process group, group kill at timeout,
// stdout capped at protocol.EventAnswerLimit, stderr discarded) with req on
// stdin and returns the answer. The answer must be exactly one JSON value. Its
// message and warnings are cleaned for the terminal (control characters out, at
// most 500 runes each) and at most protocol.EventMaxWarnings warnings are kept.
// A failure is an error naming the rule that was broken; it never repeats text
// the add-on sent. Events are hints delivered at most once, so callers never
// retry.
func RunEvent(exe string, env []string, req protocol.EventRequest, timeout time.Duration) (protocol.EventAnswer, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return protocol.EventAnswer{}, fmt.Errorf("encode event: %w", err)
	}
	if len(body) > protocol.EventRequestLimit {
		return protocol.EventAnswer{}, fmt.Errorf("event larger than %d KiB", protocol.EventRequestLimit>>10)
	}
	out, err := runHardenedIn(exe, []string{protocol.VerbEvent, req.Event}, env, body, timeout, protocol.EventAnswerLimit)
	if err != nil {
		return protocol.EventAnswer{}, callError(err, "64 KiB")
	}
	var ans protocol.EventAnswer
	if err := decodeOne(out, &ans); err != nil {
		return protocol.EventAnswer{}, errors.New("answer is not JSON")
	}
	ans.Message = cleanEventText(ans.Message)
	if len(ans.Warnings) > protocol.EventMaxWarnings {
		ans.Warnings = ans.Warnings[:protocol.EventMaxWarnings]
	}
	warnings := ans.Warnings[:0:0]
	for _, w := range ans.Warnings {
		if w = cleanEventText(w); w != "" {
			warnings = append(warnings, w)
		}
	}
	ans.Warnings = warnings
	return ans, nil
}

// cleanEventText removes the characters that could drive a terminal and cuts s
// at eventTextRunes runes.
func cleanEventText(s string) string {
	s = matcher.Sanitize(s)
	if r := []rune(s); len(r) > eventTextRunes {
		s = string(r[:eventTextRunes])
	}
	return s
}
