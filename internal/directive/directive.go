// Package directive turns an add-on's JSON directives into shell text. Add-ons
// emit data only (JSON lines); the core validates the whole batch, all or
// nothing (D-14), and renders it through the dialect so there is exactly one
// quoting implementation.
package directive

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"my-workspace/internal/dialect"
	"my-workspace/pkg/protocol"
)

// Context says where a batch is applied. ContextInit rejects cd and path_remove:
// shell start must not move the user's directory, and init text may be replayed
// from the last-good cache, so it can only hold ops that are correct whenever
// they run.
type Context int

const (
	ContextRun Context = iota
	ContextInit
)

// Caps on one add-on's directive file (assumption A8): the bound the ADDON-04
// exemption of the interactive run verb relies on. Over either cap, the whole
// batch is rejected.
const (
	maxBytes = 1 << 20
	maxLines = 1000
)

// ErrRejected is matched (errors.Is) by every validation failure. A rejected
// batch is never partially applied.
var ErrRejected = errors.New("directives rejected")

// rejection is a validation failure. Its text is what the user sees after
// "my-workspace: ", so it carries no package prefix; errors.Is(err, ErrRejected)
// still matches.
type rejection struct{ msg string }

func (e *rejection) Error() string        { return e.msg }
func (e *rejection) Is(target error) bool { return target == ErrRejected }

// rejectLine rejects the batch because of the directive on line n.
func rejectLine(n int, format string, a ...any) error {
	return &rejection{fmt.Sprintf("directive line %d: %s; no directives applied", n, fmt.Sprintf(format, a...))}
}

