package rbtaddon

import (
	"errors"
	"io"
	"os"
	"regexp"
)

// childStdout is where a child's stdout is copied to (a test replaces it).
var childStdout io.Writer = os.Stdout

// errTodo marks an operation the next commit implements.
var errTodo = errors.New("not implemented")

// postedRE and urlRE read what rbt 0.6 prints after a successful post.
var (
	postedRE = regexp.MustCompile(`(?m)^Review request #([0-9]+) posted\.\r?$`)
	urlRE    = regexp.MustCompile(`(?m)^(https?://\S+?)/r/([0-9]+)/\r?$`)
)

// parsePosted reads the new review request from the tail of rbt's output.
func parsePosted(tail []byte) (id int, reviewURL, server string, ok bool) { return 0, "", "", false }

// runChild runs real rbt as a waited child.
func runChild(path string, argv, env []string, tee bool) (code int, tail []byte, err error) {
	return 0, nil, errTodo
}

// runHook is one thing that wants to run after a successful rbt call.
type runHook struct {
	Name  string
	Wants func(a *App, p Plan) bool
	After func(a *App, p Plan)
}

var runHooks []runHook

// registerRunHook adds a hook that runPlan consults.
func registerRunHook(h runHook) { runHooks = append(runHooks, h) }
