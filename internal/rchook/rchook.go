// Package rchook is the only code that edits a user's shell rc file. The core
// owns every byte it writes there; add-ons never touch rc files (D-14).
//
// The hook is one marker-delimited block holding the documented init line. The
// pure transforms Compute and ComputeRemove decide the new file content and copy
// every byte outside the block unchanged (D-14.3); Preview shows the exact
// change; Apply saves the old bytes into the backup session and writes the new
// file atomically. The locked read-modify-write helper of fsutil is not used
// here: it leaves a sibling lock file next to the rc file (Pitfall 1).
package rchook

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"my-workspace/internal/backup"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
)

// The markers are written into users' rc files. Changing them later means
// recognising the old ones forever, so they are fixed here.
const BeginMarker = "# >>> my-workspace >>>"

// EndMarker closes the block.
const EndMarker = "# <<< my-workspace <<<"

// ManagedComment is the second line of the block.
const ManagedComment = "# Managed by \"my-workspace hook install\"; edits inside this block are replaced."

// maxRC caps the size of an rc file the hook reads (1 MiB).
const maxRC = 1 << 20

// coreName is the command the block calls when PATH finds this very binary.
const coreName = "my-workspace"

// Action is what a plan does to the rc file.
type Action int

const (
	// Insert appends a new block.
	Insert Action = iota
	// Replace rewrites a stale block in place (and drops duplicate blocks).
	Replace
	// Unchanged means the block is already exactly right.
	Unchanged
	// Remove deletes the block.
	Remove
	// Absent means there is no block to remove.
	Absent
	// Unmanaged means a hand-written init line outside any block already hooks
	// the shell; the file is left alone.
	Unmanaged
	// Conflict means a marker has no partner; the file is left alone.
	Conflict
)

// String names the action for messages and tests.
func (a Action) String() string {
	switch a {
	case Insert:
		return "insert"
	case Replace:
		return "replace"
	case Unchanged:
		return "unchanged"
	case Remove:
		return "remove"
	case Absent:
		return "absent"
	case Unmanaged:
		return "unmanaged"
	case Conflict:
		return "conflict"
	}
	return fmt.Sprintf("action(%d)", int(a))
}

// Changes reports whether applying a plan with this action writes the file.
func (a Action) Changes() bool { return a == Insert || a == Replace || a == Remove }

// ErrUnterminated is wrapped by the error of a file whose markers do not pair
// up (a begin without an end, an end without a begin, or nested blocks).
var ErrUnterminated = errors.New("unterminated my-workspace block")

// TargetFor is the rc file the hook of sh lives in: $HOME/.bashrc for bash,
// $ZDOTDIR/.zshrc (when ZDOTDIR is an absolute path, else $HOME/.zshrc) for zsh,
// and $XDG_CONFIG_HOME/fish/config.fish (when absolute, else
// $HOME/.config/fish/config.fish) for fish. fish gets config.fish, not conf.d:
// conf.d runs before config.fish has set PATH (A2). An empty or relative HOME is
// an error.
func TargetFor(sh dialect.Shell, getenv func(string) string) (string, error) {
	home := getenv("HOME")
	if home == "" {
		return "", errors.New("HOME is not set")
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("HOME %q is not an absolute path", home)
	}
	switch sh {
	case dialect.Bash:
		return filepath.Join(home, ".bashrc"), nil
	case dialect.Zsh:
		if z := getenv("ZDOTDIR"); z != "" && filepath.IsAbs(z) {
			return filepath.Join(z, ".zshrc"), nil
		}
		return filepath.Join(home, ".zshrc"), nil
	case dialect.Fish:
		if x := getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
			return filepath.Join(x, "fish", "config.fish"), nil
		}
		return filepath.Join(home, ".config", "fish", "config.fish"), nil
	}
	return "", fmt.Errorf("unsupported shell %q", string(sh))
}

// CoreRef is how the block names the core (A4). When PATH, searched in its
// absolute non-empty entries in order, finds a `my-workspace` that is the same
// file as corePath, the bare name is enough. Otherwise the block calls the core
// by its absolute path, quoted for sh by the one quoting site (T-03-22).
func CoreRef(sh dialect.Shell, corePath string, getenv func(string) string) (string, error) {
	if !filepath.IsAbs(corePath) {
		return "", fmt.Errorf("core path %q is not absolute", corePath)
	}
	want, err := filepath.EvalSymlinks(corePath)
	if err != nil {
		want = filepath.Clean(corePath)
	}
	for _, dir := range strings.Split(getenv("PATH"), ":") {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cand := filepath.Join(dir, coreName)
		fi, err := os.Stat(cand)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		// The first match is the one a shell would run; later ones are shadowed.
		if got, err := filepath.EvalSymlinks(cand); err == nil && got == want {
			return coreName, nil
		}
		break
	}
	return sh.Quote(corePath)
}

