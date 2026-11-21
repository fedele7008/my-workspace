package addonsdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"my-workspace/pkg/protocol"
)

// Errors a Query call wraps, one per exit status of `my-workspace query`. Test
// with errors.Is.
var (
	// ErrQueryUsage: the capability name or the request was refused (exit 2),
	// including a query made from inside another query.
	ErrQueryUsage = errors.New("capability query refused")
	// ErrQueryFailed: the provider failed or answered badly (exit 69).
	ErrQueryFailed = errors.New("capability query failed")
	// ErrQueryConfig: the core's config.yaml is unusable (exit 78).
	ErrQueryConfig = errors.New("capability query: config unusable")
	// ErrQueryUnavailable: the provider is not enabled, not installed, or does
	// not provide the capability (exit 127).
	ErrQueryUnavailable = errors.New("capability provider unavailable")
)

// Query asks the add-on that provides capability (<provider>.<capability>) a
// question, always through the core: it runs `my-workspace query <capability>`
// with req marshalled as JSON on stdin and unmarshals the provider's JSON answer
// into resp. The core's own messages reach the user on stderr. An add-on never
// runs or reads another add-on directly.
func (c Context) Query(capability string, req, resp any) error {
	if c.Core == "" {
		return fmt.Errorf("%s is unset: run the add-on through my-workspace", protocol.EnvCore)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("query %s: encode request: %w", capability, err)
	}
	var out bytes.Buffer
	cmd := exec.Command(c.Core, "query", capability)
	cmd.Stdin = bytes.NewReader(body)
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return fmt.Errorf("query %s: %w", capability, err)
		}
		var kind error
		switch ee.ExitCode() {
		case protocol.QueryExitUsage:
			kind = ErrQueryUsage
		case protocol.QueryExitFailed:
			kind = ErrQueryFailed
		case protocol.QueryExitConfig:
			kind = ErrQueryConfig
		case protocol.QueryExitUnavailable:
			kind = ErrQueryUnavailable
		default:
			return fmt.Errorf("query %s: %w", capability, err)
		}
		return fmt.Errorf("query %s: %w", capability, kind)
	}
	if out.Len() > protocol.QueryLimit+1 {
		return fmt.Errorf("query %s: answer larger than 64 KiB: %w", capability, ErrQueryFailed)
	}
	if err := json.Unmarshal(out.Bytes(), resp); err != nil {
		return fmt.Errorf("query %s: decode answer: %w", capability, err)
	}
	return nil
}
