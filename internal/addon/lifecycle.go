//go:build unix

package addon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// ExportTimeout is the deadline of one __export call, whatever core.addon_timeout
// says (D-27): an export reads a whole add-on's state, which is not the same
// kind of work as a manifest handshake that runs at every shell start.
const ExportTimeout = 30 * time.Second

// resultGrace is how long ImportCall.Result waits for the result descriptor to
// reach its end once the add-on has returned. A background process that
// inherited the descriptor cannot hold the import longer than this.
const resultGrace = 200 * time.Millisecond

// PassthroughEnv are the ordinary (non MW_) variables the handshake, __init and
// lifecycle calls hand to an add-on when they are set: enough to find its way
// around (HOME, PATH, TMPDIR), to honour the user's locale and to resolve the
// XDG directories. Nothing else of the user's environment reaches those calls.
var PassthroughEnv = []string{
	"HOME", "PATH", "TMPDIR", "USER", "LOGNAME",
	"LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "LC_MESSAGES", "LC_COLLATE",
	"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
}

// lifecycleExtraEnv is what a lifecycle call may need beyond PassthroughEnv: the
// terminal capabilities for the interactive __import, the ssh settings a git
// clone inside an import needs to reach the user's remotes, and KUBERC, so the
// kube doctor checks the kuberc kubectl reads (D-29). KUBECONFIG stays out: a
// lifecycle call is about the configuration, not one terminal's cluster.
var lifecycleExtraEnv = []string{
	"TERM", "COLORTERM", "NO_COLOR", "SSH_AUTH_SOCK", "GIT_SSH_COMMAND", "GIT_SSH", "KUBERC",
}

// gitAllowProtocol limits the transports a git process started under a lifecycle
// call may use, so a hostile bundle cannot make an import clone through ext::.
const gitAllowProtocol = "file:git:http:https:ssh"

// LifecycleEnv is the explicit environment of every lifecycle child: the
// protocol contract (ContractEnv, in sorted key order), then each variable of
// PassthroughEnv and a few terminal and ssh names that getenv reports as set,
// then GIT_ALLOW_PROTOCOL. It never copies the rest of the environment, so
// MW_BUNDLE_PASSWORD, cloud credentials and every other secret of the user's
// shell cannot reach an add-on or a git process it starts (D-02, D-10).
func LifecycleEnv(name string, dirs paths.Dirs, corePath, coreVersion string, settings map[string]any, getenv func(string) string) []string {
	contract := ContractEnv(name, "", corePath, coreVersion, dirs, settings)
	keys := make([]string, 0, len(contract))
	for k := range contract {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys)+len(PassthroughEnv)+len(lifecycleExtraEnv)+1)
	for _, k := range keys {
		env = append(env, k+"="+contract[k])
	}
	for _, list := range [][]string{PassthroughEnv, lifecycleExtraEnv} {
		for _, k := range list {
			if v := getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	return append(env, "GIT_ALLOW_PROTOCOL="+gitAllowProtocol)
}

// HasLifecycle reports whether the manifest lists verb, one of the
// protocol.Lifecycle* values. A manifest without the list, and any value the
// core does not know, never matches: such an add-on is not sent the verb.
func HasLifecycle(m protocol.Manifest, verb string) bool {
	switch verb {
	case protocol.LifecycleExport, protocol.LifecycleImport, protocol.LifecycleDoctor:
		return slices.Contains(m.Lifecycle, verb)
	}
	return false
}

// callError shapes the failure of a hardened call so export, query and doctor
// report alike: output beyond the cap becomes "answer larger than <limit>", a
// non-zero exit "exit status N", and a timeout keeps its own "timed out after"
// text. The add-on's stderr is never part of it.
func callError(err error, limit string) error {
	var over *overflowError
	var ee *exec.ExitError
	switch {
	case errors.As(err, &over):
		return fmt.Errorf("answer larger than %s", limit)
	case errors.As(err, &ee):
		return fmt.Errorf("exit status %d", ee.ExitCode())
	}
	return err
}

// exportPathRE is the spelling of a payload file path: slash-separated
// components of letters, digits, dot, underscore and hyphen. The dot-only
// components are refused separately.
var exportPathRE = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

// RunExport asks the add-on at exe for its state: it runs `<exe> __export` under
// the hardened runner (own process group, group kill at timeout, stdout capped at
// protocol.ExportAnswerLimit, stderr discarded) with req on stdin, decodes
// exactly one JSON value and checks it against the limits of the contract. An
// answer that breaks a rule is an error naming the rule; it never repeats text
// the add-on sent. Callers pass ExportTimeout.
func RunExport(exe string, env []string, req protocol.ExportRequest, timeout time.Duration) (protocol.ExportResult, error) {
	var res protocol.ExportResult
	body, err := json.Marshal(req)
	if err != nil {
		return res, err
	}
	out, err := runHardenedIn(exe, []string{protocol.VerbExport}, env, body, timeout, protocol.ExportAnswerLimit)
	if err != nil {
		return res, callError(err, "32 MiB")
	}
	if err := decodeOne(out, &res); err != nil {
		return protocol.ExportResult{}, err
	}
	if err := checkExport(res); err != nil {
		return protocol.ExportResult{}, err
	}
	return res, nil
}

// decodeOne decodes exactly one JSON value from out into v. Unknown fields are
// ignored (forward compatibility); anything after the value is an error.
func decodeOne(out []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(out))
	if err := dec.Decode(v); err != nil {
		return errors.New("answer is not JSON of the expected shape")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("answer is not one JSON value")
	}
	return nil
}

