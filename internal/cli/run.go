package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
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
	var wrap string
	var failClosed bool
	cmd := &cobra.Command{
		Use:                "run [--wrap <cmd> [--fail-closed]] <addon> <cmd-id> -- [args...]",
		Short:              "Run an enabled add-on command (called by the generated shell functions)",
		Hidden:             true,
		DisableFlagParsing: false,
		Args:               cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("wrap") && !wrapCommandRule.MatchString(wrap) {
				return usageErrorf("--wrap %q: the wrapped command must match %s", wrap, wrapCommandRule)
			}
			if failClosed && !cmd.Flags().Changed("wrap") {
				return usageErrorf("--fail-closed is only valid with --wrap")
			}
			code := runAddonWrap(cmd.ErrOrStderr(), args[0], args[1], wrap, failClosed, args[2:])
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
	// --wrap is an internal interface between the generated wrapper functions and
	// the core (both regenerate on every shell start), so it is hidden and not a
	// protocol change. It names the real command the add-on wraps.
	cmd.Flags().StringVar(&wrap, "wrap", "", "the command the add-on command wraps (set by generated wrapper functions)")
	_ = cmd.Flags().MarkHidden("wrap")
	// --fail-closed is baked into the generated wrapper of a manifest wrap that
	// declares fail_closed (WRAP-04): the decision must travel in the function,
	// because the manifest cannot be read when the add-on is the thing missing.
	cmd.Flags().BoolVar(&failClosed, "fail-closed", false, "refuse instead of running the wrapped command when the add-on cannot run (set by generated wrapper functions)")
	_ = cmd.Flags().MarkHidden("fail-closed")
	return cmd
}

// wrapCommandRule is the charset of a wrapped command's name, the one the
// manifest check applies to a wrap.
var wrapCommandRule = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// execWrapped replaces the process with the real command of a wrap fallback. It is
// syscall.Exec, a variable only so the tests can see what would have been exec'd.
var execWrapped = syscall.Exec

// runAddon runs command cmdID of add-on name. wrap is the real command the call
// wraps ("" for a plain add-on function). With wrap set, every way the call can
// fail before the add-on starts ends in the real command, run with the original
// arguments (D-29, WRAP-03): the user typed rbt, not "rbt through my-workspace",
// so a broken add-on, config or temp directory must never cost them the command.
// Once the add-on has started, its own status is the answer and is never a reason
// to fall back, because the real command may then have run already.
func runAddon(stderr io.Writer, name, cmdID, wrap string, rest []string) int {
	return runAddonWrap(stderr, name, cmdID, wrap, false, rest)
}

