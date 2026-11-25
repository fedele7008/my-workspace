package rbtaddon

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// envWrapActive is set in real rbt's environment by passthrough. A wrapper call
// that finds it already set is nested (a PATH rbt that itself calls the shell
// wrapper, a script run from rbt) and passes every argument straight to real
// rbt, wrapper verbs included (WRAP-03).
const envWrapActive = "MW_RBT_WRAP_ACTIVE"

// The two seams the tests replace so they never touch the developer's PATH or
// replace the test process with a real exec.
var (
	// lookRbt finds real rbt. exec.LookPath sees PATH files only, so it can never
	// find the shell wrapper function, and it refuses a relative PATH entry
	// (exec.ErrDot).
	lookRbt = func() (string, error) { return exec.LookPath("rbt") }
	// execRbt replaces the process with real rbt; it returns only on failure.
	execRbt = syscall.Exec
)

// wrapFault is a test-only hook: when set, safeWrap calls it with "before" ahead
// of the wrapper's own work and with "after" once real rbt has been launched, so a
// test can inject a fault at either point. Nil in production.
var wrapFault func(phase string)

// findRealRbt resolves real rbt from PATH files only.
func findRealRbt() (string, error) { return lookRbt() }

// passthrough runs real rbt with args unchanged, replacing this process, so rbt
// has the shell job's terminal, process group and exit status as if it had been
// typed directly (SHELL-06). It marks the environment so a nested call passes
// through too. When rbt is not on PATH it prints the D-30 wording and returns 127;
// when the exec fails it returns 126.
func (a *App) passthrough(args []string) int {
	path, err := findRealRbt()
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: rbt not found on PATH\n", a.name("rbt"))
		return 127
	}
	env := append(os.Environ(), envWrapActive+"=1")
	a.launched = true
	if err := execRbt(path, append([]string{"rbt"}, args...), env); err != nil {
		fmt.Fprintf(a.Stderr, "%s: cannot run rbt: %v\n", a.name("rbt"), err)
		return 126
	}
	return 0
}

// safeWrap is the wrapper command: it runs a registered verb or passes the call
// to real rbt. A nested call (MW_RBT_WRAP_ACTIVE set) passes straight through. A
// panic before rbt has been launched ends in passthrough with the original
// arguments, so a bug in the wrapper never costs the user their rbt call; a panic
// after the launch never starts rbt a second time.
func (a *App) safeWrap(args []string) (code int) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if a.launched {
			fmt.Fprintf(a.Stderr, "%s: internal error after rbt started\n", a.name("rbt"))
			return
		}
		fmt.Fprintf(a.Stderr, "%s: internal error; running rbt unchanged\n", a.name("rbt"))
		code = a.passthrough(args)
	}()
	if a.Getenv(envWrapActive) != "" {
		return a.passthrough(args)
	}
	fault("before")
	if len(args) > 0 {
		if sc, ok := findSubcommand(args[0]); ok {
			return sc.run(a, args[1:])
		}
	}
	code = a.passthrough(args)
	fault("after")
	return code
}

// fault calls the test hook at phase, when one is set.
func fault(phase string) {
	if wrapFault != nil {
		wrapFault(phase)
	}
}