// rejectAll rejects the batch for a reason that belongs to no single line.
func rejectAll(format string, a ...any) error {
	return &rejection{fmt.Sprintf("%s; no directives applied", fmt.Sprintf(format, a...))}
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// deniedNames are shell-control variables an add-on must never export or unset
// (T-01-09, assumption A9): they change how the shell parses, finds commands or
// reports state, or are read-only or tied to another variable in some shell. An
// export of a read-only name prints a shell error but lets the rest of the
// batch run, which would break the all-or-nothing guarantee (D-14), so the
// read-only names are denied up front. The zsh arrays are tied to an uppercase
// twin (path/PATH, fpath/FPATH, ...): both spellings are listed, because
// denying one would be trivially bypassed with the other. The read-only set
// was probed in the bash, zsh and fish of every test lane.
var deniedNames = map[string]bool{
	"PATH": true, "IFS": true, "PWD": true, "OLDPWD": true,
	"SHELLOPTS": true, "BASHOPTS": true, "BASH_ENV": true, "ENV": true,
	"PS4": true, "PROMPT_COMMAND": true,
	// zsh arrays and their tied scalars.
	"path": true, "fpath": true, "cdpath": true, "manpath": true,
	"module_path": true, "mailpath": true, "psvar": true,
	"FPATH": true, "CDPATH": true, "MANPATH": true,
	"MODULE_PATH": true, "MAILPATH": true, "PSVAR": true,
	// Read-only (or id-changing) in bash and zsh.
	"UID": true, "EUID": true, "PPID": true, "ARGC": true, "HISTCMD": true,
	"LINENO": true, "RANDOM": true, "SECONDS": true, "BASHPID": true,
	// fish.
	"status": true, "pipestatus": true, "status_generation": true,
	"version": true, "hostname": true, "history": true, "umask": true,
	"last_pid": true, "fish_pid": true, "FISH_VERSION": true,
	"SHLVL": true, "_": true,
}

// coreNames are the protocol environment variables the core owns (the
// pkg/protocol contract). They are denied before the namespace check: an add-on
// whose name makes MW_<ADDON>_ a prefix of one of them (state -> MW_STATE_DIR,
// cache -> MW_CACHE_DIR, addon -> MW_ADDON_DIR, command -> MW_COMMAND_ID, core ->
// MW_CORE_VERSION, ...) must still not be able to export or unset it (T-01-09).
var coreNames = map[string]bool{
	protocol.EnvProtocol: true, protocol.EnvCore: true, protocol.EnvCoreVersion: true,
	protocol.EnvAddon: true, protocol.EnvCommandID: true, protocol.EnvShell: true,
	protocol.EnvConfigDir: true, protocol.EnvStateDir: true, protocol.EnvCacheDir: true,
	protocol.EnvAddonDir: true, protocol.EnvAddonConfig: true, protocol.EnvDirectives: true,
	protocol.EnvDirectiveFile: true, protocol.EnvDisable: true, protocol.EnvAddonSettings: true,
	// The query depth guard: an add-on named query owns MW_QUERY_ and must still
	// not clear it (T-02-17).
	protocol.EnvQueryDepth: true,
	// The event depth guard: an add-on named event owns MW_EVENT_ and must still
	// not clear it, or a handler could make notify call it again.
	protocol.EnvEventDepth: true,
	// The lifecycle contract's descriptors, the bundle password and the doctor
	// online flag: an add-on named request, result, bundle or doctor owns the
	// matching MW_ prefix and must still not export or unset them.
	protocol.EnvRequestFD: true, protocol.EnvResultFD: true, protocol.EnvBundlePassword: true,
	protocol.EnvDoctorOnline: true,
	// The names and symbols channels (Phase 03.2): an add-on named command owns
	// MW_COMMAND_ (a prefix of MW_COMMAND_NAMES, as it already is of MW_COMMAND_ID)
	// and one named ui owns MW_UI_; neither may export or unset the core's value.
	protocol.EnvCommandNames: true, protocol.EnvUI: true,
}

var deniedPrefixes = []string{"BASH_", "fish_", "__mw_"}

// checkEnvName applies the env-name policy for export and unset. Every name that
// starts with MW_ belongs to the core or to an add-on's own namespace: it is
// denied unless it starts with MW_<ADDON>_ for the add-on that emitted it, so
// per-terminal add-on state (D-01) stays legal. The explicit coreNames list is
// checked first, so a core name (MW_DIRECTIVE_FILE, MW_DISABLE, MW_CONFIG_DIR,
// MW_STATE_DIR, ...) is denied even for an add-on whose namespace is a prefix of
// it. With no add-on name, every MW_ name is denied.
func checkEnvName(name, addon string) error {
	if !envName.MatchString(name) {
		return fmt.Errorf("invalid environment variable name %q", name)
	}
	if deniedNames[name] {
		return fmt.Errorf("environment variable %s is reserved for the shell", name)
	}
	if coreNames[name] {
		return fmt.Errorf("environment variable %s is reserved for my-workspace", name)
	}
	for _, p := range deniedPrefixes {
		if strings.HasPrefix(name, p) {
			return fmt.Errorf("environment variable %s is reserved for the shell (prefix %s)", name, p)
		}
	}
	if strings.HasPrefix(name, "MW_") {
		if addon == "" {
			return fmt.Errorf("environment variable %s is reserved for my-workspace", name)
		}
		ns := "MW_" + strings.ToUpper(strings.ReplaceAll(addon, "-", "_")) + "_"
		if !strings.HasPrefix(name, ns) {
			return fmt.Errorf("environment variable %s is outside the %s namespace of add-on %q", name, ns, addon)
		}
	}
	return nil
}

func hasNUL(s string) bool { return strings.ContainsRune(s, 0) }

// Parse reads JSON lines. Blank lines are ignored and unknown fields are an
// error. Input over 1 MiB or over 1000 non-blank lines is rejected whole, and
// every error names the 1-based line it concerns.
func Parse(r io.Reader) ([]protocol.Directive, error) {
	ds, _, err := parseLines(r)
	return ds, err
}

// parseLines is Parse plus the 1-based source line of each directive, which
// Finalize feeds to validation so errors point at the add-on's real line.
func parseLines(r io.Reader) ([]protocol.Directive, []int, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, nil, rejectAll("read directives: %v", err)
	}
	if len(data) > maxBytes {
		return nil, nil, rejectAll("directive file is larger than %d bytes", maxBytes)
	}
	var (
		out   []protocol.Directive
		lines []int
	)
	for i, raw := range bytes.Split(data, []byte("\n")) {
		n := i + 1
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		if len(out) >= maxLines {
			return nil, nil, rejectLine(n, "more than %d directives", maxLines)
		}
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		var d protocol.Directive
		if err := dec.Decode(&d); err != nil {
			return nil, nil, rejectLine(n, "invalid directive: %v", err)
		}
		if dec.More() {
			return nil, nil, rejectLine(n, "trailing data after the directive")
		}
		out = append(out, d)
		lines = append(lines, n)
	}
	return out, lines, nil
}

// validPathOp reports why p cannot be a PATH entry, or "" when it can.
func validPathOp(p string) string {
	switch {
	case p == "":
		return "path is empty"
	case p[0] != '/':
		return fmt.Sprintf("path %q is not absolute", p)
	case strings.Contains(p, ":"):
		return fmt.Sprintf("path %q contains a colon", p)
	}
	return ""
}

