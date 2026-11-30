package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/initgen"
	"my-workspace/internal/install"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// This file is the glue `install`, `addons install|uninstall` and `uninstall`
// share (Plans 09, 10 and 11), so those commands touch disjoint files.
//
// Exit codes of the installer family (research Pitfall 12, D-16): 0 ok; 1
// failure or partial (an add-on installed but not enabled, a refused checksum,
// a network error, another install holding the lock); 2 usage errors and every
// "needs --yes without a terminal" refusal (exitNeedsYes); 75 stays for `hook`
// and for a missing name without a terminal in pickers; 78 broken config; 130
// interrupted.

// installLockName is the whole-operation lock's file name. It differs from the
// lock UpdateRecord takes (.installed.yaml.lock), so UpdateRecord inside
// lock() does not wait for itself.
const installLockName = ".install.lock"

// confirmInstall asks a y/N question of the installer commands. It goes
// through confirmApply at call time, so the cli test package's TestMain stub
// answers "no terminal" for every installer question too.
var confirmInstall = func(prompt string) (ok, haveTTY bool) { return confirmApply(prompt) }

// openInstallTTY opens the terminal an installer form draws on; the one seam
// tests replace so no test grabs a developer's terminal.
var openInstallTTY = func() (*os.File, error) { return openTTY() }

// removeAddonFiles is install.RemoveAddon, a seam for the partial-failure
// cases of the uninstall commands.
var removeAddonFiles = install.RemoveAddon

// removal is what became of the files of one add-on after removeAddon.
type removal struct {
	// removed are the copies deleted, remaining the copies that stay.
	removed, remaining []string
	// absent: no copy was on disk at all (nothing to delete).
	absent bool
	// err is set when the add-on is not completely gone: nothing could be
	// removed, or only some copies could (removed is then not empty).
	err error
}

// removeAddon removes add-on name from the managed dirs and sorts the outcome
// of install.RemoveAddon into removal, so a caller never reports "removed" for
// a file that is still there (A-WR-06).
func removeAddon(name string, managed []string) removal {
	first, err := removeAddonFiles(name, managed)
	var pe *install.PartialRemoveError
	switch {
	case err == nil:
		return removal{removed: []string{first}}
	case errors.As(err, &pe):
		return removal{removed: pe.Removed, remaining: pe.Remaining, err: pe.Err}
	case errors.Is(err, install.ErrNotManaged):
		return removal{absent: true}
	}
	return removal{err: err}
}

// recordPathGone reports whether the file the record names for add-on name was
// among the ones removed.
func (r removal) recordPathGone(rec install.Record, name string) bool {
	c, ok := rec.Addons[name]
	return ok && c.Path != "" && slices.Contains(r.removed, filepath.Clean(c.Path))
}

// reportRemoval prints, for an add-on that is not completely gone, what was
// removed and what stays, then the reasons.
func (e *installEnv) reportRemoval(name string, r removal) {
	home := os.Getenv("HOME")
	n := matcher.Sanitize(name)
	if len(r.removed) > 0 {
		fmt.Fprintf(e.stderr, "my-workspace: add-on %s was only partly removed\n", n)
		for _, p := range r.removed {
			fmt.Fprintf(e.stderr, "  removed:     %s\n", matcher.Sanitize(tildePath(p, home)))
		}
		for _, p := range r.remaining {
			fmt.Fprintf(e.stderr, "  still there: %s\n", matcher.Sanitize(tildePath(p, home)))
		}
	} else {
		fmt.Fprintf(e.stderr, "my-workspace: add-on %s was not removed\n", n)
	}
	for _, l := range strings.Split(r.err.Error(), "\n") {
		fmt.Fprintf(e.stderr, "  %s\n", matcher.Sanitize(l))
	}
}

// managedFor is the dirs add-ons may be removed from or listed in: the
// layout's own (install.ManagedDirs) plus the dir of every recorded add-on
// (only those in names when names is given). An add-on installed under another
// --prefix is recorded with its real path, which the default layout does not
// cover (B-CR-01).
func (e *installEnv) managedFor(rec install.Record, names ...string) []string {
	return managedWithRecord(install.ManagedDirs(e.layout), rec, names...)
}

