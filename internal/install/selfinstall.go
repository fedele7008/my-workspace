package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
	"time"

	"my-workspace/internal/fsutil"
	"my-workspace/pkg/protocol"
)

// InstallCore copies the running core exe to l.CorePath. exe is opened before
// anything is replaced; when exe already is l.CorePath nothing is copied and the
// file is only hashed. A symlink at l.CorePath is replaced by the new file, never
// written through. Version and InstalledAt are the caller's to fill.
func InstallCore(exe string, l Layout) (Component, error) {
	f, err := os.Open(exe)
	if err != nil {
		return Component{}, fmt.Errorf("open the running core: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	same := false
	if src, serr := f.Stat(); serr == nil {
		if dst, derr := os.Stat(l.CorePath); derr == nil && os.SameFile(src, dst) {
			same = true
		}
	}
	if same {
		if _, err := io.Copy(h, f); err != nil {
			return Component{}, fmt.Errorf("read %s: %w", exe, err)
		}
	} else {
		sweepStaleCoreTemp(l.BinDir)
		if err := fsutil.InstallFile(l.CorePath, io.TeeReader(f, h), 0o755); err != nil {
			return Component{}, fmt.Errorf("install core to %s: %w", l.CorePath, err)
		}
	}
	return Component{
		Path:     l.CorePath,
		SHA256:   hex.EncodeToString(h.Sum(nil)),
		Source:   SourceSelf,
		Protocol: protocol.Version,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
	}, nil
}

// coreVersionTimeout bounds `<core> version` in ExistingCoreVersion; a variable
// so a test need not wait for it.
var coreVersionTimeout = 2 * time.Second

// coreVersionLimit caps the bytes of `<core> version` output read.
const coreVersionLimit = 4 << 10

// coreVersionRE is the line `my-workspace version` prints.
var coreVersionRE = regexp.MustCompile(`^my-workspace (\S+) \(protocol [0-9]+\)$`)

// ExistingCoreVersion asks the core at path for its version (`<path> version`)
// so an install can tell a repair from an upgrade or a downgrade when there is
// no record (a hand-installed core). The call runs in its own process group with
// stdin /dev/null, stderr discarded, stdout capped at 4 KiB and a 2 s timeout
// after which the whole group is killed. Anything but exactly one
// `my-workspace <version> (protocol <n>)` line with a valid version is ok=false.
func ExistingCoreVersion(path string) (string, bool) {
	if !trustedCore(path, os.Geteuid()) {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), coreVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = 200 * time.Millisecond
	out := &limitBuffer{max: coreVersionLimit}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	err := cmd.Run()
	if cmd.Process != nil {
		// Nothing the old core started may outlive the question.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err != nil || out.over {
		return "", false
	}
	m := coreVersionRE.FindSubmatch(bytes.TrimRight(out.buf.Bytes(), "\n"))
	if m == nil || !VersionRE.Match(m[1]) {
		return "", false
	}
	return string(m[1]), true
}

// trustedCore reports whether the file at path may be run to ask its version: it
// is a regular file (a symlink is not followed) owned by euid or root that group
// and others cannot write, in a directory group and others cannot write either.
// Without that, whoever could write there could plant a program the installer
// then runs with its own privileges, root under sudo (A-WR-05). For euid 0 the
// owner must be root. An untrusted core is simply not asked; the install still
// replaces it.
func trustedCore(path string, euid int) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || (int64(st.Uid) != int64(euid) && st.Uid != 0) {
		return false
	}
	di, err := os.Stat(filepath.Dir(path))
	if err != nil || !di.IsDir() || di.Mode().Perm()&0o022 != 0 {
		return false
	}
	return true
}

// limitBuffer keeps at most max bytes and notes when more came.
type limitBuffer struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (w *limitBuffer) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); len(p) > room {
		w.over = true
		if room > 0 {
			w.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return w.buf.Write(p)
}