// Validate checks the whole batch for the add-on addon, in the given context.
// The first problem rejects everything, and the error reads
// "directive line N: <reason>; no directives applied" (N is the directive's
// position in ds; Finalize reports real file lines).
func Validate(ds []protocol.Directive, ctx Context, addon string) error {
	lines := make([]int, len(ds))
	for i := range lines {
		lines[i] = i + 1
	}
	return validate(ds, lines, ctx, addon)
}

func validate(ds []protocol.Directive, lines []int, ctx Context, addon string) error {
	if len(ds) > maxLines {
		return rejectAll("%d directives, more than the %d allowed", len(ds), maxLines)
	}
	size := 0
	for _, d := range ds {
		size += len(d.Op) + len(d.Path) + len(d.Name) + 32
		if d.Value != nil {
			size += len(*d.Value)
		}
	}
	if size > maxBytes {
		return rejectAll("directive data is larger than %d bytes", maxBytes)
	}
	for i, d := range ds {
		n := lines[i]
		if hasNUL(d.Op) || hasNUL(d.Path) || hasNUL(d.Name) || (d.Value != nil && hasNUL(*d.Value)) {
			return rejectLine(n, "NUL byte in a field")
		}
		switch d.Op {
		case protocol.OpCd:
			if ctx == ContextInit {
				return rejectLine(n, "cd is not allowed at shell start")
			}
			if d.Path == "" || d.Path[0] != '/' {
				return rejectLine(n, "cd path %q is not absolute", d.Path)
			}
			info, err := os.Stat(d.Path)
			if err != nil || !info.IsDir() {
				return rejectLine(n, "cd target %q is not an existing directory", d.Path)
			}
		case protocol.OpExport:
			if err := checkEnvName(d.Name, addon); err != nil {
				return rejectLine(n, "%v", err)
			}
			if d.Value == nil {
				return rejectLine(n, "export %s has no value", d.Name)
			}
		case protocol.OpUnset:
			if err := checkEnvName(d.Name, addon); err != nil {
				return rejectLine(n, "%v", err)
			}
			if d.Path != "" || d.Value != nil {
				return rejectLine(n, "unset %s takes no path or value", d.Name)
			}
		case protocol.OpPathPrepend, protocol.OpPathRemove:
			if d.Op == protocol.OpPathRemove && ctx == ContextInit {
				return rejectLine(n, "path_remove is not allowed at shell start (init text may be replayed)")
			}
			if why := validPathOp(d.Path); why != "" {
				return rejectLine(n, "%s: %s", d.Op, why)
			}
			if d.Name != "" || d.Value != nil {
				return rejectLine(n, "%s takes only a path", d.Op)
			}
		default:
			return rejectLine(n, "unknown op %q", d.Op)
		}
	}
	return nil
}

// foldPath applies the PATH ops in input order to the entries of the PATH the
// core inherited from the live shell. A prepend is a no-op when that exact entry
// is present and otherwise puts it in front; a remove drops every exact match.
// All other entries, empty ones included, are kept verbatim.
func foldPath(entries []string, ops []protocol.Directive) []string {
	out := slices.Clone(entries)
	for _, d := range ops {
		switch d.Op {
		case protocol.OpPathPrepend:
			if !slices.Contains(out, d.Path) {
				out = append([]string{d.Path}, out...)
			}
		case protocol.OpPathRemove:
			out = slices.DeleteFunc(out, func(e string) bool { return e == d.Path })
		}
	}
	return out
}

func isPathOp(op string) bool { return op == protocol.OpPathPrepend || op == protocol.OpPathRemove }

// RenderAll renders the directives in input order through the dialect. It
// validates first, so a batch that fails validation renders nothing. It
// validates without an add-on name, so every MW_ variable is refused; use
// RenderAllFor for an add-on's own batch.
func RenderAll(sh dialect.Shell, ds []protocol.Directive, ctx Context, getenv func(string) string) (string, error) {
	return RenderAllFor(sh, "", ds, ctx, getenv)
}

// RenderAllFor is RenderAll for the directives of the named add-on: validation
// applies that add-on's MW_<ADDON>_ namespace.
//
// In ContextRun the PATH ops are folded in Go over getenv("PATH") (the PATH the
// core inherited from the live shell) into ONE PATH assignment, emitted where
// the first PATH op stood; every other directive keeps its place. In
// ContextInit each path_prepend renders as the shell-side idempotent form
// instead, because init text can be replayed later and a Go-computed snapshot
// would then be stale.
func RenderAllFor(sh dialect.Shell, addon string, ds []protocol.Directive, ctx Context, getenv func(string) string) (string, error) {
	lines := make([]int, len(ds))
	for i := range lines {
		lines[i] = i + 1
	}
	return renderAll(sh, addon, ds, lines, ctx, getenv)
}