// managedWithRecord adds to managed the dir of each recorded add-on whose Path
// is an absolute path named my-workspace-<name> (anything else in a record is
// not trusted as a place to delete from).
func managedWithRecord(managed []string, rec install.Record, names ...string) []string {
	out := slices.Clone(managed)
	if len(names) == 0 {
		for n := range rec.Addons {
			names = append(names, n)
		}
		sort.Strings(names)
	}
	for _, n := range names {
		c, ok := rec.Addons[n]
		if !ok || !config.ValidAddonName(n) || c.Path == "" || !filepath.IsAbs(c.Path) {
			continue
		}
		p := filepath.Clean(c.Path)
		if filepath.Base(p) != addon.Prefix+n {
			continue
		}
		if d := filepath.Dir(p); !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// passwdFile is where rootHome reads root's home from (a seam for tests).
var passwdFile = "/etc/passwd"

// rootHome is the home directory /etc/passwd gives the first uid 0 entry, or
// /root. It reads the file itself: without cgo os/user cannot be trusted
// where users come from LDAP or SSSD.
func rootHome() string {
	if b, err := os.ReadFile(passwdFile); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Split(l, ":")
			if len(f) >= 6 && f[2] == "0" && filepath.IsAbs(f[5]) {
				return filepath.Clean(f[5])
			}
		}
	}
	return "/root"
}

// refuseRootInUserHome refuses an install that runs as root (sudo) but would
// still put files in $HOME/.local: with no --prefix the layout is that of
// $HOME, and a sudo that keeps the invoking user's HOME would create root-owned
// files in a home that is not root's, which the user can then neither upgrade
// nor remove without sudo (B-WR-06). Root's own HOME is fine. needs names what
// to pass instead (a --prefix for install, MW_ADDON_DIR for addons install).
// Nothing has been written when it returns the exit 2 error.
func (e *installEnv) refuseRootInUserHome(needs string) error {
	if !e.root {
		return nil
	}
	home := filepath.Clean(os.Getenv("HOME"))
	if home == rootHome() {
		return nil
	}
	if a, err := filepath.EvalSymlinks(home); err == nil {
		if b, err := filepath.EvalSymlinks(rootHome()); err == nil && a == b {
			return nil
		}
	}
	msg := "as root, without --prefix this would put root-owned files in $HOME"
	if !strings.Contains(needs, "--prefix") {
		msg = "as root, this would put root-owned files in $HOME"
	}
	fmt.Fprintf(e.stderr, "my-workspace: %s\n", msg)
	fmt.Fprintf(e.stderr, "%s; nothing was changed\n", needs)
	return &exitError{code: 2, msg: msg}
}

// geteuid is os.Geteuid, a variable so a test can play root.
var geteuid = os.Geteuid

// installEnv is what every installer command works with: its streams, the
// directories, the layout it installs into, the config it read (never
// written) and whether it runs as root.
type installEnv struct {
	cmd    *cobra.Command
	stderr io.Writer
	dirs   paths.Dirs
	layout install.Layout
	cfg    config.Config
	// root is euid 0 (typically `sudo ... --prefix /usr/local`): user-level
	// steps (hook, enable, record, cache) are the callers' to skip, and the
	// lock lives in the add-on dir.
	root bool
	// ctx ends when the command is interrupted (SIGINT, SIGTERM or SIGHUP, see
	// (*installEnv).notify); nil until then.
	ctx context.Context
}

// notify makes e.ctx end when the process gets SIGINT, SIGTERM or SIGHUP, so a
// download stops and the command can wind down between steps instead of dying
// with temp files and half a record. The returned func restores the default
// signal handling; call it when the command is done.
func (e *installEnv) notify() (stop func()) {
	parent := e.cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	e.ctx = ctx
	return stop
}

// context is e.ctx, or a context that never ends before notify was called.
func (e *installEnv) context() context.Context {
	if e.ctx == nil {
		return context.Background()
	}
	return e.ctx
}

// interrupted reports whether the command was interrupted.
func (e *installEnv) interrupted() bool { return e.context().Err() != nil }

// failInterrupted is the exit 130 of an interrupted install: one short line.
func (e *installEnv) failInterrupted() error {
	return e.fail(exitInterrupted, "interrupted; run the command again to finish")
}

// fail prints msg on stderr and returns an exitError with code.
func (e *installEnv) fail(code int, format string, a ...any) error {
	msg := fmt.Sprintf(format, a...)
	fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(msg))
	return &exitError{code: code, msg: msg}
}

// openInstallEnv resolves the directories, the layout for prefix ("" is the
// user-local default; a bad prefix is a usage error) and loads config.yaml the
// way `run` does, without writing it (a broken file is exit 78). It then points
// add-on discovery at the add-on dir next to the core being installed
// (addon.UseCorePath), so this run sees the layout the installed core will.
func openInstallEnv(cmd *cobra.Command, prefix string) (*installEnv, error) {
	e := &installEnv{cmd: cmd, stderr: cmd.ErrOrStderr()}
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return nil, e.fail(1, "%v", err)
	}
	e.dirs = dirs
	layout, err := install.ResolveLayout(prefix, os.Getenv)
	if err != nil {
		if prefix != "" {
			return nil, usageErrorf("%s", matcher.Sanitize(err.Error()))
		}
		return nil, e.fail(1, "%v", err)
	}
	e.layout = layout
	cfg, err := runConfig(e.stderr, dirs)
	if err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return nil, e.fail(exitBadConfig, "%v; fix config.yaml first", err)
		}
		return nil, e.fail(1, "%v", err)
	}
	e.cfg = cfg
	e.root = geteuid() == 0
	addon.UseCorePath(layout.CorePath)
	return e, nil
}