// runAddonWrap is runAddon with the wrap's failure policy. failClosed (only
// meaningful with wrap set, WRAP-04) turns every pre-start fallback into a
// refusal: the failure's own exit code, two stderr lines, and the real command
// never run. A wrap that guards something must not run unguarded because the
// guard could not start.
func runAddonWrap(stderr io.Writer, name, cmdID, wrap string, failClosed bool, rest []string) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, "my-workspace: "+format+"\n", a...)
		return code
	}
	// bail reports a failure before the add-on started: without a wrap it is the
	// failure's own exit code, with one it is the fallback, or the refusal when the
	// wrap fails closed. addonName is the add-on the reason is about ("" when the
	// reason is not about one).
	bail := func(code int, addonName, reason, format string, a ...any) int {
		if wrap != "" && failClosed {
			return wrapRefuse(stderr, code, wrap, addonName, reason)
		}
		if wrap != "" {
			return wrapFallback(stderr, wrap, addonName, reason, rest)
		}
		return fail(code, format, a...)
	}
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return bail(exitBadConfig, "", "my-workspace directories unusable", "%v", err)
	}
	cfg, err := runConfig(stderr, dirs)
	if err != nil {
		return bail(exitBadConfig, "", "config.yaml unusable", "%v", err)
	}
	if !cfg.Addons[name].Enabled {
		return bail(exitNotEnabled, name, "is not enabled", "add-on %s is not enabled in config.yaml", name)
	}
	exe, err := addon.Resolve(name, dirs, os.Getenv("PATH"))
	if err != nil {
		return bail(exitNotEnabled, name, "not found", "add-on %s: %v", name, err)
	}
	core, err := os.Executable()
	if err != nil {
		return bail(1, "", "core binary not locatable", "locate core binary: %v", err)
	}

	shellFile := os.Getenv(protocol.EnvDirectiveFile)
	tmpDir := os.TempDir()
	if shellFile != "" {
		tmpDir = filepath.Dir(shellFile)
	}
	df, err := os.CreateTemp(tmpDir, "mw.addon.*")
	if err != nil {
		return bail(exitWriteFail, "", "directive channel unavailable", "create directive channel: %v", err)
	}
	// A fallback replaces the process, so the deferred remove would never run: the
	// start-failure path below removes the file itself first.
	defer os.Remove(df.Name())
	_ = df.Close()

	child := exec.Command(exe, append([]string{protocol.VerbRun, cmdID, "--"}, rest...)...)
	// The same MW_* contract the handshake and __init carry (addon.ContractEnv),
	// plus the two that only a run has. run also passes the user's whole
	// environment, minus the shell-facing directive file.
	contract := addon.ContractEnv(name, os.Getenv(protocol.EnvShell), core, Version, dirs, cfg.Addons[name].Settings)
	contract[protocol.EnvCommandID] = cmdID
	contract[protocol.EnvDirectives] = df.Name()
	if names, ok := commandNames(cfg, name, exe, core, dirs); ok {
		contract[protocol.EnvCommandNames] = names
	}
	// The symbols the user chose (ui.symbols and the locale), so add-on messages
	// look like the core's (D-24). A snapshot decoded from an older last-good
	// file has no ui section: WithDefaults fills it.
	contract[protocol.EnvUI] = addon.UIEnv(config.ResolveSymbols(cfg.UI.WithDefaults().Symbols, os.Getenv))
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
	started := false
	childCode, err := runPassthrough(child, func() { started = true }, false)
	if err != nil {
		if !started && wrap != "" {
			_ = os.Remove(df.Name())
			if failClosed {
				return wrapRefuse(stderr, 1, wrap, name, "could not start")
			}
			return wrapFallback(stderr, wrap, name, "could not start", rest)
		}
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

// wrapFallback runs the real command a wrap stands for, in place of the add-on
// that could not run: one stderr line naming the reason, then the real command
// found by exec.LookPath (files on PATH only, never a shell function and never a
// relative PATH entry, which LookPath refuses) replaces this process with the
// original arguments and the environment minus the directive file. name is the
// add-on the reason is about; with it the line reads "add-on <name> <reason>",
// without it the reason stands alone. It is called before any directive file is
// left behind, so nothing remains. It returns only when the real command cannot
// be run: 127 when it is not on PATH, 126 when the exec itself failed.
func wrapFallback(stderr io.Writer, wrap, name, reason string, args []string) int {
	if name != "" {
		reason = "add-on " + name + " " + reason
	}
	path, err := exec.LookPath(wrap)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: %s: %s not found on PATH\n", wrap, wrap)
		return exitNotEnabled
	}
	fmt.Fprintf(stderr, "my-workspace: %s: %s; running the original %s\n", wrap, reason, wrap)
	if err := execWrapped(path, append([]string{wrap}, args...), childEnv(os.Environ(), nil)); err != nil {
		fmt.Fprintf(stderr, "my-workspace: %s: cannot run the original %s: %v\n", wrap, wrap, err)
		return 126
	}
	return 0
}

