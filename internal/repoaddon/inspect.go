package repoaddon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Checkout is what git plumbing reports about one existing clone.
type Checkout struct {
	Path    string
	Remote  string // raw remote.origin.url, "" when there is no origin
	Ref     string // branch name, tag name or the first 12 digits of the commit
	RefType string // branch, tag or commit
}

// gitTimeout bounds each git call of Inspect (T-02-33).
var gitTimeout = 10 * time.Second

// commitDigits is how much of a detached commit's SHA is stored (A3).
const commitDigits = 12

// gitResult is the outcome of one git call that ran to completion.
type gitResult struct {
	out    string // stdout without the trailing newline
	code   int    // exit status
	stderr string // first line of git's stderr
}

// runGit runs `git -C dir args...` with stdin closed, no terminal prompt and the
// gitTimeout. It returns an error only when git could not run or timed out; a
// non-zero exit is reported in the result.
func runGit(dir string, args ...string) (gitResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	return runGitCtx(ctx, dir, args...)
}

// runGitCtx is runGit under a context of the caller's choosing: doctor gives each
// call its own short limit inside one overall deadline.
func runGitCtx(ctx context.Context, dir string, args ...string) (gitResult, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return gitResult{}, fmt.Errorf("git %s timed out", args[0])
	}
	res := gitResult{out: strings.TrimRight(stdout.String(), "\r\n")}
	res.stderr, _, _ = strings.Cut(strings.TrimSpace(stderr.String()), "\n")
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return gitResult{}, fmt.Errorf("run git: %w", err)
		}
		res.code = ee.ExitCode()
	}
	return res, nil
}

// failure is the error for a git call that failed in an unexpected way: git's
// own first stderr line when it has one.
func (r gitResult) failure(what string) error {
	if r.stderr != "" {
		return errors.New(r.stderr)
	}
	return fmt.Errorf("git %s failed (exit %d)", what, r.code)
}

// Inspect reads the remote, the checked-out ref and its type of the clone at dir.
//
// Only config, symbolic-ref, describe and rev-parse run. None of them reads the
// index or the working tree, so none can start repository-controlled code (a
// core.fsmonitor hook, a filter, a hook): a scanned clone came from anywhere
// (T-02-31). Output is never requested in git's short-name form: it would qualify a
// branch that shares its name with a tag as `heads/dup`; the refs/heads/ prefix
// is cut here instead.
func Inspect(dir string) (Checkout, error) {
	c := Checkout{Path: dir}

	// Exit 1 means the key is not set: a clone without an origin.
	res, err := runGit(dir, "config", "--get", "remote.origin.url")
	if err != nil {
		return c, err
	}
	switch res.code {
	case 0:
		c.Remote = res.out
	case 1:
	default:
		return c, res.failure("config")
	}

	// -q: a detached HEAD is exit 1 without a message.
	res, err = runGit(dir, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		return c, err
	}
	switch res.code {
	case 0:
		c.Ref = strings.TrimPrefix(res.out, "refs/heads/")
		c.RefType = "branch"
		return c, nil
	case 1:
	default:
		return c, res.failure("symbolic-ref")
	}

	res, err = runGit(dir, "describe", "--tags", "--exact-match", "HEAD")
	if err != nil {
		return c, err
	}
	if res.code == 0 && res.out != "" {
		c.Ref = res.out
		c.RefType = "tag"
		return c, nil
	}

	res, err = runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		return c, err
	}
	if res.code != 0 || res.out == "" {
		return c, res.failure("rev-parse")
	}
	c.Ref = res.out[:min(commitDigits, len(res.out))]
	c.RefType = "commit"
	return c, nil
}