// Block is the text written into the rc file, every line ending in "\n": the
// begin marker, the managed comment, the init line and the end marker. ref is
// the CoreRef.
func Block(sh dialect.Shell, coreRef string) string {
	var init string
	if sh == dialect.Fish {
		init = coreRef + " init fish | source"
	} else {
		init = "eval \"$(" + coreRef + " init " + string(sh) + ")\""
	}
	return BeginMarker + "\n" + ManagedComment + "\n" + init + "\n" + EndMarker + "\n"
}

// handLine matches a hand-written init line; comments are skipped before it is
// tried.
var handLine = regexp.MustCompile(`my-workspace\S*\s+init\s+(bash|zsh|fish)\b`)

// span is one block: the 0-based index of its begin line and of its end line.
type span struct{ begin, end int }

// splitLines splits data after every "\n"; the last element has no newline when
// the data does not end with one. An empty file has no lines.
func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// content is a line without its line ending.
func content(line string) string {
	line = strings.TrimSuffix(line, "\n")
	return strings.TrimSuffix(line, "\r")
}

func isBlank(line string) bool { return strings.TrimSpace(line) == "" }

// scan finds the blocks. A marker is a line whose content is exactly the marker.
// The markers must alternate begin, end, begin, end; anything else is a conflict
// and the 1-based line of the offending marker is returned.
func scan(lines []string) (blocks []span, conflictLine int) {
	open := -1
	for i, l := range lines {
		switch content(l) {
		case BeginMarker:
			if open >= 0 {
				return nil, i + 1
			}
			open = i
		case EndMarker:
			if open < 0 {
				return nil, i + 1
			}
			blocks = append(blocks, span{open, i})
			open = -1
		}
	}
	if open >= 0 {
		return nil, open + 1
	}
	return blocks, 0
}