// wrapRefuse is wrapFallback for a wrap that fails closed (WRAP-04): it says why
// and that the wrapped command is refused, points at doctor, and returns code,
// the failure's own exit code. The real command is never run. name is the add-on
// the reason is about, as for wrapFallback. The refusal is one line when it fits
// in 80 columns and is split in two otherwise.
func wrapRefuse(stderr io.Writer, code int, wrap, name, reason string) int {
	if name != "" {
		reason = "add-on " + name + " " + reason
	}
	line := fmt.Sprintf("my-workspace: %s: %s; refusing to run %s", wrap, reason, wrap)
	if len(line) > 80 {
		line = fmt.Sprintf("my-workspace: %s: %s\nmy-workspace: refusing to run %s", wrap, reason, wrap)
	}
	fmt.Fprintf(stderr, "%s\nmy-workspace: %s fails closed; see: my-workspace doctor\n", line, wrap)
	return code
}

// commandNames resolves the names of the add-on's own commands as init defines
// them in the invoking shell and renders them for MW_COMMAND_NAMES. It reads the
// manifest through the stat-keyed cache, so after the first call nothing is
// executed. A manifest it cannot read yields false and no variable: a run never
// fails because of names, the add-on then falls back to its own defaults.
func commandNames(cfg config.Config, name, exe, core string, dirs paths.Dirs) (string, bool) {
	sh, err := dialect.Parse(os.Getenv(protocol.EnvShell))
	if err != nil {
		sh = dialect.Bash
	}
	o := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}
	env := initgen.HandshakeEnv(name, dirs, o, cfg.Addons[name].Settings)
	m, err := addon.LoadManifest(name, exe, dirs, env, cfg.Core.Timeout())
	if err != nil {
		return "", false
	}
	return addon.NamesEnv(initgen.ResolvedNames(cfg, name, m, sh)), true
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

// leftoverGrace is how long what a signal-killed add-on left behind (the picker it
// started above all) gets after SIGTERM to clean up, the terminal modes it
// switched on included, before core sends SIGKILL. A variable so the package
// tests can shorten it.
var leftoverGrace = 1 * time.Second

// leftoverKillTimeout is how long core then waits for the SIGKILLed leftovers to
// be reaped; past it core returns anyway, so the shell is held at most
// leftoverGrace + leftoverKillTimeout.
var leftoverKillTimeout = 1 * time.Second

// waitAddon is waitPassthrough in shared-group mode, as `run` uses it.
func waitAddon(child *exec.Cmd, sigs <-chan os.Signal) (int, bool, error) {
	return waitPassthrough(child, sigs, false)
}

// waitPassthrough waits for the started add-on and returns its exit status:
// 128+signo for a death by signal. In shared-group mode (ownGroup false, `run`)
// SIGTERM and SIGHUP are passed on to the add-on's pid and the wait goes on;
// SIGINT and SIGQUIT are not passed on (the terminal already delivered them to
// the add-on). In own-group mode (`import`) the add-on leads a process group of
// its own, so all four are passed on to that group, since the terminal's own
// Ctrl-C goes to the foreground group, which is the add-on's, and never reaches
// core: what core catches is what was sent to core itself. The first of the four
// starts a timer of addonKillGrace, so an add-on that ignores or hangs on its
// signal cannot hold the shell; a later one never restarts or extends it. When
// the timer fires the add-on (its whole group in own-group mode) is sent SIGKILL
// and core reports 128 plus the first signal's number. The second result is true
// when the add-on ended by a signal (core's SIGKILL included): it could neither
// clean up after itself nor stop what it started. A wait error that is not an
// exit status is returned with status 0.
func waitPassthrough(child *exec.Cmd, sigs <-chan os.Signal, ownGroup bool) (int, bool, error) {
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
			sig := s.(syscall.Signal)
			switch {
			case ownGroup:
				_ = syscall.Kill(-child.Process.Pid, sig) // the group may already be gone
			case sig == syscall.SIGTERM || sig == syscall.SIGHUP:
				_ = child.Process.Signal(sig) // the add-on may already be gone
			}
			if first == 0 {
				first = sig
				timer = time.NewTimer(addonKillGrace)
				killC = timer.C
			}
		case <-killC:
			if ownGroup {
				// The add-on leads its own group (Setpgid), so -pid is exactly the
				// add-on and what it started: nothing outlives the call.
				_ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL)
			} else {
				// The add-on's pid only: runAddon starts it without Setpgid, in the
				// shell job's process group together with core, because it must stay
				// in the terminal's foreground group (a group of its own would be a
				// background group, stopped by SIGTTIN or SIGTTOU when it uses the
				// terminal). -pid would therefore name core's own job. The add-on's
				// descendants are not core's to kill here; runPassthrough stops them
				// after the wait (stopLeftovers), because once core returns the shell
				// takes the terminal back and drops the job, so no terminal signal
				// would reach them (UAT G-02-6). Core's Wait does not wait for them
				// because the add-on's stdio are core's *os.File values (no copying
				// goroutines).
				_ = child.Process.Kill() // the add-on may have exited in the meantime
			}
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