// lockPath is the whole-operation lock: <state>/.install.lock, or under root
// <AddonDir>/.install.lock (root's state dir is not the user's).
func (e *installEnv) lockPath() string {
	if e.root {
		return filepath.Join(e.layout.AddonDir, installLockName)
	}
	return filepath.Join(e.dirs.State, installLockName)
}

// lock runs fn under the one whole-operation lock every installer command
// takes (research Pitfall 9), so two terminals never interleave renames and
// record writes. A lock not obtained within fsutil.LockTimeout is exit 1
// with a message and a `lock: <path>` line; fn's own error is returned as it
// is.
func (e *installEnv) lock(fn func() error) error {
	if e.root {
		// WithLock would create a missing folder 0700; the shared add-on dir
		// must stay readable by every user, whatever the umask.
		if err := fsutil.MkdirAllShared(e.layout.AddonDir, 0o755); err != nil {
			return e.fail(1, "create %s: %v", e.layout.AddonDir, err)
		}
	}
	p := e.lockPath()
	err := fsutil.WithLock(p, fn)
	if errors.Is(err, fsutil.ErrLockTimeout) {
		// Two lines, so the message fits 80 columns whatever the path.
		err := e.fail(1, "another my-workspace install is running; try again")
		fmt.Fprintf(e.stderr, "lock: %s\n", matcher.Sanitize(p))
		return err
	}
	return err
}

// check is PlaceRequest.Check for add-on name: `__manifest` through the
// hardened runner (addon.Handshake) with the same environment `addons enable`
// uses, the installed core path as the core and the configured timeout.
func (e *installEnv) check(name string) func(string) (protocol.Manifest, error) {
	return func(path string) (protocol.Manifest, error) {
		sh, _ := dialect.Parse(os.Getenv(protocol.EnvShell))
		opts := initgen.Options{Shell: sh, CorePath: e.layout.CorePath, CoreVersion: Version, Getenv: os.Getenv}
		env := initgen.HandshakeEnv(name, e.dirs, opts, e.cfg.Addons[name].Settings)
		return addon.Handshake(path, env, e.cfg.Core.Timeout())
	}
}

// source is ObtainRequest.Source: the install source (--from, then
// MW_INSTALL_SOURCE, then core.install_source, then the built-in default)
// opened for version, the version a {version} placeholder stands for. Nothing
// is resolved until the returned func is called, so an embedded install never
// looks at a source (D-04). ParseSource refuses plain http except for a loopback
// host, which never leaves this machine, so no warning is printed for it.
func (e *installEnv) source(from, version string) func() (install.Source, error) {
	return func() (install.Source, error) {
		spec, _, err := install.ResolveSource(from, os.Getenv(install.EnvInstallSource), e.cfg.Core.InstallSource)
		if err != nil {
			return nil, err
		}
		src, err := install.ParseSource(spec, version)
		if err != nil {
			return nil, err
		}
		return src, nil
	}
}

// enable runs the one enable path (runAddonsEnable: clash checks, the wrapped
// command on PATH, wrap blocks, the settings fill) for an installed add-on. A
// refusal is a note, not an error (adopted A8): the add-on stays installed,
// the reason and the exact enable command are printed, and enable reports
// false so the caller can exit 1. A reason runAddonsEnable already printed (an
// exitError with a message) is not printed twice.
func (e *installEnv) enable(name string, yes bool, shadows []string) (bool, error) {
	err := runAddonsEnable(e.cmd, name, yes, nil, shadows)
	if err == nil {
		return true, nil
	}
	n := matcher.Sanitize(name)
	var xe *exitError
	if errors.As(err, &xe) && xe.msg != "" {
		fmt.Fprintf(e.stderr, "my-workspace: %s is installed but not enabled\n", n)
	} else {
		fmt.Fprintf(e.stderr, "my-workspace: %s is installed but not enabled: %s\n", n, matcher.Sanitize(err.Error()))
	}
	fmt.Fprintf(e.stderr, "enable it with: my-workspace addons enable %s\n", n)
	return false, nil
}

// exitNeedsYes prints `my-workspace: <msg>` and returns exit 2: the refusal of
// a question that needs --yes when there is no terminal to ask on (D-16).
func exitNeedsYes(w io.Writer, msg string) error {
	fmt.Fprintf(w, "my-workspace: %s\n", matcher.Sanitize(msg))
	return &exitError{code: 2, msg: msg}
}