func checkExport(res protocol.ExportResult) error {
	if len(res.Files) > protocol.ExportMaxFiles {
		return fmt.Errorf("answer has more than %d files", protocol.ExportMaxFiles)
	}
	seen := make(map[string]int, len(res.Files))
	total := 0
	for i, f := range res.Files {
		if !exportPathRE.MatchString(f.Path) {
			return fmt.Errorf("file %d: path is outside the allowed characters [A-Za-z0-9._-] and slashes", i+1)
		}
		for _, part := range strings.Split(f.Path, "/") {
			if part == "." || part == ".." {
				return fmt.Errorf("file %d: path has a . or .. component", i+1)
			}
		}
		if j, dup := seen[f.Path]; dup {
			return fmt.Errorf("file %d: path repeats file %d", i+1, j)
		}
		seen[f.Path] = i + 1
		if len(f.Data) > protocol.ExportMaxFileBytes {
			return fmt.Errorf("file %d: larger than %d MiB", i+1, protocol.ExportMaxFileBytes>>20)
		}
		total += len(f.Data)
		if total > protocol.ExportMaxTotalBytes {
			return fmt.Errorf("files together hold more than %d MiB", protocol.ExportMaxTotalBytes>>20)
		}
	}
	if v := res.View; v != nil {
		if len(v.Rows) > protocol.ViewMaxRows {
			return fmt.Errorf("view has more than %d rows", protocol.ViewMaxRows)
		}
		cols := len(v.Header)
		for _, r := range v.Rows {
			cols = max(cols, len(r))
		}
		if cols > protocol.ViewMaxColumns {
			return fmt.Errorf("view has more than %d columns", protocol.ViewMaxColumns)
		}
	}
	return nil
}

// importFDs are the descriptor numbers an __import child sees its request and
// result on: the first two entries of Cmd.ExtraFiles land on 3 and 4.
const (
	importRequestFD = "3"
	importResultFD  = "4"
)

// ImportCall is one prepared __import call. PrepareImport builds the command;
// the runner that starts it (a terminal-attached pass-through runner, Plan
// 03-03) calls AfterStart once Start has succeeded, and Result once the add-on
// has returned. Close releases every descriptor and is safe to call at any point
// and any number of times.
type ImportCall struct {
	// Cmd is the command to run. Its SysProcAttr is nil: the runner owns process
	// attributes (process group, terminal), exactly as it does for `run`.
	Cmd *exec.Cmd

	body                   []byte
	reqR, reqW, resR, resW *os.File

	mu    sync.Mutex
	got   []byte
	over  bool
	done  chan struct{}
	start bool
	once  sync.Once
}