// runPassthrough starts child as an interactive pass-through (the user's terminal
// attached, no timeout) and waits for it, the one runner behind `run` and the
// lifecycle `__import` call. It catches SIGINT, SIGQUIT, SIGTERM and SIGHUP
// (minus any the process was started ignoring) so core outlives the child, takes
// a snapshot of the controlling terminal, starts the child, calls afterStart when
// it is non-nil and the start succeeded, waits, and returns the child's exit
// status. A start or wait failure is the error.
//
// With ownGroup false (`run`) the child shares the shell job's process group and
// core is a child subreaper for the call; when the child ends by a signal, core
// stops and reaps what it left behind (SIGTERM, leftoverGrace, SIGKILL) and then
// puts the terminal back from the snapshot, still catching the four signals until
// both are done.
//
// With ownGroup true (`import`, D-02 as amended 2026-11-22) the child leads a
// process group of its own. On a terminal that group becomes the terminal's
// foreground group for the call, with the suspend key off so Ctrl-Z cannot stop
// it (D-28). Signals sent to core are passed on to the group, and when the child
// has ended, for any reason, the whole group is sent SIGKILL so nothing it
// started (git) outlives the call. Then core takes the terminal back and puts the
// snapshot back, always.
func runPassthrough(child *exec.Cmd, afterStart func(), ownGroup bool) (int, error) {
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, catchSignals(signal.Ignored)...)
	// The controlling terminal's settings as the shell left them. A child that
	// ends by a signal (core's own SIGKILL at the grace included) cannot restore
	// the terminal itself, so core does it; a normal exit of a shared-group child
	// is left as it is.
	term := snapshotTerminal()
	defer term.close()
	if ownGroup {
		term.handOff(child)
	} else {
		// The add-on's orphans must come to core, not to init, to be stoppable.
		defer adoptOrphans()()
	}
	if err := child.Start(); err != nil {
		signal.Stop(sigs)
		if ownGroup {
			term.restore()
		}
		return 0, err
	}
	if afterStart != nil {
		afterStart()
	}
	code, signaled, err := waitPassthrough(child, sigs, ownGroup)
	if !ownGroup && signaled {
		// The add-on died by a signal: what it started is still running and, once
		// core returns, nothing would reach it. Stop it while core still holds the
		// terminal, then put the terminal back, in this order so nothing it started
		// can touch the terminal after the restore. The four signals stay caught
		// until both are done (a Ctrl-C or SIGHUP now is queued and dropped).
		stopLeftovers(leftoverGrace, leftoverKillTimeout)
		term.restore()
	}
	signal.Stop(sigs)
	if ownGroup {
		// The child has been reaped; whatever is left in its group is a descendant.
		// ESRCH (nothing left) is the usual answer.
		_ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL)
		if !term.reclaim() {
			w := io.Writer(os.Stderr)
			if child.Stderr != nil {
				w = child.Stderr
			}
			fmt.Fprintln(w, "import: could not take the terminal back")
		}
		term.restore()
	}
	return code, err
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
		// The directive file is the shell function's; the names and symbols are the
		// core's to set. A value the user exported must never reach the add-on as if
		// the core had resolved it (T-03.2-01).
		if _, ok := set[k]; ok || k == protocol.EnvDirectiveFile ||
			k == protocol.EnvCommandNames || k == protocol.EnvUI {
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
