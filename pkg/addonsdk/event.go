package addonsdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"my-workspace/pkg/protocol"
)

// Notify tells every other add-on that listed event in its manifest's Events,
// always through the core: it runs `my-workspace notify <event>` with data
// marshalled as one JSON object on stdin. The event name is <this add-on>.<word>.
// The core prints a failing or warning listener's line on stderr itself and
// exits 0 whatever the listeners did, so an error here means the core could not
// be asked at all (no core, the call was refused, for instance from inside an
// event handler). It is a hint, delivered at most once: the caller keeps its own
// state correct and treats an error as a warning, never as a reason to fail.
func (c Context) Notify(event string, data any) error {
	if c.Core == "" {
		return fmt.Errorf("%s is unset: run the add-on through my-workspace", protocol.EnvCore)
	}
	body, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("notify %s: encode data: %w", event, err)
	}
	cmd := exec.Command(c.Core, "notify", event)
	cmd.Stdin = bytes.NewReader(body)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("notify %s: the core refused it (exit status %d)", event, ee.ExitCode())
		}
		return fmt.Errorf("notify %s: %w", event, err)
	}
	return nil
}

// runEvent serves `__event <event>`: one EventRequest on stdin, at most
// protocol.EventRequestLimit bytes (a larger or malformed request exits 2), and
// the handler's outcome printed as one JSON line: {"ok":true,"warnings":[...]}
// or, for a handler error, {"ok":false,"message":"..."}. Both exit 0, because the
// handler ran; only an answer that cannot be encoded exits 1.
func runEvent(args []string, m protocol.Manifest, handle func(ctx Context, event string, data json.RawMessage) ([]string, error), stdin io.Reader) int {
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, "%s: __event needs one event\n", m.Name)
		return 2
	}
	event := args[0]
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, protocol.EventRequestLimit+1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __event %s: read request: %v\n", m.Name, event, err)
		return 1
	}
	if len(raw) > protocol.EventRequestLimit {
		fmt.Fprintf(os.Stderr, "%s: __event %s: request larger than 4 KiB\n", m.Name, event)
		return 2
	}
	var req protocol.EventRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fmt.Fprintf(os.Stderr, "%s: __event %s: request is not JSON of the expected shape\n", m.Name, event)
		return 2
	}
	warnings, herr := handle(FromEnv().withManifest(m), event, req.Data)
	ans := protocol.EventAnswer{OK: herr == nil, Warnings: warnings}
	if herr != nil {
		ans.Message = herr.Error()
	}
	out, err := json.Marshal(ans)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __event %s: %v\n", m.Name, event, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}