// PrepareImport builds the pass-through call `<exe> __import`: env plus
// MW_REQUEST_FD=3 and MW_RESULT_FD=4, the request ready to be written to
// descriptor 3 and the result to be read from descriptor 4, and the core's own
// stdin, stdout and stderr (the user's terminal when there is one). It applies
// no timeout: the import is interactive. The request must fit
// protocol.ImportRequestLimit.
func PrepareImport(exe string, env []string, req protocol.ImportRequest) (*ImportCall, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if len(body) > protocol.ImportRequestLimit {
		return nil, fmt.Errorf("import request larger than %d MiB", protocol.ImportRequestLimit>>20)
	}
	c := &ImportCall{body: body, done: make(chan struct{})}
	if c.reqR, c.reqW, err = os.Pipe(); err != nil {
		return nil, err
	}
	if c.resR, c.resW, err = os.Pipe(); err != nil {
		c.Close()
		return nil, err
	}
	cmd := exec.Command(exe, protocol.VerbImport)
	cmd.Env = append(slices.Clone(env), protocol.EnvRequestFD+"="+importRequestFD, protocol.EnvResultFD+"="+importResultFD)
	cmd.ExtraFiles = []*os.File{c.reqR, c.resW}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	c.Cmd = cmd
	return c, nil
}

// AfterStart is called once Cmd has started. It closes the core's copies of the
// two ends the add-on now owns, then feeds the request to the add-on and collects
// its result in the background, so a request larger than a pipe buffer cannot
// deadlock the call. An add-on that exits without reading its request just ends
// the writer.
func (c *ImportCall) AfterStart() {
	c.mu.Lock()
	c.start = true
	c.mu.Unlock()
	_ = c.reqR.Close()
	_ = c.resW.Close()
	go func() {
		_, _ = c.reqW.Write(c.body)
		_ = c.reqW.Close()
	}()
	go func() {
		defer close(c.done)
		buf := make([]byte, 32<<10)
		for {
			n, err := c.resR.Read(buf)
			c.mu.Lock()
			// Keep reading past the cap but throw the excess away: an add-on blocked
			// on a full pipe would hang the user's terminal for nothing.
			if room := protocol.ImportResultLimit + 1 - len(c.got); n > 0 && room > 0 {
				c.got = append(c.got, buf[:min(n, room)]...)
			}
			if len(c.got) > protocol.ImportResultLimit {
				c.over = true
			}
			c.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
}

// Result decodes the add-on's answer after the add-on has returned. It waits at
// most 200 ms for the result descriptor to reach its end, so a descendant that
// still holds the descriptor cannot keep the import open, then releases every
// descriptor. What the add-on wrote before it returned is complete by then. An
// answer that is empty, larger than protocol.ImportResultLimit or not one JSON
// value is an error.
func (c *ImportCall) Result() (protocol.ImportResult, error) {
	var res protocol.ImportResult
	c.mu.Lock()
	started := c.start
	c.mu.Unlock()
	if !started {
		c.Close()
		return res, errors.New("import was not started")
	}
	select {
	case <-c.done:
	case <-time.After(resultGrace):
	}
	c.Close()
	c.mu.Lock()
	data, over := bytes.Clone(c.got), c.over
	c.mu.Unlock()
	switch {
	case over:
		return res, fmt.Errorf("import result larger than %d MiB", protocol.ImportResultLimit>>20)
	case len(bytes.TrimSpace(data)) == 0:
		return res, errors.New("the add-on returned no import result")
	}
	if err := decodeOne(data, &res); err != nil {
		return protocol.ImportResult{}, errors.New("import result is not JSON of the expected shape")
	}
	return res, nil
}

// Close releases every descriptor of the call. It is idempotent.
func (c *ImportCall) Close() {
	c.once.Do(func() {
		for _, f := range []*os.File{c.reqR, c.reqW, c.resR, c.resW} {
			if f != nil {
				_ = f.Close()
			}
		}
	})
}
