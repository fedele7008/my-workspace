package addon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// moreChecksMessage is the line appended when an add-on answered more than
// protocol.DoctorMaxChecks checks.
const moreChecksMessage = "more than 200 checks; the rest were dropped"

// RunDoctor asks the add-on at exe for its own health checks: it runs
// `<exe> __doctor` under the hardened runner (own process group, group kill at
// timeout, stdout capped at protocol.DoctorAnswerLimit, stderr discarded) and
// decodes exactly one JSON value. The answer is untrusted text that ends up on the
// user's terminal, so it is bounded and cleaned here: at most
// protocol.DoctorMaxChecks checks are kept (a warning says so when more came), each
// message and fix is cut at protocol.DoctorMaxField runes, an unknown status
// becomes an error check that names it, and every string passes matcher.Sanitize.
// A failure is an error shaped like the other hardened calls (`timed out after`,
// `exit status N`, `answer larger than 64 KiB`, `answer is not JSON`) and never
// repeats text the add-on printed. Callers pass core.addon_timeout.
func RunDoctor(exe string, env []string, timeout time.Duration) ([]protocol.DoctorCheck, error) {
	out, err := runHardenedIn(exe, []string{protocol.VerbDoctor}, env, nil, timeout, protocol.DoctorAnswerLimit)
	if err != nil {
		return nil, callError(err, "64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var res protocol.DoctorResult
	if err := dec.Decode(&res); err != nil {
		return nil, errors.New("answer is not JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("answer is not JSON")
	}

	checks := res.Checks
	more := len(checks) > protocol.DoctorMaxChecks
	if more {
		checks = checks[:protocol.DoctorMaxChecks]
	}
	cleaned := make([]protocol.DoctorCheck, 0, len(checks)+1)
	for _, c := range checks {
		status := matcher.Sanitize(c.Status)
		msg := matcher.Sanitize(c.Message)
		switch status {
		case "ok", "warn", "error":
		default:
			msg = "invalid status " + cutRunes(status, 40) + ": " + msg
			status = "error"
		}
		cleaned = append(cleaned, protocol.DoctorCheck{
			Status:  status,
			Message: cutRunes(msg, protocol.DoctorMaxField),
			Fix:     cutRunes(matcher.Sanitize(c.Fix), protocol.DoctorMaxField),
		})
	}
	if more {
		cleaned = append(cleaned, protocol.DoctorCheck{Status: "warn", Message: moreChecksMessage})
	}
	return cleaned, nil
}

// cutRunes shortens s to at most max runes, ending it with an ellipsis when it
// had to cut.
func cutRunes(s string, max int) string {
	n := 0
	for i := range s {
		if n == max {
			return s[:i] + "…"
		}
		n++
	}
	return s
}
