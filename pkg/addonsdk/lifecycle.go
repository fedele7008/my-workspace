package addonsdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"my-workspace/pkg/protocol"
)

// exportRequestLimit caps what __export reads on stdin: the request is a small
// object, so 64 KiB is generous.
const exportRequestLimit = 64 << 10

// openFD turns an inherited descriptor number into a file. It is a variable so a
// test can hand the add-on pipes instead of descriptors 3 and 4.
var openFD = func(fd int, name string) *os.File { return os.NewFile(uintptr(fd), name) }

func notSupported(m protocol.Manifest, verb string) int {
	fmt.Fprintf(os.Stderr, "%s: %s: not supported\n", m.Name, verb)
	return 2
}

// runExport serves `__export`: one ExportRequest on stdin (at most 64 KiB), one
// ExportResult as JSON on stdout. The handler's error goes to stderr and exits 1.
func runExport(m protocol.Manifest, export func(Context, protocol.ExportRequest) (protocol.ExportResult, error), stdin io.Reader) int {
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, exportRequestLimit+1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __export: read request: %v\n", m.Name, err)
		return 1
	}
	if len(raw) > exportRequestLimit {
		fmt.Fprintf(os.Stderr, "%s: __export: request larger than 64 KiB\n", m.Name)
		return 2
	}
	var req protocol.ExportRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fmt.Fprintf(os.Stderr, "%s: __export: bad request: %v\n", m.Name, err)
		return 2
	}
	res, err := export(FromEnv().withManifest(m), req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __export: %v\n", m.Name, err)
		return 1
	}
	if res.Schema == 0 {
		res.Schema = 1
	}
	if res.Files == nil {
		res.Files = []protocol.PayloadFile{}
	}
	out, err := json.Marshal(res)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __export: %v\n", m.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}

// ExitCode is returned as the error of an Import handler that has a result to
// report and wants the add-on to end with this status, for example 130 when the
// user cancelled: the result is written first, then the add-on exits with the
// code. Any other error keeps the usual meaning: a message on stderr, exit 1 and
// no result.
type ExitCode int

// Error makes ExitCode an error.
func (c ExitCode) Error() string { return fmt.Sprintf("exit %d", int(c)) }

// runImport serves `__import`: it finds the request and result descriptors by
// the protocol names, marks both close-on-exec so no process the add-on starts
// (git, an editor) inherits them, reads the request (at most
// protocol.ImportRequestLimit), calls the handler and writes the result to the
// result descriptor, which it closes before returning so the core sees the end.
func runImport(m protocol.Manifest, imp func(Context, protocol.ImportRequest) (protocol.ImportResult, error)) int {
	const usage = "%s: __import must be started by my-workspace import\n"
	reqFD, e1 := strconv.Atoi(os.Getenv(protocol.EnvRequestFD))
	resFD, e2 := strconv.Atoi(os.Getenv(protocol.EnvResultFD))
	if e1 != nil || e2 != nil || reqFD < 3 || resFD < 3 || reqFD == resFD {
		fmt.Fprintf(os.Stderr, usage, m.Name)
		return 2
	}
	reqF, resF := openFD(reqFD, "request"), openFD(resFD, "result")
	if reqF == nil || resF == nil {
		fmt.Fprintf(os.Stderr, usage, m.Name)
		return 2
	}
	defer reqF.Close()
	defer resF.Close()
	syscall.CloseOnExec(int(reqF.Fd()))
	syscall.CloseOnExec(int(resF.Fd()))

	raw, err := io.ReadAll(io.LimitReader(reqF, protocol.ImportRequestLimit+1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __import: read request: %v\n", m.Name, err)
		return 1
	}
	if len(raw) > protocol.ImportRequestLimit {
		fmt.Fprintf(os.Stderr, "%s: __import: request larger than 40 MiB\n", m.Name)
		return 2
	}
	var req protocol.ImportRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fmt.Fprintf(os.Stderr, "%s: __import: bad request: %v\n", m.Name, err)
		return 2
	}
	res, err := imp(FromEnv().withManifest(m), req)
	code := 0
	if err != nil {
		var xc ExitCode
		if !errors.As(err, &xc) {
			fmt.Fprintf(os.Stderr, "%s: __import: %v\n", m.Name, err)
			return 1
		}
		// The handler finished its work and wants the add-on to exit with a
		// status of its own (130 after a cancel): the result is still written.
		code = int(xc)
	}
	if res.Schema == 0 {
		res.Schema = 1
	}
	if res.Changes == nil {
		res.Changes = []protocol.Change{}
	}
	out, err := json.Marshal(res)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __import: %v\n", m.Name, err)
		return 1
	}
	if _, err := resF.Write(append(out, '\n')); err != nil {
		fmt.Fprintf(os.Stderr, "%s: __import: write result: %v\n", m.Name, err)
		return 1
	}
	if err := resF.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: __import: write result: %v\n", m.Name, err)
		return 1
	}
	return code
}

