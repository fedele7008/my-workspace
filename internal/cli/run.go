package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/directive"
	"my-workspace/internal/initgen"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// Exit codes of `run` (assumption A13). The add-on's own non-zero code always
// wins over these.
const (
	exitRejected   = 65  // directives rejected (add-on exited 0)
	exitWriteFail  = 70  // the directive file could not be written
	exitBadConfig  = 78  // config.yaml unusable
	exitNotEnabled = 127 // add-on not enabled in config.yaml, or not found
)

// exitError carries a specific process exit code through cobra to Run.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

// runConfig loads the config for `run`, with the D-13 last-good fallback. When
// config.yaml is broken (*config.BrokenError, never a missing file) and
// MW_SHELL names a shell whose last-good snapshot is usable, run takes the
// config from that same snapshot init replayed, so the replayed functions keep
// working and run enables exactly the add-ons that snapshot enabled. In every
// other case the error is returned and the caller exits 78 without resolving or
// executing anything.
//
// Of the load warnings only those about an add-on's settings are printed (key
// path and line, never a value): the settings are what the add-on is about to
// receive, so a converted key or a dropped map must be visible on the call that
// uses it. Every other warning is init's to show.
func runConfig(stderr io.Writer, dirs paths.Dirs) (config.Config, error) {
	cfg, warns, err := config.Load(dirs.Config)
	var broken *config.BrokenError
	if err == nil || !errors.As(err, &broken) {
		if err == nil {
			diag.Write(stderr, settingsWarnings(warns))
		}
		return cfg, err
	}
	sh, perr := dialect.Parse(os.Getenv(protocol.EnvShell))
	if perr != nil {
		return cfg, err
	}
	lg, path, rerr := initgen.ReadLastGood(dirs.Cache, sh)
	if rerr != nil {
		return cfg, err
	}
	w := diag.Warning{Source: broken.File, Line: broken.Line, Msg: broken.Msg + "; using last good config from " + path}
	diag.Write(stderr, []diag.Warning{w})
	return lg.Config, nil
}

// settingsWarnings keeps the warnings whose path is an add-on's settings key.
func settingsWarnings(ws []diag.Warning) []diag.Warning {
	var out []diag.Warning
	for _, w := range ws {
		if strings.HasPrefix(w.Path, "addons.") && strings.HasSuffix(w.Path, ".settings") {
			out = append(out, w)
		}
	}
	return out
}

// newRunCmd is the hidden dispatcher the generated shell functions call.
//
// `run` is the interactive pass-through, a recorded ADDON-04 exemption: the
// user's terminal is attached and the user is present, so the add-on gets the
// terminal's stdin, stdout and stderr and deliberately NO timeout, and Ctrl-C
// reaches it. The only data path from the add-on into the core is the
// MW_DIRECTIVES file, which is parsed as data and size- and line-capped (Plan
// 01-06); the add-on's terminal output is never read by the core. Protocol
// calls (__manifest, __init) are the ones that carry a timeout and an output cap.
func newRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "run <addon> <cmd-id> -- [args...]",
		Short:              "Run an enabled add-on command (called by the generated shell functions)",
		Hidden:             true,
		DisableFlagParsing: false,
		Args:               cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			code := runAddon(cmd.ErrOrStderr(), args[0], args[1], args[2:])
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
}

