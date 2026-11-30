package doctor

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"my-workspace/internal/dialect"
	"my-workspace/internal/install"
)

// Order 35 puts the Install section after the Add-ons lines (30, 31) and
// before Names (40).
func init() { Register(Section{Name: "Install", Order: 35, Run: installSection}) }

const (
	noRecordMsg     = "no install record (installed by hand or with an older version)"
	installFix      = "my-workspace install"
	addonInstallFix = "my-workspace addons install "
)

// installSection reads installed.yaml (D-18) and reports whether the recorded
// files are still there with the recorded sha256, whether the running core is
// the recorded version and whether the core's folder is on PATH. It reads files
// to hash them and never executes anything.
func installSection(env Env, st *State) []Check {
	if st.DirsErr != nil {
		return []Check{notChecked("install.home", st)}
	}
	home := env.Getenv("HOME")
	recPath := install.RecordPath(st.Dirs.State)
	rec, err := install.LoadRecord(st.Dirs.State)
	if err != nil {
		return []Check{{
			ID: "install.record", Status: Warn,
			Message: fmt.Sprintf("%s cannot be read: %s", tilde(recPath, home), recordReason(err, recPath)),
			Fix:     "re-run the install of the newest my-workspace (it rewrites " + tilde(recPath, home) + ")",
		}}
	}
	if _, err := os.Lstat(recPath); err != nil || (rec.Core == nil && len(rec.Addons) == 0) {
		return []Check{{ID: "install.record", Status: OK, Message: noRecordMsg}}
	}

	var out []Check
	if c := rec.Core; c != nil {
		at := tilde(c.Path, home)
		switch fileState(c.Path, c.SHA256) {
		case fileMissing:
			out = append(out, Check{ID: "install.core", Status: Error,
				Message: fmt.Sprintf("core %s is missing", at), Fix: installFix})
		case fileChanged:
			out = append(out, Check{ID: "install.core", Status: Warn,
				Message: fmt.Sprintf("core %s changed since it was installed", at), Fix: installFix})
		default:
			out = append(out, Check{ID: "install.core", Status: OK,
				Message: fmt.Sprintf("core %s at %s", c.Version, at)})
		}
		if c.Version != "" && env.CoreVersion != "" && c.Version != env.CoreVersion {
			out = append(out, Check{ID: "install.core.version", Status: Warn,
				Message: fmt.Sprintf("this core is %s; installed.yaml records %s", env.CoreVersion, c.Version),
				Fix:     installFix})
		}
		if c.Path != "" && filepath.IsAbs(c.Path) {
			dir := filepath.Dir(c.Path)
			if install.OnPath(dir, env.Getenv("PATH")) {
				out = append(out, Check{ID: "install.core.path", Status: OK,
					Message: fmt.Sprintf("%s is on PATH", tilde(dir, home))})
			} else {
				// The fix is the exact line for the user's rc file.
				fix := install.PathLine(installShell(env, st), dir, home)
				out = append(out, Check{ID: "install.core.path", Status: Warn,
					Message: fmt.Sprintf("%s is not on PATH", tilde(dir, home)), Fix: fix})
			}
		}
	}

	names := make([]string, 0, len(rec.Addons))
	for n := range rec.Addons {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		a := rec.Addons[n]
		at := tilde(a.Path, home)
		id := "install.addon." + n
		switch fileState(a.Path, a.SHA256) {
		case fileMissing:
			out = append(out, Check{ID: id, Status: Error,
				Message: fmt.Sprintf("add-on %s: %s is missing", n, at), Fix: addonInstallFix + n})
		case fileChanged:
			out = append(out, Check{ID: id, Status: Warn,
				Message: fmt.Sprintf("add-on %s: %s changed since it was installed", n, at), Fix: addonInstallFix + n})
		default:
			out = append(out, Check{ID: id, Status: OK,
				Message: fmt.Sprintf("add-on %s %s at %s", n, a.Version, at)})
		}
	}
	return out
}

// recordReason is a LoadRecord error without the record's path (the message
// names it already).
func recordReason(err error, path string) string {
	s := err.Error()
	if p := path + ": "; len(s) > len(p) && s[:len(p)] == p {
		return s[len(p):]
	}
	return s
}

// installShell is the shell a PATH line is written for: the one $SHELL names,
// else the first shell found on PATH, else bash.
func installShell(env Env, st *State) dialect.Shell {
	if sh, err := dialect.Parse(filepath.Base(env.Getenv("SHELL"))); err == nil {
		return sh
	}
	return st.firstShell()
}

type recordedFile int

const (
	fileOK recordedFile = iota
	fileMissing
	fileChanged
)

// fileState compares the file at path with the recorded sha256 (lowercase
// hex; an empty one is not compared). A path that is not absolute or does not
// hold a regular file is missing. At most install.MaxBinaryBytes are read.
func fileState(path, want string) recordedFile {
	if path == "" || !filepath.IsAbs(path) {
		return fileMissing
	}
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !fi.Mode().IsRegular()) {
		return fileMissing
	}
	if err != nil {
		return fileChanged
	}
	if want == "" {
		return fileOK
	}
	f, err := os.Open(path)
	if err != nil {
		return fileChanged
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, install.MaxBinaryBytes+1)); err != nil {
		return fileChanged
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return fileChanged
	}
	return fileOK
}