// eolOf is the line ending the file uses: "\r\n" when its first line ends that
// way, else "\n".
func eolOf(data []byte) string {
	if i := bytes.IndexByte(data, '\n'); i > 0 && data[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// withEOL returns the block's lines ending in eol.
func withEOL(block, eol string) []string {
	var out []string
	for _, l := range splitLines([]byte(block)) {
		out = append(out, content(l)+eol)
	}
	return out
}

// Compute is the pure transform behind `hook install`: given the old rc bytes
// and the block to hold it returns the new bytes, what happened and a 1-based
// line (of the existing block, the hand-written line or the unmatched marker; 0
// for an insert). Every byte outside the replaced block is copied unchanged.
func Compute(old []byte, block string) (next []byte, act Action, line int, err error) {
	lines := splitLines(old)
	blocks, bad := scan(lines)
	if bad > 0 {
		return old, Conflict, bad, ErrUnterminated
	}
	if len(blocks) == 0 {
		for i, l := range lines {
			c := strings.TrimSpace(content(l))
			if strings.HasPrefix(c, "#") {
				continue
			}
			if handLine.MatchString(c) {
				return old, Unmanaged, i + 1, nil
			}
		}
		eol := eolOf(old)
		var b bytes.Buffer
		b.Write(old)
		if len(old) > 0 {
			if !bytes.HasSuffix(old, []byte("\n")) {
				b.WriteString("\n")
			}
			if !isBlank(lines[len(lines)-1]) {
				b.WriteString(eol)
			}
		}
		for _, l := range withEOL(block, eol) {
			b.WriteString(l)
		}
		return b.Bytes(), Insert, 0, nil
	}

	first := blocks[0]
	want := splitLines([]byte(block))
	if len(blocks) == 1 && first.end-first.begin+1 == len(want) {
		same := true
		for i, w := range want {
			if content(lines[first.begin+i]) != content(w) {
				same = false
				break
			}
		}
		if same {
			return old, Unchanged, first.begin + 1, nil
		}
	}
	eol := "\n"
	if strings.HasSuffix(lines[first.begin], "\r\n") {
		eol = "\r\n"
	}
	var b bytes.Buffer
	for i := 0; i < len(lines); i++ {
		switch {
		case i == first.begin:
			for _, l := range withEOL(block, eol) {
				b.WriteString(l)
			}
			i = first.end
		case inOtherBlock(blocks[1:], i):
			// a duplicate block is dropped
		default:
			b.WriteString(lines[i])
		}
	}
	return b.Bytes(), Replace, first.begin + 1, nil
}

func inOtherBlock(blocks []span, i int) bool {
	for _, s := range blocks {
		if i >= s.begin && i <= s.end {
			return true
		}
	}
	return false
}

// removedLines lists the 0-based line indexes `hook remove` deletes: every line
// of every block and, when the line right before the first begin marker is
// blank, that one line.
func removedLines(lines []string, blocks []span) map[int]bool {
	del := map[int]bool{}
	for _, s := range blocks {
		for i := s.begin; i <= s.end; i++ {
			del[i] = true
		}
	}
	if len(blocks) > 0 {
		if b := blocks[0].begin; b > 0 && isBlank(lines[b-1]) {
			del[b-1] = true
		}
	}
	return del
}

// ComputeRemove is the pure transform behind `hook remove`: it deletes every
// block and the one blank line the install put before the first of them. A file
// without a block is Absent. A file whose markers do not pair up is a Conflict
// and left alone.
//
// For a file that ended in "\n" and whose last line was not blank,
// ComputeRemove(Compute(x)) == x. A file that already ended in a blank line gets
// no second separator on install, so remove cannot tell that blank line from one
// it added and takes it away with the block.
func ComputeRemove(old []byte) (next []byte, act Action, err error) {
	lines := splitLines(old)
	blocks, bad := scan(lines)
	if bad > 0 {
		return old, Conflict, ErrUnterminated
	}
	if len(blocks) == 0 {
		return old, Absent, nil
	}
	del := removedLines(lines, blocks)
	var b bytes.Buffer
	for i, l := range lines {
		if !del[i] {
			b.WriteString(l)
		}
	}
	return b.Bytes(), Remove, nil
}

// Plan is one rc file's computed change.
type Plan struct {
	Shell dialect.Shell
	// Path is the rc file as the shell finds it; Resolved is where a write
	// lands (the target of a symlink, which is kept).
	Path, Resolved string
	Old, New       []byte
	Action         Action
	Line           int
	Mode           os.FileMode
}

// PlanInstall computes the change `hook install` makes for sh: the block that
// calls the core at corePath (CoreRef), merged into the shell's rc file.
func PlanInstall(sh dialect.Shell, corePath string, getenv func(string) string) (Plan, error) {
	ref, err := CoreRef(sh, corePath, getenv)
	if err != nil {
		return Plan{}, err
	}
	p, err := load(sh, getenv)
	if err != nil {
		return p, err
	}
	p.New, p.Action, p.Line, err = Compute(p.Old, Block(sh, ref))
	if err != nil {
		return p, fmt.Errorf("%w in %s; not touching it", err, p.Path)
	}
	return p, nil
}

// PlanRemove computes the change `hook remove` makes for sh.
func PlanRemove(sh dialect.Shell, getenv func(string) string) (Plan, error) {
	p, err := load(sh, getenv)
	if err != nil {
		return p, err
	}
	p.New, p.Action, err = ComputeRemove(p.Old)
	if err != nil {
		return p, fmt.Errorf("%w in %s; not touching it", err, p.Path)
	}
	return p, nil
}

// load reads the rc file of sh into a Plan with Old, Resolved and Mode set. A
// missing file is empty with mode 0644; anything that is not a regular file the
// user owns is refused.
func load(sh dialect.Shell, getenv func(string) string) (Plan, error) {
	path, err := TargetFor(sh, getenv)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Shell: sh, Path: path, Mode: 0o644}
	if p.Resolved, err = fsutil.ResolveForWrite(path); err != nil {
		return p, fmt.Errorf("%s: %w", path, err)
	}
	fi, err := os.Lstat(p.Resolved)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return p, nil
	case err != nil:
		return p, fmt.Errorf("%s: %w", path, err)
	}
	st, _ := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || st == nil || int64(st.Uid) != int64(os.Geteuid()) {
		return p, fmt.Errorf("%s is not a regular file you own; not touching it", path)
	}
	if p.Old, err = fsutil.ReadOwnedRegular(p.Resolved, maxRC); err != nil {
		return p, fmt.Errorf("read %s: %w", path, err)
	}
	p.Mode = fi.Mode().Perm()
	return p, nil
}

