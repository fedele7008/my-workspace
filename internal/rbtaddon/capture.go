package rbtaddon

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// This file is how the wrapper runs real rbt when it has something to do after
// rbt is done: the call is a waited child instead of an exec. `post` is the one
// verb whose stdout is piped (to read the new review request id from, RBT-09);
// every other verb keeps rbt's stdout as its own and is waited for only when a
// registered run hook wants to run afterwards. Either way rbt's stdin and stderr
// stay the terminal, so its prompts work, and the status the wrapper returns is
// rbt's (SHELL-06).

// childStdout is where a child's stdout is copied to. It is os.Stdout; a test
// replaces it.
var childStdout io.Writer = os.Stdout

// tailKeep is how much of rbt's stdout is kept to read the posted request from.
const tailKeep = 64 * 1024

// pipeGrace is how long the reader of rbt's stdout may go on after rbt exited, for
// a process rbt left behind that still holds the pipe (an ssh master, say). What
// rbt wrote is already in the pipe and is read; the wait only ends a read that
// would otherwise never return.
const pipeGrace = 2 * time.Second

// postedRE and urlRE read what rbt 0.6 prints after a successful post (RESEARCH
// F8): `Review request #4567 posted.`, then the review's URL on a line of its own.
var (
	postedRE = regexp.MustCompile(`(?m)^Review request #([0-9]+) posted\.\r?$`)
	urlRE    = regexp.MustCompile(`(?m)^(https?://\S+?)/r/([0-9]+)/\r?$`)
)

// parsePosted reads the new review request from the tail of rbt's output: the id
// of the last posted line, the URL of that review, and the server, which is the
// URL's part before `/r/<id>/`. ok is false when there is no posted line, or no
// URL for the same id on a line of its own.
func parsePosted(tail []byte) (id int, reviewURL, server string, ok bool) {
	posted := postedRE.FindAllSubmatch(tail, -1)
	if len(posted) == 0 {
		return 0, "", "", false
	}
	idText := string(posted[len(posted)-1][1])
	n, err := strconv.Atoi(idText)
	if err != nil || n <= 0 {
		return 0, "", "", false
	}
	urls := urlRE.FindAllSubmatch(tail, -1)
	for i := len(urls) - 1; i >= 0; i-- {
		if string(urls[i][2]) != idText {
			continue
		}
		server = string(urls[i][1])
		return n, server + "/r/" + idText + "/", server, true
	}
	return 0, "", "", false
}

// envWith returns env with name set to value (a later entry wins in an exec
// environment, and a stale one is dropped so the list stays honest).
func envWith(env []string, name, value string) []string {
	prefix := name + "="
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return append(out, prefix+value)
}

// envValue is the value of name in env (the last entry wins), "" when unset.
func envValue(env []string, name string) string {
	prefix := name + "="
	v := ""
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			v = e[len(prefix):]
		}
	}
	return v
}

// exitStatus is the shell's view of a finished child: its exit code, or 128 plus
// the signal for a signal death.
func exitStatus(ps *os.ProcessState) int {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// runChild runs real rbt (path, with argv as its whole argument vector, argv[0]
// included) as a waited child and returns its status. stdin and stderr are the
// add-on's own (the terminal). Without tee the child's stdout is the add-on's;
// with tee it is a pipe copied to the add-on's stdout as it arrives, byte for
// byte, while the last 64 KiB are returned as tail. A write that fails never stops
// the reads, so rbt is never blocked on a stdout nobody reads (T-04-29).
//
// The child's environment adds MW_RBT_WRAP_ACTIVE=1 and, with tee, an unbuffered
// Python (so a prompt and each line reach the terminal when rbt prints it, not at
// exit) and a UTF-8 stream encoding when the user has none: with stdout a pipe,
// Python would otherwise pick the locale's encoding, which can fail on a title.
//
// While the child runs the add-on only has to outlive it: SIGINT and SIGQUIT come
// from the terminal to rbt as well, so the add-on catches them and goes on waiting
// (the same rule as core run), and SIGTERM and SIGHUP are forwarded to the child.
// err is not nil only when the child could not be started.
func runChild(path string, argv, env []string, tee bool) (code int, tail []byte, err error) {
	env = envWith(env, envWrapActive, "1")
	if tee {
		env = envWith(env, "PYTHONUNBUFFERED", "1")
		if envValue(env, "PYTHONIOENCODING") == "" {
			env = envWith(env, "PYTHONIOENCODING", "utf-8")
		}
	}
	cmd := exec.Command(path)
	if len(argv) > 0 {
		cmd.Args = argv
	}
	cmd.Env = env
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr

	var pr, pw *os.File
	if tee {
		if pr, pw, err = os.Pipe(); err != nil {
			return 0, nil, err
		}
		cmd.Stdout = pw
	} else {
		cmd.Stdout = childStdout
	}

	// Catch before the child exists: a signal that arrives first finds a handler.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	if err = cmd.Start(); err != nil {
		if tee {
			pr.Close()
			pw.Close()
		}
		return 0, nil, err
	}
	var readDone chan struct{}
	if tee {
		pw.Close() // the child holds the only write end now
		readDone = make(chan struct{})
		go func() {
			defer close(readDone)
			tail = copyTail(pr, childStdout)
		}()
	}

	exited := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-sigs:
				if sig == syscall.SIGTERM || sig == syscall.SIGHUP {
					_ = cmd.Process.Signal(sig)
				}
			case <-exited:
				return
			}
		}
	}()
	_ = cmd.Wait()
	close(exited)
	code = exitStatus(cmd.ProcessState)

	if tee {
		select {
		case <-readDone:
		case <-time.After(pipeGrace):
			pr.Close() // unblocks a read held by a process rbt left behind
			<-readDone
		}
		pr.Close()
	}
	return code, tail, nil
}

// copyTail copies r to w until the end of r and returns the last tailKeep bytes
// it read. A failed write stops the writes only: the reads go on, so the writer of
// r is never blocked.
func copyTail(r io.Reader, w io.Writer) []byte {
	var (
		tail    []byte
		buf     = make([]byte, 32*1024)
		writing = true
	)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if writing {
				if _, werr := w.Write(buf[:n]); werr != nil {
					writing = false
				}
			}
			tail = append(tail, buf[:n]...)
			if len(tail) > 2*tailKeep {
				tail = append([]byte(nil), tail[len(tail)-tailKeep:]...)
			}
		}
		if err != nil {
			break
		}
	}
	if len(tail) > tailKeep {
		tail = tail[len(tail)-tailKeep:]
	}
	return tail
}

// runHook is something that wants to run once real rbt has finished a call with
// status 0: Wants says whether it applies to this call (and so whether rbt runs as
// a waited child), After runs it. Plan 04-14's link offer is one.
type runHook struct {
	Name  string
	Wants func(a *App, p Plan) bool
	After func(a *App, p Plan)
}

var runHooks []runHook

// registerRunHook adds a hook that runPlan consults, in registration order. Each
// feature file registers its own from init().
func registerRunHook(h runHook) { runHooks = append(runHooks, h) }
