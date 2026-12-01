package kubeaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"my-workspace/pkg/addonsdk"
)

// App is one invocation of the add-on: the protocol context, the output streams
// and the process environment.
type App struct {
	Ctx            addonsdk.Context
	Stdout, Stderr io.Writer
	Home, StateDir string
	// Getenv reads the process environment; a test replaces it.
	Getenv func(string) string
	// launched is set once the exec of real kubectl has been attempted, so a
	// fault afterwards never starts it a second time.
	launched bool
}

// newApp builds the App for ctx. It needs an absolute $HOME (the default
// kubeconfig is $HOME/.kube/config) and MW_ADDON_CONFIG (the registry,
// kube.yaml).
func newApp(ctx addonsdk.Context, stdout, stderr io.Writer) (*App, error) {
	home := os.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return nil, errors.New("HOME must be set to an absolute path")
	}
	if ctx.AddonConfig == "" {
		return nil, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	return &App{Ctx: ctx, Stdout: stdout, Stderr: stderr, Home: home, StateDir: ctx.StateDir, Getenv: os.Getenv}, nil
}

// name is the user's name for the command id (their init's function name; the
// manifest default or the id without one). Every message that tells the user what
// to type or who is speaking builds its text from it, never from a literal default.
func (a *App) name(id string) string { return a.Ctx.CommandName(id) }

// commands maps every command id other than kubectl to its handler. Each
// feature file registers its own from init() (kube in manage.go, switch in
// switch.go), so adding a command never edits this file.
var commands = map[string]func(a *App, args []string) int{}

// Run is the add-on's run handler: cmdID kubectl is the guard; the other ids
// are in commands.
func Run(ctx addonsdk.Context, cmdID string, args []string) int {
	return run(ctx, cmdID, args, os.Stdout, os.Stderr)
}

func run(ctx addonsdk.Context, cmdID string, args []string, stdout, stderr io.Writer) int {
	handler, known := commands[cmdID]
	if cmdID != "kubectl" && !known {
		fmt.Fprintf(stderr, "%s: unknown command id %q\n", ctx.CommandName("kubectl"), cmdID)
		return 2
	}
	// The core sets MW_COMMAND_ID to the same id; a caller without it (a test, a
	// hand-started add-on) still gets messages that name the command that ran.
	ctx.CommandID = cmdID
	a, err := newApp(ctx, stdout, stderr)
	if err != nil && known {
		fmt.Fprintf(stderr, "%s: %v\n", ctx.CommandName(cmdID), err)
		return 1
	}
	if known {
		return handler(a, args)
	}
	if err != nil {
		// Unlike the rbt wrapper, a problem with the add-on's own setup never runs
		// kubectl unguarded (WRAP-04): say why and refuse.
		fmt.Fprintf(stderr, "%s: %v\n", ctx.CommandName(cmdID), err)
		fmt.Fprintf(stderr, "%s: refusing to run kubectl (the guard fails closed)\n", ctx.CommandName(cmdID))
		return 1
	}
	return a.guard(args)
}
