package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/install"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// No test in this package may open the developer's terminal for an installer
// question: the installer's terminal seam always fails here.
func init() {
	openInstallTTY = func() (*os.File, error) {
		return nil, &os.PathError{Op: "open", Path: "/dev/tty", Err: syscall.ENXIO}
	}
}

// isolateInstallEnv points HOME, the XDG dirs, every MW_* dir and PATH at a
// temp tree (PATH holds only the empty folder <home>/pathbin until a test adds
// to it), stubs the add-on pickers of `addons install|uninstall` so a test that
// reaches one without its own stub fails instead of opening a terminal, and
// resets the core path override afterwards. The installer terminal seam
// (openInstallTTY) always fails in this package (init above).
func isolateInstallEnv(t *testing.T) string {
	t.Helper()
	isolateEnv(t)
	home := os.Getenv("HOME")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "xdg-state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "xdg-cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv(install.EnvInstallSource, "")
	pathBin := filepath.Join(home, "pathbin")
	if err := os.MkdirAll(pathBin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathBin)
	oldInstall, oldUninstall := chooseInstallAddon, chooseUninstallAddon
	chooseInstallAddon = func(*os.File, protocol.PickRequest) (string, error) {
		t.Error("chooseInstallAddon reached without a stub")
		return "", errors.New("no picker in tests")
	}
	chooseUninstallAddon = func(*os.File, protocol.PickRequest) (string, error) {
		t.Error("chooseUninstallAddon reached without a stub")
		return "", errors.New("no picker in tests")
	}
	t.Cleanup(func() {
		chooseInstallAddon, chooseUninstallAddon = oldInstall, oldUninstall
		addon.UseCorePath("")
	})
	return home
}

// installCmd is a command whose streams go to buffers.
func installCmd() (*cobra.Command, *bytes.Buffer) {
	cmd := &cobra.Command{Use: "install"}
	var errb bytes.Buffer
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&errb)
	return cmd, &errb
}

func TestOpenInstallEnvUser(t *testing.T) {
	home := isolateInstallEnv(t)
	// The Docker build stage runs the unit tests as root; play a plain user.
	old := geteuid
	geteuid = func() int { return 1000 }
	t.Cleanup(func() { geteuid = old })
	cmd, _ := installCmd()
	e, err := openInstallEnv(cmd, "")
	if err != nil {
		t.Fatalf("openInstallEnv: %v", err)
	}
	if e.root {
		t.Error("root although euid is not 0")
	}
	if want := filepath.Join(home, ".local", "bin", "my-workspace"); e.layout.CorePath != want {
		t.Errorf("CorePath = %s, want %s", e.layout.CorePath, want)
	}
	if e.layout.AddonDir != os.Getenv("MW_ADDON_DIR") {
		t.Errorf("AddonDir = %s, want MW_ADDON_DIR", e.layout.AddonDir)
	}
	if want := filepath.Join(home, "state", ".install.lock"); e.lockPath() != want {
		t.Errorf("lock = %s, want %s", e.lockPath(), want)
	}
	// addon.UseCorePath(layout.CorePath): discovery sees the add-on dir next
	// to the installed core, not next to the test binary.
	lib := filepath.Join(home, ".local", "lib", "my-workspace", "addons")
	writeExe(t, lib, "my-workspace-zed", "#!/bin/sh\n")
	found := false
	for _, f := range addon.Discover(e.dirs, "") {
		if f.Name == "zed" && f.Path == filepath.Join(lib, "my-workspace-zed") {
			found = true
		}
	}
	if !found {
		t.Error("discovery does not look next to the installed core")
	}

	// An explicit prefix moves the core; a relative one is a usage error.
	prefix := filepath.Join(home, "opt")
	e, err = openInstallEnv(cmd, prefix)
	if err != nil || e.layout.CorePath != filepath.Join(prefix, "bin", "my-workspace") {
		t.Fatalf("prefix: %v, %+v", err, e)
	}
	var ue *usageError
	if _, err := openInstallEnv(cmd, "relative/dir"); !errors.As(err, &ue) {
		t.Errorf("relative prefix: err = %v, want a usage error", err)
	}
}

