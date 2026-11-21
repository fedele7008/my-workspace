package addon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"time"

	"my-workspace/pkg/protocol"
)

var capabilityRE = regexp.MustCompile(`^[a-z][a-z0-9-]*\.[a-z][a-z0-9._-]*$`)

// ValidCapability reports whether s is a well-formed capability name:
// <provider>.<capability>, the provider being an add-on name.
func ValidCapability(s string) bool { return capabilityRE.MatchString(s) }

// RunQuery asks the add-on at exe for capability: it runs `<exe> __query
// <capability>` under the hardened runner with req on stdin and returns the
// answer, which must be exactly one JSON value of at most protocol.QueryLimit
// bytes. The add-on's stderr is discarded, so a failure carries its exit status
// and nothing the add-on printed.
func RunQuery(exe string, env []string, capability string, req []byte, timeout time.Duration) ([]byte, error) {
	if req == nil {
		req = []byte{}
	}
	out, err := runHardenedIn(exe, []string{protocol.VerbQuery, capability}, env, req, timeout, protocol.QueryLimit)
	if err != nil {
		var over *overflowError
		var ee *exec.ExitError
		switch {
		case errors.As(err, &over):
			return nil, fmt.Errorf("answer larger than 64 KiB")
		case errors.As(err, &ee):
			return nil, fmt.Errorf("exit status %d", ee.ExitCode())
		}
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil || dec.More() {
		return nil, errors.New("answer is not JSON")
	}
	// Anything but whitespace after the value (a stray byte Decoder.More does
	// not see) is not one JSON value either.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("answer is not JSON")
	}
	return raw, nil
}