func runAddon(stderr io.Writer, name, cmdID string, rest []string) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, "my-workspace: "+format+"\n", a...)
		return code
	}
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return fail(exitBadConfig, "%v", err)
	}
	cfg, err := runConfig(stderr, dirs)
	if err != nil {
		return fail(exitBadConfig, "%v", err)
	}
	if !cfg.Addons[name].Enabled {
		return fail(exitNotEnabled, "add-on %s is not enabled in config.yaml", name)
	}
	exe, err := addon.Resolve(name, dirs, os.Getenv("PATH"))
	if err != nil {
		return fail(exitNotEnabled, "add-on %s: %v", name, err)
	}
	core, err := os.Executable()
	if err != nil {
		return fail(1, "locate core binary: %v", err)
	}

	shellFile := os.Getenv(protocol.EnvDirectiveFile)
	tmpDir := os.TempDir()
	if shellFile != "" {
		tmpDir = filepath.Dir(shellFile)
	}
	df, err := os.CreateTemp(tmpDir, "mw.addon.*")
	if err != nil {
		return fail(exitWriteFail, "create directive channel: %v", err)
	}
	defer os.Remove(df.Name())
	_ = df.Close()

	child := exec.Command(exe, append([]string{protocol.VerbRun, cmdID, "--"}, rest...)...)
	// The same MW_* contract the handshake and __init carry (addon.ContractEnv),
	// plus the two that only a run has. run also passes the user's whole
	// environment, minus the shell-facing directive file.
	contract := addon.ContractEnv(name, os.Getenv(protocol.EnvShell), core, Version, dirs, cfg.Addons[name].Settings)
	contract[protocol.EnvCommandID] = cmdID
	contract[protocol.EnvDirectives] = df.Name()
	child.Env = childEnv(os.Environ(), contract)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Core must never end before its add-on: the shell function takes the
	// terminal back as soon as core returns, and the add-on may still be
	// restoring it (a line-mode repo form has the suspend character off).
	// Ctrl-C (SIGINT) and Ctrl-\ (SIGQUIT) come from the terminal to the whole
	// foreground process group, so the add-on already has them; core catches its
	// own copy so it survives to finalize, and passing them on would deliver them
	// twice. A SIGTERM may have been sent to core alone, so core passes it on and
	// keeps waiting, the way repo clone does for git (internal/repoaddon/clone.go);
	// a SIGTERM sent to the whole job therefore reaches the add-on twice, which is
	// harmless for a request to end. SIGHUP is caught for the same reason: on a
	// hangup the kernel sends it to the whole foreground group, and a SIGHUP sent
	// to core alone must still reach the add-on. Core outlives any of the four
	// only as long as the add-on does, and never longer than addonKillGrace: the
	// first one starts that bound, after which core kills the add-on and reports
	// 128 plus the first signal's number. A SIGINT or SIGQUIT sent to core alone
	// (kill -INT, a supervisor's stop button) cannot be told from the terminal's
	// copy, since core and the add-on share a process group, so it is not passed
	// on; the add-on is then ended by the kill at the bound (status 130 or 131)
	// rather than by the signal. The ignored disposition is never used: it
	// survives exec and the add-on would inherit it.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, catchSignals(signal.Ignored)...)
	// The controlling terminal's settings as the shell left them. An add-on that
	// ends by a signal (core's own SIGKILL at the grace included) cannot restore
	// the terminal itself, so core does it; a normal exit is left as it is.
	term := snapshotTerminal()
	defer term.close()
	if err := child.Start(); err != nil {
		signal.Stop(sigs)
		return fail(1, "run add-on %s: %v", name, err)
	}
	childCode, signaled, err := waitAddon(child, sigs)
	signal.Stop(sigs)
	if signaled {
		term.restore()
	}
	if err != nil {
		return fail(1, "run add-on %s: %v", name, err)
	}

	if shellFile == "" {
		// Outside the shell function there is nowhere to apply directives:
		// say so instead of dropping them silently.
		if n := countDirectives(df.Name()); n > 0 {
			fmt.Fprintf(stderr, "my-workspace: %d directive(s) not applied (run through the shell function)\n", n)
		}
		return childCode
	}
	sh, err := dialect.Parse(os.Getenv(protocol.EnvShell))
	if err != nil {
		return fail(orCode(childCode, exitRejected), "%v", err)
	}
	if _, err := directive.Finalize(df.Name(), shellFile, sh, name); err != nil {
		fmt.Fprintf(stderr, "my-workspace: %v\n", err)
		switch {
		case childCode != 0:
			return childCode
		case errors.Is(err, directive.ErrRejected):
			return exitRejected
		default:
			return exitWriteFail
		}
	}
	return childCode
}