func TestOpenInstallEnvRoot(t *testing.T) {
	isolateInstallEnv(t)
	old := geteuid
	geteuid = func() int { return 0 }
	t.Cleanup(func() { geteuid = old })
	cmd, _ := installCmd()
	prefix := filepath.Join(t.TempDir(), "usr", "local")
	t.Setenv("MW_ADDON_DIR", "")
	e, err := openInstallEnv(cmd, prefix)
	if err != nil {
		t.Fatalf("openInstallEnv: %v", err)
	}
	if !e.root {
		t.Error("root = false under euid 0")
	}
	addonDir := filepath.Join(prefix, "lib", "my-workspace", "addons")
	if e.layout.AddonDir != addonDir || e.lockPath() != filepath.Join(addonDir, ".install.lock") {
		t.Errorf("AddonDir %s, lock %s", e.layout.AddonDir, e.lockPath())
	}
	if err := e.lock(func() error { return nil }); err != nil {
		t.Fatalf("lock: %v", err)
	}
	// The shared add-on dir must stay readable by every user.
	if fi, err := os.Stat(addonDir); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("add-on dir mode: %v, %v", fi, err)
	}
}

// TestInstallLockRootUmask (A-WR-03): under root's umask 077 the lock still
// leaves the shared add-on dir (and the parents it made) readable by everyone.
func TestInstallLockRootUmask(t *testing.T) {
	isolateInstallEnv(t)
	geteuid = func() int { return 0 }
	t.Cleanup(func() { geteuid = os.Geteuid })
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	cmd, _ := installCmd()
	prefix := filepath.Join(t.TempDir(), "usr", "local")
	t.Setenv("MW_ADDON_DIR", "")
	e, err := openInstallEnv(cmd, prefix)
	if err != nil {
		t.Fatalf("openInstallEnv: %v", err)
	}
	if err := e.lock(func() error { return nil }); err != nil {
		t.Fatalf("lock: %v", err)
	}
	for d := e.layout.AddonDir; d != prefix; d = filepath.Dir(d) {
		fi, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: mode %v, want 0755", d, fi.Mode().Perm())
		}
	}
}

func TestExitNeedsYes(t *testing.T) {
	var w bytes.Buffer
	err := exitNeedsYes(&w, "no terminal: pass --yes to install")
	var xe *exitError
	if !errors.As(err, &xe) || xe.code != 2 {
		t.Fatalf("err = %#v, want exit 2", err)
	}
	if got := w.String(); got != "my-workspace: no terminal: pass --yes to install\n" {
		t.Errorf("printed %q", got)
	}
}

func TestEnableRefusalIsNote(t *testing.T) {
	isolateInstallEnv(t)
	t.Setenv("MW_SHELL", "")
	t.Setenv("ZDOTDIR", "")
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-rbt", wrapAddon)
	t.Setenv("PATH", t.TempDir()) // no rbt anywhere
	stubConfirm(t, func(string) (bool, bool) { t.Error("asked although rbt is missing"); return true, true })
	cmd, errb := installCmd()
	e, err := openInstallEnv(cmd, "")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := e.enable("rbt", true, nil)
	if ok || err != nil {
		t.Fatalf("enable = %v, %v; want false, nil", ok, err)
	}
	got := errb.String()
	for _, want := range []string{
		"it wraps rbt, which is not on PATH",
		"rbt is installed but not enabled",
		"my-workspace addons enable rbt",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr lacks %q:\n%s", want, got)
		}
	}
	for _, line := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
		if strings.HasPrefix(line, "enable it with") && len(line) > 80 {
			t.Errorf("hint longer than 80 columns: %q", line)
		}
	}

	// With rbt on PATH the same add-on is enabled.
	bin := t.TempDir()
	writeExe(t, bin, "rbt", "#!/bin/sh\n")
	t.Setenv("PATH", bin)
	stubConfirm(t, func(string) (bool, bool) { return true, true })
	if ok, err := e.enable("rbt", true, []string{"rbt"}); !ok || err != nil {
		t.Errorf("enable with rbt on PATH = %v, %v; stderr:\n%s", ok, err, errb.String())
	}
}

func TestConfirmInstallUsesConfirmApply(t *testing.T) {
	old := confirmApply
	t.Cleanup(func() { confirmApply = old })
	var asked string
	confirmApply = func(p string) (bool, bool) { asked = p; return true, true }
	if ok, tty := confirmInstall("Install? [y/N] "); !ok || !tty || asked != "Install? [y/N] " {
		t.Errorf("confirmInstall = %v, %v (asked %q)", ok, tty, asked)
	}
	confirmApply = func(string) (bool, bool) { return false, false }
	if ok, tty := confirmInstall("Install? [y/N] "); ok || tty {
		t.Errorf("confirmInstall did not follow confirmApply: %v, %v", ok, tty)
	}
}

