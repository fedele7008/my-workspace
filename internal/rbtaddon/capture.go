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
// verb whose stdout is read (to find the new review request id, RBT-09); every
// other verb keeps rbt's stdout as its own and is waited for only when a
// registered run hook wants to run afterwards. Either way rbt's stdin stays the
// terminal, so its prompts work, and the status the wrapper returns is rbt's
// (SHELL-06).
//
// How rbt's stdout is read matters for what the user sees. RBTools 0.6 prints its
// login message (`==> HTTP Authentication Required`) on stdout and its
// `Username:` prompt on stderr. A pipe for stdout that this file copies to the
// terminal, next to a stderr that is the terminal itself, is two channels, and the
// prompt overtakes the message (F-01, D-29). So when the add-on's stdout is a
// terminal, rbt's stdout is a pseudo-terminal this file reads and copies on, and
// rbt's stderr joins that same pseudo-terminal when the add-on's stderr is the
// very same terminal: both streams then travel one channel in rbt's own order, and
// every byte still reaches the terminal it would have reached without the add-on.
// When stdout is not a terminal (a pipe, a file) or no pseudo-terminal can be
// opened, rbt's stdout is a pipe, and a stderr that goes somewhere else stays
// where the user sent it.

// childStdout is where a child's stdout is copied to. It is os.Stdout; a test
// replaces it.
var childStdout io.Writer = os.Stdout

// rbtPTY is the pseudo-terminal rbt writes to in place of a pipe: master is the
// add-on's end (the output is read from it), slave is rbt's end. withStderr says
// that rbt's stderr is the slave too, and resize copies the user's window size
// onto it again (called on SIGWINCH).
type rbtPTY struct {
	master     *os.File
	slave      *os.File
	withStderr bool
	resize     func()
}

// openRbtPTY opens the pseudo-terminal for a post whose output goes to stdout and
// whose error output goes to stderr. It returns an error, and the caller uses a
// pipe, when stdout is not a terminal or no pseudo-terminal can be opened. It is
// nil until capture_pty_linux.go installs it from init(): the tool supports Linux
// only, and other builds exist so that host tests compile, and they keep the pipe
// (the same seam pattern as formrun.HoldSuspendKey).
var openRbtPTY func(stdout, stderr io.Writer) (*rbtPTY, error)

// tailKeep is how much of rbt's stdout is kept to read the posted request from.
const tailKeep = 64 * 1024

// pipeGrace is how long the reader of rbt's stdout may go on after rbt exited, for
// a process rbt left behind that still holds the pipe or the pseudo-terminal (an
// ssh master, say). What rbt wrote is already there and is read; the wait only
// ends a read that would otherwise never return.
const pipeGrace = 2 * time.Second

// postedRE and urlRE read what rbt 0.6 prints after a successful post (RESEARCH
// F8): `Review request #4567 posted.`, then the review's URL on a line of its own.
// The posted line may follow a prompt on its line (`Username: `): when rbt's
// stderr shares the pseudo-terminal, the stream holds the prompt but not the
// newline the user's own typing and echo supplied.
var (
	postedRE = regexp.MustCompile(`(?m)^(?:[^\r\n]*: )?Review request #([0-9]+) posted\.\r?$`)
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
// with tee it is copied to the add-on's stdout as it arrives, byte for byte, while
// the last 64 KiB are returned as tail. A write that fails never stops the reads,
// so rbt is never blocked on a stdout nobody reads (T-04-29).
//
// With tee the channel is a pseudo-terminal when the add-on's stdout is a
// terminal (see the top of this file for why: rbt's login message and its prompt
// must keep rbt's own order). rbt's stderr joins it only when the add-on's stderr
// is the same terminal; otherwise stderr stays the add-on's own. rbt is started
// as an ordinary child, in the shell job's session with the user's terminal as its
// controlling terminal and its stdin, so Ctrl-C and the password prompt reach it
// directly and nothing is forwarded or changed on the user's terminal. The pty's
// line discipline stays the kernel default, so each newline in the tail is
// CR LF, which parsePosted accepts. Without a terminal, or when no
// pseudo-terminal opens, rbt's stdout is a pipe.
//
// The child's environment adds MW_RBT_WRAP_ACTIVE=1 and, with tee, an unbuffered
// Python (so a prompt and each line reach the terminal when rbt prints it, not at
// exit) and a UTF-8 stream encoding when the user has none: with stdout not a
// terminal, Python would otherwise pick the locale's encoding, which can fail on a
// title. The same environment is given in both modes.
//
// While the child runs the add-on only has to outlive it: SIGINT and SIGQUIT come
// from the terminal to rbt as well, so the add-on catches them and goes on waiting
// (the same rule as core run), and SIGTERM and SIGHUP are forwarded to the child.
// SIGPIPE is caught too, so a stdout that nobody reads cannot kill the add-on mid-call.
// In pty mode SIGWINCH makes the pseudo-terminal take the user's new window size.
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

	// reader is the read end of the channel rbt's stdout travels, and closeWrite
	// closes the parent's copy of rbt's end once rbt holds it.
	var reader *os.File
	var closeWrite func()
	var rp *rbtPTY
	if tee {
		if openRbtPTY != nil {
			if p, perr := openRbtPTY(childStdout, os.Stderr); perr == nil {
				rp = p
			}
		}
		if rp != nil {
			reader, closeWrite = rp.master, func() { rp.slave.Close() }
			cmd.Stdout = rp.slave
			if rp.withStderr {
				cmd.Stderr = rp.slave
			}
		} else {
			pr, pw, perr := os.Pipe()
			if perr != nil {
				return 0, nil, perr
			}
			reader, closeWrite = pr, func() { pw.Close() }
			cmd.Stdout = pw
		}
	} else {
		cmd.Stdout = childStdout
	}

	// Catch before the child exists: a signal that arrives first finds a handler.
	sigs := make(chan os.Signal, 4)
	notify := []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}
	if rp != nil && rp.resize != nil {
		notify = append(notify, syscall.SIGWINCH) // the user's window changed: so does rbt's
	}
	signal.Notify(sigs, notify...)
	defer signal.Stop(sigs)

	// A write to a broken pipe on fd 1 or 2 kills a Go program with SIGPIPE unless it has asked
	// for the signal. With the signal caught, copyTail's write just fails with EPIPE, so
	// `rbt post | head -0` cannot take the add-on down before rbt has finished and its status
	// is returned. The channel is never read: Notify is only here to disarm the default
	// action. (Notify, not Ignore: a caught signal goes back to the default in the child, so
	// rbt itself still dies of SIGPIPE the way it would without the add-on.)
	pipeSigs := make(chan os.Signal, 1)
	signal.Notify(pipeSigs, syscall.SIGPIPE)
	defer signal.Stop(pipeSigs)

	if err = cmd.Start(); err != nil {
		if tee {
			reader.Close()
			closeWrite()
		}
		return 0, nil, err
	}
	var readDone chan struct{}
	if tee {
		closeWrite() // the child holds the only write end now
		readDone = make(chan struct{})
		go func() {
			defer close(readDone)
			tail = copyTail(reader, childStdout)
		}()
	}

	exited := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-sigs:
				switch sig {
				case syscall.SIGTERM, syscall.SIGHUP:
					_ = cmd.Process.Signal(sig)
				case syscall.SIGWINCH:
					rp.resize() // only subscribed to in pty mode, so rp is set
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
			reader.Close() // unblocks a read held by a process rbt left behind
			<-readDone
		}
		reader.Close()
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