// runDoctor serves `__doctor`: it prints {"checks":[...]} on stdout.
func runDoctor(m protocol.Manifest, doctor func(Context) ([]protocol.DoctorCheck, error)) int {
	checks, err := doctor(FromEnv().withManifest(m))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __doctor: %v\n", m.Name, err)
		return 1
	}
	if checks == nil {
		checks = []protocol.DoctorCheck{}
	}
	out, err := json.Marshal(protocol.DoctorResult{Checks: checks})
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __doctor: %v\n", m.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}

// PortablePaths turns absolute paths into the portable spelling a bundle
// carries and back (MIG-01): a path under the work root becomes
// protocol.WorkRootToken plus a slash and the rest, a path under the home
// directory becomes "~" plus a slash and the rest, and anything else stays
// absolute. An empty WorkRoot (or an empty Home) never matches, so a PortablePaths
// with only Home encodes against the home directory alone.
type PortablePaths struct{ Home, WorkRoot string }

// Encode returns the portable spelling of path. A leading "~" is expanded
// against Home first. The work root wins over the home directory when both
// contain path. When path is under neither root as written, the symbolic-link
// free forms of the path and of both roots are compared too, so a home that
// is a symlink still matches. A path under neither is returned as given with
// outside set: the caller decides whether that is worth a warning.
func (p PortablePaths) Encode(path string) (portable string, outside bool) {
	abs := path
	if p.Home != "" && (path == "~" || strings.HasPrefix(path, "~/")) {
		abs = filepath.Join(p.Home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(abs) {
		return path, true
	}
	abs = filepath.Clean(abs)
	if s, ok := p.encodeClean(abs, p.WorkRoot, p.Home); ok {
		return s, false
	}
	if s, ok := p.encodeClean(resolveDeepest(abs), resolveRoot(p.WorkRoot), resolveRoot(p.Home)); ok {
		return s, false
	}
	return path, true
}

func (PortablePaths) encodeClean(abs, work, home string) (string, bool) {
	if rel, ok := below(abs, work); ok {
		return joinPortable(protocol.WorkRootToken, rel), true
	}
	if rel, ok := below(abs, home); ok {
		return joinPortable("~", rel), true
	}
	return "", false
}

func joinPortable(prefix, rel string) string {
	if rel == "." {
		return prefix
	}
	return prefix + "/" + filepath.ToSlash(rel)
}

// below reports whether abs is root or lies below it at a path-component
// boundary, and the slash-free relative path ("." for root itself). An empty or
// relative root never matches.
func below(abs, root string) (string, bool) {
	if root == "" || !filepath.IsAbs(root) {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(root), abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func resolveRoot(root string) string {
	if root == "" || !filepath.IsAbs(root) {
		return root
	}
	return resolveDeepest(filepath.Clean(root))
}

// resolveDeepest follows symbolic links in the longest existing prefix of the
// absolute, clean path p and appends the rest unchanged, so a path that does not
// exist yet (a clone target) still compares by its real location.
func resolveDeepest(p string) string {
	rest := ""
	cur := p
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// Decode is the inverse of Encode against this machine's roots: the work root
// token and "~" are expanded, an absolute path is returned as it is, and
// anything else (a relative path, a token this version does not know) is not ok.
// A token with no WorkRoot to expand it against is not ok either, and so is a
// portable path that climbs out of its root with "..".
func (p PortablePaths) Decode(portable string) (abs string, ok bool) {
	switch {
	case portable == protocol.WorkRootToken || strings.HasPrefix(portable, protocol.WorkRootToken+"/"):
		return expandUnder(p.WorkRoot, strings.TrimPrefix(portable, protocol.WorkRootToken))
	case portable == "~" || strings.HasPrefix(portable, "~/"):
		return expandUnder(p.Home, strings.TrimPrefix(portable, "~"))
	case filepath.IsAbs(portable):
		return portable, true
	}
	return "", false
}

func expandUnder(root, rest string) (string, bool) {
	if root == "" || !filepath.IsAbs(root) {
		return "", false
	}
	out := filepath.Join(root, rest)
	if _, under := below(out, root); !under {
		return "", false
	}
	return out, true
}

// BackupFile copies src into backupDir at the relative path rel before an
// add-on changes src, and reports whether a copy was made. An empty backupDir is
// an error: the core always names a backup folder, so an add-on that has none
// must not change files. A src that does not exist needs no backup (false, nil)
// and creates nothing. Directories BackupFile creates are 0700 and the copy is
// 0600. The first copy of a file in a run wins: a second call for the same rel
// leaves the first copy alone and returns false.
func BackupFile(backupDir, src, rel string) (bool, error) {
	if backupDir == "" {
		return false, errors.New("no backup folder; refusing to change files")
	}
	if rel == "" || filepath.IsAbs(rel) || rel != filepath.Clean(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return false, fmt.Errorf("backup path %q is not a clean relative path", rel)
	}
	in, err := os.Open(src)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	defer in.Close()
	if st, err := in.Stat(); err != nil || !st.Mode().IsRegular() {
		return false, fmt.Errorf("back up %s: not a regular file", src)
	}
	dst := filepath.Join(backupDir, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	return true, nil
}