func renderAll(sh dialect.Shell, addon string, ds []protocol.Directive, lines []int, ctx Context, getenv func(string) string) (string, error) {
	if err := validate(ds, lines, ctx, addon); err != nil {
		return "", err
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	var pathOps []protocol.Directive
	for _, d := range ds {
		if isPathOp(d.Op) {
			pathOps = append(pathOps, d)
		}
	}
	var b strings.Builder
	pathDone := false
	for i, d := range ds {
		var (
			s   string
			err error
		)
		switch d.Op {
		case protocol.OpCd:
			s, err = sh.RenderCd(d.Path)
		case protocol.OpExport:
			s, err = sh.RenderExport(d.Name, *d.Value)
		case protocol.OpUnset:
			s, err = sh.RenderUnset(d.Name)
		case protocol.OpPathPrepend, protocol.OpPathRemove:
			if ctx == ContextInit {
				s, err = sh.RenderPathPrepend(d.Path)
			} else if !pathDone {
				pathDone = true
				s, err = sh.RenderPathSet(foldPath(splitPath(getenv("PATH")), pathOps))
			}
		}
		if err != nil {
			return "", rejectLine(lines[i], "render %s: %v", d.Op, err)
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

// splitPath splits a PATH value into entries; an empty PATH has none.
func splitPath(p string) []string {
	if p == "" {
		return nil
	}
	return strings.Split(p, ":")
}

// euid is the effective uid the shell directive file must belong to; a variable
// so tests can simulate a file owned by someone else.
var euid = os.Geteuid

// checkShellFile requires the shell-facing file to be what the shell function's
// mktemp made: a regular file (never a symlink, directory or device), owned by
// the caller, and still empty. The checks keep a mistaken or hostile
// MW_DIRECTIVE_FILE (say ~/.bashrc, or a link to it) from ever being overwritten
// (T-01-11).
func checkShellFile(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("shell directive file is not a regular file (mode %s)", info.Mode())
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != euid() {
		return fmt.Errorf("shell directive file is owned by uid %d, not by the caller (uid %d)", st.Uid, euid())
	}
	if info.Size() != 0 {
		return fmt.Errorf("shell directive file is not empty (%d bytes)", info.Size())
	}
	return nil
}

// Finalize reads the add-on's directive file, parses, validates and renders it,
// then writes the text into shellFile (the function's mktemp file). It returns
// the number of directives parsed. Every validation failure matches ErrRejected
// and leaves shellFile untouched. An unsafe shellFile (see checkShellFile) is a
// different failure: it does not match ErrRejected, so run reports a write
// failure, and nothing is written. The file is never truncated.
func Finalize(addonFile, shellFile string, sh dialect.Shell, addon string) (int, error) {
	pre, err := os.Lstat(shellFile)
	if err != nil {
		return 0, fmt.Errorf("shell directive file: %w", err)
	}
	if err := checkShellFile(pre); err != nil {
		return 0, err
	}
	f, err := os.Open(addonFile)
	if err != nil {
		return 0, fmt.Errorf("open directives: %w", err)
	}
	ds, lines, perr := parseLines(f)
	_ = f.Close()
	if perr != nil {
		return 0, perr
	}
	if len(ds) == 0 {
		return 0, nil
	}
	text, err := renderAll(sh, addon, ds, lines, ContextRun, os.Getenv)
	if err != nil {
		return len(ds), err
	}
	out, err := os.OpenFile(shellFile, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return len(ds), fmt.Errorf("open shell directive file: %w", err)
	}
	post, err := out.Stat()
	if err == nil {
		if !os.SameFile(pre, post) {
			err = errors.New("shell directive file changed while it was being opened")
		} else {
			err = checkShellFile(post)
		}
	}
	if err != nil {
		_ = out.Close()
		return len(ds), err
	}
	_, werr := io.WriteString(out, text)
	cerr := out.Close()
	if werr != nil {
		return len(ds), fmt.Errorf("write shell directive file: %w", werr)
	}
	if cerr != nil {
		return len(ds), fmt.Errorf("write shell directive file: %w", cerr)
	}
	return len(ds), nil
}