// TestInstallLockSerializes: the whole-operation lock that `install` and
// `addons install|uninstall` take keeps two runs from interleaving, and a run
// that cannot get it in time is refused with a clear message.
func TestInstallLockSerializes(t *testing.T) {
	isolateInstallEnv(t)
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	open := func() *installEnv {
		cmd, _ := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	type span struct{ enter, leave time.Time }
	var (
		mu    sync.Mutex
		spans []span
		wg    sync.WaitGroup
		errs  = make(chan error, 2)
	)
	for _, name := range []string{"repo", "rbt"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			e := open()
			errs <- e.lock(func() error {
				s := span{enter: time.Now()}
				time.Sleep(150 * time.Millisecond)
				err := install.UpdateRecord(dirs.State, func(r *install.Record) error {
					if r.Addons == nil {
						r.Addons = map[string]install.Component{}
					}
					r.Addons[name] = install.Component{Version: "9.9.9-test"}
					return nil
				})
				s.leave = time.Now()
				mu.Lock()
				spans = append(spans, s)
				mu.Unlock()
				return err
			})
		}(name)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("lock: %v", err)
		}
	}
	if len(spans) != 2 {
		t.Fatalf("%d critical sections ran", len(spans))
	}
	a, b := spans[0], spans[1]
	if a.enter.Before(b.leave) && b.enter.Before(a.leave) {
		t.Errorf("critical sections overlapped: %v-%v and %v-%v", a.enter, a.leave, b.enter, b.leave)
	}
	rec, err := install.LoadRecord(dirs.State)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.Addons["repo"]; !ok {
		t.Error("record lacks repo")
	}
	if _, ok := rec.Addons["rbt"]; !ok {
		t.Error("record lacks rbt")
	}

	// A holder longer than LockTimeout makes the second run give up.
	oldTimeout := fsutil.LockTimeout
	fsutil.LockTimeout = 50 * time.Millisecond
	t.Cleanup(func() { fsutil.LockTimeout = oldTimeout })
	holding := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- open().lock(func() error { close(holding); <-release; return nil })
	}()
	<-holding
	cmd, errb := installCmd()
	e, err := openInstallEnv(cmd, "")
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	err = e.lock(func() error { ran = true; return nil })
	close(release)
	if herr := <-done; herr != nil {
		t.Fatalf("holder: %v", herr)
	}
	var xe *exitError
	if ran || !errors.As(err, &xe) || xe.code != 1 || !strings.Contains(err.Error(), "another my-workspace install is running") {
		t.Errorf("second run: ran=%v err=%v", ran, err)
	}
	if !strings.Contains(errb.String(), "another my-workspace install is running") ||
		!strings.Contains(errb.String(), "lock: "+e.lockPath()+"\n") {
		t.Errorf("stderr = %q", errb.String())
	}
}

func TestInstallSourceLazy(t *testing.T) {
	home := isolateInstallEnv(t)
	cmd, errb := installCmd()
	e, err := openInstallEnv(cmd, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.source("", "9.9.9-test")(); !errors.Is(err, install.ErrNoSource) {
		t.Errorf("no source anywhere: err = %v", err)
	}
	rel := filepath.Join(home, "rel", "9.9.8-test")
	if err := os.MkdirAll(rel, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(install.EnvInstallSource, filepath.Join(home, "rel", "{version}"))
	src, err := e.source("", "9.9.8-test")()
	if err != nil {
		t.Fatalf("MW_INSTALL_SOURCE: %v", err)
	}
	if src.String() != install.CleanSource(rel) {
		t.Errorf("source = %s, want %s", src.String(), install.CleanSource(rel))
	}
	src.Close()
	if errb.Len() != 0 {
		t.Errorf("printed %q for a folder source", errb.String())
	}
	// Plain http is accepted for loopback only (A-WR-02), and a loopback source
	// never leaves this machine: no warning is printed for it.
	f := e.source("http://127.0.0.1:1/rel", "9.9.8-test")
	for i := 0; i < 2; i++ {
		if src, err := f(); err != nil {
			t.Fatalf("http source: %v", err)
		} else {
			src.Close()
		}
	}
	if errb.Len() != 0 {
		t.Errorf("printed %q for a loopback http source", errb.String())
	}
}
