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

var (
	// ErrCancelled is returned by Pick when the user cancelled the picker.
	ErrCancelled = errors.New("pick cancelled")
	// ErrNoTTY is returned by Pick when there is no terminal to draw on; the core
	// has already listed the candidates on stderr.
	ErrNoTTY = errors.New("no terminal to pick on")
)

// Pick asks the core to draw a picker for req on the user's terminal and returns
// the id of the chosen item. The request goes to `$MW_CORE pick` on a stdin pipe
// and the answer comes back on a stdout pipe: the picker is drawn by the core on
// /dev/tty, so it works even when this process's own stdout is captured. The
// core's stderr is passed through, which is where it lists the candidates when
// there is no terminal (ErrNoTTY).
func (c Context) Pick(req protocol.PickRequest) (string, error) {
	if c.Core == "" {
		return "", fmt.Errorf("no core path (%s unset): run the add-on through my-workspace", protocol.EnvCore)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	cmd := exec.Command(c.Core, "pick")
	cmd.Stdin = bytes.NewReader(body)
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return "", fmt.Errorf("run %s pick: %w", c.Core, err)
		}
		switch code := ee.ExitCode(); code {
		case protocol.PickExitCancelled:
			return "", ErrCancelled
		case protocol.PickExitNoTTY:
			return "", ErrNoTTY
		default:
			return "", fmt.Errorf("pick failed (exit %d)", code)
		}
	}
	var res protocol.PickResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return "", fmt.Errorf("pick: unreadable answer: %w", err)
	}
	return res.ID, nil
}