// Status is what doctor and import ask about one shell's rc file.
type Status struct {
	Shell dialect.Shell
	Path  string
	// Installed: the file hooks my-workspace, by a managed block or by a
	// hand-written line. Managed: it is a managed block. Stale: the managed block
	// differs from the block for the current core location.
	Installed, Managed, Stale bool
	Line                      int
}

// Detect reports whether the rc file of sh already hooks the core at corePath.
// A file with a broken block is an error naming it.
func Detect(sh dialect.Shell, corePath string, getenv func(string) string) (Status, error) {
	p, err := PlanInstall(sh, corePath, getenv)
	st := Status{Shell: sh, Path: p.Path}
	if err != nil {
		return st, err
	}
	switch p.Action {
	case Unchanged:
		st.Installed, st.Managed, st.Line = true, true, p.Line
	case Replace:
		st.Installed, st.Managed, st.Stale, st.Line = true, true, true, p.Line
	case Unmanaged:
		st.Installed, st.Line = true, p.Line
	}
	return st, nil
}

// collapse shows path with the home directory as ~.
func collapse(path, home string) string {
	if home != "" && strings.HasPrefix(path, home+"/") {
		return "~/" + strings.TrimPrefix(path, home+"/")
	}
	return path
}

// Preview writes the exact change a plan makes: `--- <path>` and then the lines
// that go (`- `) and the lines that come (`+ `). Plans that change nothing print
// one sentence instead.
func Preview(w io.Writer, p Plan, home string) {
	path := collapse(p.Path, home)
	switch p.Action {
	case Unchanged:
		fmt.Fprintf(w, "%s: already up to date\n", path)
		return
	case Unmanaged:
		fmt.Fprintf(w, "already hooked by line %d of %s (not managed by hook install)\n", p.Line, path)
		return
	case Absent:
		fmt.Fprintf(w, "%s: no my-workspace block to remove\n", path)
		return
	case Conflict:
		return
	}
	fmt.Fprintf(w, "--- %s\n", path)
	lines := splitLines(p.Old)
	blocks, _ := scan(lines)
	minus := func() {
		del := removedLines(lines, blocks)
		for i, l := range lines {
			if del[i] {
				fmt.Fprintf(w, "- %s\n", content(l))
			}
		}
	}
	switch p.Action {
	case Insert:
		added := p.New[len(p.Old):]
		if len(p.Old) > 0 && !bytes.HasSuffix(p.Old, []byte("\n")) {
			// the first added byte only ends the file's last line
			added = bytes.TrimPrefix(added, []byte("\n"))
		}
		for _, l := range splitLines(added) {
			fmt.Fprintf(w, "+ %s\n", content(l))
		}
	case Replace:
		for _, s := range blocks {
			for i := s.begin; i <= s.end; i++ {
				fmt.Fprintf(w, "- %s\n", content(lines[i]))
			}
		}
		newLines := splitLines(p.New)
		newBlocks, _ := scan(newLines)
		for _, s := range newBlocks {
			for i := s.begin; i <= s.end; i++ {
				fmt.Fprintf(w, "+ %s\n", content(newLines[i]))
			}
		}
	case Remove:
		minus()
	}
}

// Apply writes a plan. It saves the old bytes into the backup session first
// (<session>/rc/<shell>/<file name>), creates the parent directory when it is
// missing (0755: the fish config directory), and replaces the file atomically at
// its resolved path with its own mode. A file that changed since the plan was
// made is not touched. Plans that change nothing do nothing.
func Apply(p Plan, s *backup.Session) error {
	if !p.Action.Changes() {
		return nil
	}
	cur, err := fsutil.ReadResolved(p.Path, maxRC)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cur = nil
	case err != nil:
		return fmt.Errorf("read %s: %w", p.Path, err)
	}
	if !bytes.Equal(cur, p.Old) {
		return fmt.Errorf("%s changed since the preview; not touching it", p.Path)
	}
	if len(p.Old) > 0 && s != nil {
		if _, err := s.Save(p.Resolved, "rc/"+string(p.Shell)+"/"+filepath.Base(p.Path)); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(p.Resolved), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(p.Resolved), err)
	}
	if err := fsutil.WriteFileAtomic(p.Resolved, p.New, p.Mode); err != nil {
		return fmt.Errorf("write %s: %w", p.Path, err)
	}
	return nil
}