// catchSignals returns the signals core run catches while its add-on runs:
// SIGINT, SIGQUIT, SIGTERM and SIGHUP, in that order, minus every signal for
// which ignored reports true. A signal the run was started with ignored stays
// ignored for the add-on: Go keeps an inherited SIG_IGN for SIGHUP and SIGINT
// and signal.Ignored reports it, but Notify for such a signal installs a
// handler, and exec resets a caught signal to its default action, so the
// add-on of a run under nohup (or of a background job of a non-interactive
// shell, which ignores SIGINT) would lose the ignore and die of the very
// signal the user asked it to survive.
func catchSignals(ignored func(os.Signal) bool) []os.Signal {
	var out []os.Signal
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP} {
		if !ignored(s) {
			out = append(out, s)
		}
	}
	return out
}

// addonKillGrace is how long core run waits, after the first SIGTERM, SIGHUP,
// SIGINT or SIGQUIT, for its add-on to finish before it sends SIGKILL. It is long enough
// for an add-on to restore the terminal and short enough that an add-on that
// ignores the request cannot hold the shell. A variable so the package tests can
// shorten it.
var addonKillGrace = 10 * time.Second

// waitAddon waits for the started add-on and returns its exit status: 128+signo
// for a death by signal. SIGTERM and SIGHUP are passed on to the add-on and the
// wait goes on; SIGINT and SIGQUIT are not passed on (the terminal already
// delivered them to the add-on). The first of the four starts a timer of
// addonKillGrace, so an add-on that ignores or hangs on its signal cannot hold
// the shell; a later one never restarts or extends it. When the timer fires the
// add-on is sent SIGKILL and core reports 128 plus the first signal's number. The
// second result is true when the add-on ended by a signal (core's SIGKILL
// included): it could not clean up after itself. A wait error that is not an
// exit status is returned with status 0.
func waitAddon(child *exec.Cmd, sigs <-chan os.Signal) (int, bool, error) {
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	var (
		waitErr error
		first   syscall.Signal // the first signal received; 0 until then
		timer   *time.Timer
		killC   <-chan time.Time // nil (never ready) until the first signal arrives
		killed  bool             // core sent SIGKILL
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case s := <-sigs:
			if s == syscall.SIGTERM || s == syscall.SIGHUP {
				_ = child.Process.Signal(s) // the add-on may already be gone
			}
			if first == 0 {
				first = s.(syscall.Signal)
				timer = time.NewTimer(addonKillGrace)
				killC = timer.C
			}
		case <-killC:
			// The add-on's pid only: runAddon starts it without Setpgid, in the
			// shell job's process group together with core, because it must stay
			// in the terminal's foreground group (a group of its own would be a
			// background group, stopped by SIGTTIN or SIGTTOU when it uses the
			// terminal). -pid would therefore name core's own job, and the group
			// kill of internal/addon/runner.go, which works there because protocol
			// calls start the add-on with Setpgid, does not carry over.
			// Descendants of the add-on are not killed by core: they stay in the
			// job's group, where the terminal's signals still reach them, and
			// core's Wait does not wait for them because the add-on's stdio are
			// core's *os.File values (no copying goroutines).
			_ = child.Process.Kill() // the add-on may have exited in the meantime
			killed = true
			killC = nil
		}
	}
	if waitErr == nil {
		return 0, false, nil
	}
	signaled := false
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			signaled = true
			if killed && ws.Signal() == syscall.SIGKILL {
				return 128 + int(first), true, nil
			}
		}
	}
	if code := exitCodeOf(waitErr); code != 0 {
		return code, signaled, nil
	}
	return 0, false, waitErr
}

func orCode(child, fallback int) int {
	if child != 0 {
		return child
	}
	return fallback
}

// countDirectives counts the non-blank lines the add-on wrote. It does not
// validate: the directives are not applied either way.
func countDirectives(file string) int {
	data, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// childEnv is the parent environment minus the shell-facing directive file
// (the add-on must never see it) and minus every key set explicitly, plus set.
func childEnv(parent []string, set map[string]string) []string {
	out := make([]string, 0, len(parent)+len(set))
	for _, kv := range parent {
		k := kv
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				k = kv[:i]
				break
			}
		}
		if _, ok := set[k]; ok || k == protocol.EnvDirectiveFile {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range set {
		out = append(out, k+"="+v)
	}
	return out
}

// exitCodeOf maps a child failure to its exit status, or 128+signal when the
// child was killed by a signal. It returns 0 when err is not an exit status.
func exitCodeOf(err error) int {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return 0
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ee.ExitCode()
}
