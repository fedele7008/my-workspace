// Package shelltest drives real interactive shells through a pty inside the
// Docker test lanes. Nothing here may run against the developer's host: every
// entry point goes through RequireContainer first.
package shelltest

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

const (
	containerSentinel = "/opt/mw/CONTAINER"
	stepTimeout       = 10 * time.Second
)

// Shell names a shell under test.
type Shell string

const (
	Bash Shell = "bash"
	Zsh  Shell = "zsh"
	Fish Shell = "fish"
)

// Mode is how the shell is started.
type Mode int

const (
	// Interactive is a long-lived interactive shell that reads the interactive rc.
	Interactive Mode = iota
	// Login is a long-lived interactive login shell (-l -i): bash reads
	// .bash_profile (which sources .bashrc), zsh reads .zprofile then .zshrc, and
	// fish reads config.fish.
	Login
	// NonInteractive runs every Run call in a fresh `<shell> -c` process that reads
	// the rc through the shell's non-interactive hook (BASH_ENV for bash, .zshenv
	// for zsh, config.fish for fish). Nothing persists between Run calls: use
	// RunEnv to observe the environment a command leaves behind.
	NonInteractive
)

// String is the subtest and report name of the mode.
func (m Mode) String() string {
	switch m {
	case Interactive:
		return "interactive"
	case Login:
		return "login"
	case NonInteractive:
		return "noninteractive"
	}
	return "mode" + strconv.Itoa(int(m))
}

// RequireContainer guards every shell test. Outside a lane (no sentinel) it
// skips, or fails when MW_REQUIRE_CONTAINER=1. Inside a lane it fails when the
// euid is 0 or HOME is not under /home/tester or /tmp, so a mis-launched run can
// never reach a real rc file.
func RequireContainer(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(containerSentinel); err != nil {
		if os.Getenv("MW_REQUIRE_CONTAINER") == "1" {
			t.Fatalf("MW_REQUIRE_CONTAINER=1 but container sentinel %s is missing: %v", containerSentinel, err)
		}
		t.Skipf("not in a test lane (%s missing); run make test-docker", containerSentinel)
	}
	if os.Geteuid() == 0 {
		t.Fatalf("refusing to run shell tests as root (euid 0)")
	}
	home := os.Getenv("HOME")
	if !under(home, "/home/tester") && !under(home, "/tmp") {
		t.Fatalf("refusing to run shell tests: HOME=%q is outside /home/tester and /tmp", home)
	}
}

// laneFile names the lane the image was built for (min, fish31 or latest).
const laneFile = "/opt/mw/LANE"

// Lane returns the name of the lane this process runs in, read from the image's
// lane file, or "" when there is none (a host run).
func Lane() string {
	b, err := os.ReadFile(laneFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// under reports whether p is dir itself or a path below it (boundary-safe).
func under(p, dir string) bool {
	if p == "" || !filepath.IsAbs(p) {
		return false
	}
	p = filepath.Clean(p)
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// Home is a fresh, isolated HOME for one test.
type Home struct {
	t   *testing.T
	Dir string
	env []string
}

// NewHome creates a fresh directory under the lane HOME with the config dir,
// a work/ directory and the output/state directories the harness needs.
func NewHome(t *testing.T) *Home {
	t.Helper()
	RequireContainer(t)
	dir, err := os.MkdirTemp(os.Getenv("HOME"), "mwhome-")
	if err != nil {
		t.Fatalf("create test home: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, rel := range []string{".config/my-workspace", ".cache", ".local/state", "work", "out", "z"} {
		if err := os.MkdirAll(filepath.Join(dir, rel), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
	}
	return &Home{t: t, Dir: dir}
}

// Path returns the absolute path of rel inside the test home.
func (h *Home) Path(rel string) string { return filepath.Join(h.Dir, rel) }

// WriteFile writes content to rel inside the test home, creating directories.
func (h *Home) WriteFile(rel, content string) {
	h.t.Helper()
	p := h.Path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		h.t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		h.t.Fatalf("write %s: %v", rel, err)
	}
}

// WriteConfig writes the core's config.yaml.
func (h *Home) WriteConfig(yaml string) { h.WriteFile(".config/my-workspace/config.yaml", yaml) }

// Env is the explicit environment for every process started in this home. It
// is never inherited from the test process (Pitfall 9).
func (h *Home) Env() []string {
	return []string{
		"HOME=" + h.Dir,
		"PATH=/opt/mw/bin:/usr/local/bin:/usr/bin:/bin",
		"TERM=dumb",
		"LANG=C.UTF-8",
		"XDG_CONFIG_HOME=" + h.Path(".config"),
		"XDG_CACHE_HOME=" + h.Path(".cache"),
		"XDG_STATE_HOME=" + h.Path(".local/state"),
		"MW_ADDON_DIR=/opt/mw/addons",
		"ZDOTDIR=" + h.Path("z"),
		"MW_OUT=" + h.Path("out"),
	}
}

// StartOpts customises a session. RCPrelude runs before the documented init
// line, RCPostlude after it. ExtraEnv entries replace base entries of the same
// name (and are appended when the name is new). KeepRC starts the shell from the
// rc file the home already holds: Start then writes no rc file at all (.bashrc,
// z/.zshrc, z/.zshenv, config.fish), only the bash login .bash_profile.
type StartOpts struct {
	RCPrelude, RCPostlude string
	ExtraEnv              []string
	KeepRC                bool
}

// Result is the outcome of one Run step. Env is filled by RunEnv: one entry per
// requested name, nil when the variable was unset after the command.
type Result struct {
	RC  int
	PWD string
	Env map[string]*string
}

// Session is a live shell in a pty (Interactive, Login) or a recipe for fresh
// one-shot shells (NonInteractive).
type Session struct {
	t    *testing.T
	h    *Home
	sh   Shell
	mode Mode
	env  []string
	// oneShot is the argv prefix of a NonInteractive Run, to which the command
	// line is appended.
	oneShot []string

	f    *os.File
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once

	mu   sync.Mutex
	buf  bytes.Buffer
	step int
}

// mergeEnv returns base with every entry of extra replacing a same-named base
// entry, or appended when the name is new.
func mergeEnv(base, extra []string) []string {
	out := append([]string(nil), base...)
	for _, e := range extra {
		name, _, _ := strings.Cut(e, "=")
		replaced := false
		for i, b := range out {
			if bn, _, _ := strings.Cut(b, "="); bn == name {
				out[i] = e
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, e)
		}
	}
	return out
}

func envValue(env []string, name string) string {
	for _, e := range env {
		if n, v, _ := strings.Cut(e, "="); n == name {
			return v
		}
	}
	return ""
}

// rcText is the rc body for a shell: prelude, the documented init line, postlude.
func rcText(sh Shell, o StartOpts) string {
	var init string
	switch sh {
	case Bash:
		init = "eval \"$(my-workspace init bash)\""
	case Zsh:
		init = "eval \"$(my-workspace init zsh)\""
	default:
		// fish runs its prompt after every command, and the default prompt spawns
		// `git rev-parse` whenever a git is on PATH. With the fake git opted in that
		// would write into $MW_FAKE_LOG, so the harness uses a prompt that runs nothing.
		init = "set -g fish_greeting\nfunction fish_prompt; printf '> '; end\nfunction fish_right_prompt; end\nmy-workspace init fish | source"
	}
	return o.RCPrelude + "\n" + init + "\n" + o.RCPostlude + "\n"
}

// Start launches the shell with an rc file that holds only the documented init
// line (plus the optional prelude and postlude) and waits until it is ready.
func Start(t *testing.T, h *Home, sh Shell, mode Mode, o StartOpts) *Session {
	t.Helper()
	RequireContainer(t)
	if mode != Interactive && mode != Login && mode != NonInteractive {
		t.Fatalf("unknown mode %d", mode)
	}

	env := mergeEnv(h.Env(), o.ExtraEnv)
	rc := rcText(sh, o)
	// writeRC writes an rc file unless the test keeps the one already in the home.
	writeRC := func(rel string) {
		if !o.KeepRC {
			h.WriteFile(rel, rc)
		}
	}
	var argv []string // the shell command for a long-lived session
	var oneShot []string
	switch sh {
	case Bash:
		writeRC(".bashrc")
		switch mode {
		case Interactive:
			argv = []string{"bash", "--noprofile", "--rcfile", h.Path(".bashrc"), "-i"}
		case Login:
			// The system profile may reset PATH (Debian does); a user's own profile puts
			// the binary back, so the harness profile restores the session PATH.
			h.WriteFile(".bash_profile", "PATH='"+envValue(env, "PATH")+"'; export PATH\n. \"$HOME/.bashrc\"\n")
			argv = []string{"bash", "-l", "-i"}
		case NonInteractive:
			env = mergeEnv(env, []string{"BASH_ENV=" + h.Path(".bashrc")})
			oneShot = []string{"bash", "-c"}
		}
	case Zsh:
		// ZDOTDIR (set in Env) points zsh at these rc files instead of the real ones.
		switch mode {
		case Interactive:
			writeRC("z/.zshrc")
			argv = []string{"zsh", "-i"}
		case Login:
			h.WriteFile("z/.zprofile", "")
			writeRC("z/.zshrc")
			argv = []string{"zsh", "-l", "-i"}
		case NonInteractive:
			writeRC("z/.zshenv")
			oneShot = []string{"zsh", "-c"}
		}
	case Fish:
		// fish 3.1 has no --no-config (Pitfall 8): isolation comes from the temp
		// XDG_CONFIG_HOME and XDG_DATA_HOME in Env.
		writeRC(".config/fish/config.fish")
		switch mode {
		case Interactive:
			argv = []string{"fish", "-i"}
		case Login:
			argv = []string{"fish", "-l", "-i"}
		case NonInteractive:
			oneShot = []string{"fish", "-c"}
		}
	default:
		t.Fatalf("unknown shell %q", sh)
	}
	s := &Session{t: t, h: h, sh: sh, mode: mode, env: env, oneShot: oneShot}
	t.Cleanup(s.Close)
	if mode != NonInteractive {
		s.f, s.cmd = s.spawn(argv...)
		s.done = make(chan struct{})
		go s.pump(s.f, s.done)
	}

	if r := s.Run(":"); r.RC != 0 {
		t.Fatalf("shell not ready: rc=%d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	return s
}

// spawn starts argv in a pty with the session's explicit environment.
func (s *Session) spawn(argv ...string) (*os.File, *exec.Cmd) {
	s.t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = s.h.Dir
	cmd.Env = s.env
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 200})
	if err != nil {
		s.t.Fatalf("start %s in a pty: %v", argv[0], err)
	}
	return f, cmd
}

// pump copies pty output into the transcript buffer until the pty closes.
func (s *Session) pump(f *os.File, done chan struct{}) {
	defer close(done)
	b := make([]byte, 4096)
	for {
		n, err := f.Read(b)
		if n > 0 {
			s.mu.Lock()
			s.buf.Write(b[:n])
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// Run sends one command line and waits for it to finish. The shell itself
// records its status and $PWD into files under $MW_OUT, and the completion
// marker is assembled by the shell from two halves so the pty's echo of the
// input can never satisfy the wait (Pitfall 10).
func (s *Session) Run(cmdline string) Result { s.t.Helper(); return s.run(cmdline) }

// RunEnv is Run plus the state of the named variables after the command, read
// by the same shell process (Result.Env, nil for an unset variable). It is the
// way to assert exported state in NonInteractive mode, where no process survives
// between Run calls.
func (s *Session) RunEnv(cmdline string, names ...string) Result {
	s.t.Helper()
	return s.run(cmdline, names...)
}

func (s *Session) run(cmdline string, names ...string) Result {
	s.t.Helper()
	return s.runWith(cmdline, nil, "", names...)
}

// Key is one step of RunKeys: wait until WaitFor appears in the transcript, then
// write Send to the pty.
type Key struct{ WaitFor, Send string }

// RunKeys is Run for a command that reads the terminal (a picker, a form). It
// writes the command line, then for each key waits (up to the step timeout) until
// the transcript written since the previous match contains WaitFor and writes
// Send to the pty, and finally waits for the command to finish exactly as Run
// does. The search for each WaitFor starts where the previous one matched, so a
// prompt that repeats is matched once per key, and it starts after the command
// line's own echo, so the pty's echo of cmdline can never satisfy a wait: a
// WaitFor that occurs inside cmdline is a test bug and fails the test.
// Interactive and Login sessions only.
func (s *Session) RunKeys(cmdline string, keys ...Key) Result {
	s.t.Helper()
	if s.mode == NonInteractive {
		s.t.Fatalf("RunKeys needs a live shell: use an Interactive or Login session")
	}
	for _, k := range keys {
		if k.WaitFor == "" {
			s.t.Fatalf("RunKeys: empty WaitFor in %+v", k)
		}
		if strings.Contains(cmdline, k.WaitFor) {
			s.t.Fatalf("RunKeys: WaitFor %q occurs in the command line %q, so the pty echo would satisfy it", k.WaitFor, cmdline)
		}
	}
	return s.runWith(cmdline, keys, "")
}

// RunTypeAhead is Run for a command that reads the terminal, with keys typed
// ahead: it writes the command line (with the usual rc/pwd/marker suffix and its
// newline) and ahead in ONE write to the pty, the way a fast typist's burst
// reaches the shell's line editor, then waits for the command to finish exactly
// as Run does. The bytes after the newline stay in the terminal's input queue
// while the line editor runs the command, and they were translated by the line
// editor's terminal mode when they arrived (zsh keeps ICRNL on, so a CR becomes
// LF), which is what a program started by the command then reads. Interactive
// and Login sessions only.
func (s *Session) RunTypeAhead(cmdline, ahead string) Result {
	s.t.Helper()
	if s.mode == NonInteractive {
		s.t.Fatalf("RunTypeAhead needs a live shell: use an Interactive or Login session")
	}
	if ahead == "" {
		s.t.Fatalf("RunTypeAhead: empty ahead; use Run")
	}
	return s.runWith(cmdline, nil, ahead)
}

// RunTypeAheadKeys is RunTypeAhead followed by RunKeys' steps: ahead is
// written in the same burst as the command line, then each key is sent once
// its WaitFor appears. A test uses it to show that keys typed ahead are
// thrown away by a prompt that flushes the terminal's input queue.
// Interactive and Login sessions only.
func (s *Session) RunTypeAheadKeys(cmdline, ahead string, keys ...Key) Result {
	s.t.Helper()
	if s.mode == NonInteractive {
		s.t.Fatalf("RunTypeAheadKeys needs a live shell: use an Interactive or Login session")
	}
	if ahead == "" || len(keys) == 0 {
		s.t.Fatalf("RunTypeAheadKeys: needs both keys typed ahead and keys; use RunTypeAhead or RunKeys")
	}
	for _, k := range keys {
		if k.WaitFor == "" || strings.Contains(cmdline, k.WaitFor) {
			s.t.Fatalf("RunTypeAheadKeys: WaitFor %q is empty or occurs in the command line %q", k.WaitFor, cmdline)
		}
	}
	return s.runWith(cmdline, keys, ahead)
}

// RunTab is Run for a command line completed with Tab: it writes typed and one
// Tab, waits (up to the step timeout) until waitFor appears in the transcript
// written from the start of typed's echo on (a completion arrives as the rest of
// the word, so "rj no" then Tab reads "rj notes " and waitFor "notes" matches),
// and then writes the usual rc/pwd/marker tail and the newline that runs the line
// as the line editor now holds it. waitFor must not occur in typed. An empty
// waitFor waits for nothing: the tail queues behind the Tab, so the marker comes
// only once the completer has returned, which is how a test bounds a slow
// completer. Interactive and Login sessions only.
func (s *Session) RunTab(typed, waitFor string) Result {
	s.t.Helper()
	return s.RunTabKeys(typed, waitFor)
}

// RunTabKeys is RunTab for a completed command that reads the terminal (a
// picker): once the line runs, each key waits for its WaitFor in the transcript
// written since the previous match and is then sent, as RunKeys does. No WaitFor
// may occur in typed.
func (s *Session) RunTabKeys(typed, waitFor string, keys ...Key) Result {
	s.t.Helper()
	if s.mode == NonInteractive {
		s.t.Fatalf("RunTab needs a live shell: use an Interactive or Login session")
	}
	if waitFor != "" && strings.Contains(typed, waitFor) {
		s.t.Fatalf("RunTab: waitFor %q occurs in %q, so the pty echo would satisfy it", waitFor, typed)
	}
	for _, k := range keys {
		if k.WaitFor == "" || strings.Contains(typed, k.WaitFor) {
			s.t.Fatalf("RunTabKeys: WaitFor %q is empty or occurs in %q", k.WaitFor, typed)
		}
	}
	s.step++
	tail, marker := s.lineTail(s.step, nil)
	from := len(s.Transcript())
	if _, err := io.WriteString(s.f, typed+"\t"); err != nil {
		s.t.Fatalf("write to pty: %v", err)
	}
	if waitFor != "" {
		s.waitFor(waitFor, from, typed)
	}
	searchFrom := len(s.Transcript())
	if _, err := io.WriteString(s.f, tail+"\n"); err != nil {
		s.t.Fatalf("write to pty: %v", err)
	}
	for _, k := range keys {
		searchFrom = s.waitFor(k.WaitFor, searchFrom, typed)
		if _, err := io.WriteString(s.f, k.Send); err != nil {
			s.t.Fatalf("write key to pty: %v", err)
		}
	}
	s.waitMarker(marker, typed)
	return s.collect(nil)
}

// TabList writes typed and two Tabs, which makes the line editor list the
// candidates of an ambiguous word, waits until waitFor appears in the transcript
// written from the start of typed's echo on, lets the output settle and returns
// that transcript. Readline lists on the Tab that follows a Tab which changed
// nothing, so when the first Tab still inserted a common prefix ("rj p" becomes
// "rj p7") the listing needs one more Tab: it is sent when the listing has not
// shown after a second. It then sends Ctrl-U to drop the line and waits until the
// shell runs a command again. Interactive and Login sessions only.
func (s *Session) TabList(typed, waitFor string) string {
	s.t.Helper()
	if s.mode == NonInteractive {
		s.t.Fatalf("TabList needs a live shell: use an Interactive or Login session")
	}
	if waitFor == "" || strings.Contains(typed, waitFor) {
		s.t.Fatalf("TabList: waitFor %q must be set and must not occur in %q", waitFor, typed)
	}
	from := len(s.Transcript())
	if _, err := io.WriteString(s.f, typed+"\t\t"); err != nil {
		s.t.Fatalf("write to pty: %v", err)
	}
	if !s.appears(waitFor, from, time.Second) {
		if _, err := io.WriteString(s.f, "\t"); err != nil {
			s.t.Fatalf("write to pty: %v", err)
		}
	}
	s.waitFor(waitFor, from, typed)
	time.Sleep(150 * time.Millisecond)
	listing := s.Transcript()[from:]
	// Ctrl-U (kill the line), not Ctrl-C: a SIGINT that reaches bash a moment after
	// the listing sometimes leaves the line editor half reset, and the next command
	// runs as "j p7..." (about one run in twenty in the latest and min lanes; not
	// seen in 150 runs with Ctrl-U). All three shells kill the line on Ctrl-U.
	if _, err := io.WriteString(s.f, "\x15"); err != nil {
		s.t.Fatalf("write to pty: %v", err)
	}
	if r := s.Run(":"); r.RC != 0 {
		s.t.Fatalf("shell not ready after clearing the line: rc=%d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	return listing
}

// runWith runs cmdline; ahead, when not empty, is appended to the single write
// of the command line (type-ahead in the same burst).
func (s *Session) runWith(cmdline string, keys []Key, ahead string, names ...string) Result {
	s.t.Helper()
	s.step++
	n := s.step
	tail, marker := s.lineTail(n, names)
	line := cmdline + tail

	if s.mode == NonInteractive {
		s.runOneShot(line, cmdline)
	} else {
		searchFrom := len(s.Transcript())
		if _, err := io.WriteString(s.f, line+"\n"+ahead); err != nil {
			s.t.Fatalf("write to pty: %v", err)
		}
		for _, k := range keys {
			end := s.waitFor(k.WaitFor, searchFrom, cmdline)
			searchFrom = end
			if _, err := io.WriteString(s.f, k.Send); err != nil {
				s.t.Fatalf("write key to pty: %v", err)
			}
		}
		s.waitMarker(marker, cmdline)
	}
	return s.collect(names)
}

// lineTail is what follows the command text on the line a step sends: it records
// the status and $PWD (and the named variables) into $MW_OUT and prints the
// completion marker, assembled by the shell from two halves so the pty's echo of
// the input can never satisfy the wait (Pitfall 10). It also clears the files of
// the previous step. It returns the tail and the full marker.
func (s *Session) lineTail(n int, names []string) (tail, marker string) {
	marker = fmt.Sprintf("MWDONE%d.", n)
	half := len("MWDO")
	status := "$?"
	if s.sh == Fish {
		status = "$status"
	}
	for _, rel := range []string{"out/rc", "out/pwd"} {
		_ = os.Remove(s.h.Path(rel))
	}
	tail = "; echo " + status + " > \"$MW_OUT/rc\"; printf %s \"$PWD\" > \"$MW_OUT/pwd\""
	for _, name := range names {
		if !envName.MatchString(name) {
			s.t.Fatalf("invalid variable name %q", name)
		}
		_ = os.Remove(s.h.Path("out/env." + name))
		if s.sh == Fish {
			tail += fmt.Sprintf(`; set -q %[1]s; and printf %%s "$%[1]s" > "$MW_OUT/env.%[1]s"`, name)
		} else {
			tail += fmt.Sprintf(`; if [ -n "${%[1]s+x}" ]; then printf %%s "$%[1]s" > "$MW_OUT/env.%[1]s"; fi`, name)
		}
	}
	tail += fmt.Sprintf("; printf '%%s%%s\\n' %s %s", marker[:half], marker[half:])
	return tail, marker
}

// waitMarker waits until the step's completion marker has been printed.
func (s *Session) waitMarker(marker, cmdline string) {
	s.t.Helper()
	deadline := time.Now().Add(stepTimeout)
	for {
		s.mu.Lock()
		got := strings.Contains(s.buf.String(), marker+"\r\n") || strings.Contains(s.buf.String(), marker+"\n")
		s.mu.Unlock()
		if got {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timeout waiting for %q after %q\ntranscript:\n%s", marker, cmdline, s.Transcript())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// collect reads what the finished step recorded: its status, its $PWD and the
// named variables.
func (s *Session) collect(names []string) Result {
	s.t.Helper()
	rcb, err := os.ReadFile(s.h.Path("out/rc"))
	if err != nil {
		s.t.Fatalf("read rc file: %v\ntranscript:\n%s", err, s.Transcript())
	}
	rc, err := strconv.Atoi(strings.TrimSpace(string(rcb)))
	if err != nil {
		s.t.Fatalf("parse rc %q: %v", rcb, err)
	}
	pwd, err := os.ReadFile(s.h.Path("out/pwd"))
	if err != nil {
		s.t.Fatalf("read pwd file: %v", err)
	}
	res := Result{RC: rc, PWD: string(pwd)}
	if len(names) > 0 {
		res.Env = map[string]*string{}
		for _, name := range names {
			if b, err := os.ReadFile(s.h.Path("out/env." + name)); err == nil {
				v := string(b)
				res.Env[name] = &v
			} else {
				res.Env[name] = nil
			}
		}
	}
	return res
}

// appears polls the transcript from offset from for up to d and reports whether
// text showed up.
func (s *Session) appears(text string, from int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if tr := s.Transcript(); from <= len(tr) && strings.Contains(tr[from:], text) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitFor polls the transcript from offset from until it contains text and
// returns the offset just past the first match.
func (s *Session) waitFor(text string, from int, cmdline string) int {
	s.t.Helper()
	deadline := time.Now().Add(stepTimeout)
	for {
		tr := s.Transcript()
		if from <= len(tr) {
			if i := strings.Index(tr[from:], text); i >= 0 {
				return from + i + len(text)
			}
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timeout waiting for %q after %q\ntranscript:\n%s", text, cmdline, tr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// runOneShot runs line in a fresh `<shell> -c` process in a pty and waits for it
// to exit. Its output joins the session transcript.
func (s *Session) runOneShot(line, cmdline string) {
	s.t.Helper()
	f, cmd := s.spawn(append(append([]string(nil), s.oneShot...), line)...)
	done := make(chan struct{})
	go s.pump(f, done)
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(stepTimeout):
		_ = cmd.Process.Kill()
		<-exited
		_ = f.Close()
		<-done
		s.t.Fatalf("timeout running %q in a fresh %s -c\ntranscript:\n%s", cmdline, s.sh, s.Transcript())
	}
	// Drain what the process wrote; a grandchild holding the pty open must not hang us.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	_ = f.Close()
	<-done
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Getenv reports the value of a variable in the live shell and whether it is
// set, distinguishing set-but-empty from unset.
func (s *Session) Getenv(name string) (string, bool) {
	s.t.Helper()
	if !envName.MatchString(name) {
		s.t.Fatalf("invalid variable name %q", name)
	}
	if s.mode == NonInteractive {
		s.t.Fatalf("Getenv has no shell to ask in NonInteractive mode: use RunEnv")
	}
	_ = os.Remove(s.h.Path("out/gv"))
	if s.sh == Fish {
		s.Run(fmt.Sprintf(`set -q %[1]s; and printf %%s "$%[1]s" > "$MW_OUT/gv"`, name))
	} else {
		s.Run(fmt.Sprintf(`if [ -n "${%[1]s+x}" ]; then printf %%s "$%[1]s" > "$MW_OUT/gv"; fi`, name))
	}
	b, err := os.ReadFile(s.h.Path("out/gv"))
	if err != nil {
		return "", false
	}
	return string(b), true
}

// TypeOf returns what the live shell thinks name is: function, alias, builtin,
// keyword, file, or "" when it is not found.
func (s *Session) TypeOf(name string) string {
	s.t.Helper()
	if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(name) {
		s.t.Fatalf("invalid command name %q", name)
	}
	_ = os.Remove(s.h.Path("out/ty"))
	if s.sh == Zsh {
		// whence -w prints "name: function|builtin|alias|command|reserved|none".
		s.Run(fmt.Sprintf(`whence -w %s > "$MW_OUT/ty" 2>/dev/null`, name))
	} else {
		s.Run(fmt.Sprintf(`type -t %s > "$MW_OUT/ty" 2>/dev/null`, name))
	}
	b, err := os.ReadFile(s.h.Path("out/ty"))
	if err != nil {
		return ""
	}
	got := strings.TrimSpace(string(b))
	if s.sh == Zsh {
		got = normaliseWhence(got)
	}
	return got
}

// normaliseWhence turns `whence -w` output ("mw: function") into the words
// `type -t` uses: function, builtin, alias, keyword, file, or "" when none.
func normaliseWhence(out string) string {
	_, kind, ok := strings.Cut(out, ": ")
	if !ok {
		return ""
	}
	switch kind {
	case "function", "builtin", "alias":
		return kind
	case "reserved":
		return "keyword"
	case "command", "hashed":
		return "file"
	}
	return ""
}

// Transcript returns everything the shell has written to the pty so far.
func (s *Session) Transcript() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// Close ends the shell. It is safe to call more than once.
func (s *Session) Close() {
	s.once.Do(func() {
		if s.f == nil {
			return // NonInteractive: no long-lived process
		}
		_ = s.f.Close()
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.cmd.Wait()
		<-s.done
	})
}

var allModes = []Mode{Interactive, Login, NonInteractive}

// ForEachShellMode runs fn as the subtest <lane>/<shell>/<mode> for every shell
// in every mode, so a result always names the lane it came from.
func ForEachShellMode(t *testing.T, fn func(t *testing.T, sh Shell, mode Mode)) {
	t.Helper()
	ForEachShellModeIn(t, allModes, fn)
}

// ForEachShellModeIn is ForEachShellMode restricted to the given modes (alias
// tests need an interactive shell: aliases do not expand in a `-c` shell).
func ForEachShellModeIn(t *testing.T, modes []Mode, fn func(t *testing.T, sh Shell, mode Mode)) {
	t.Helper()
	RequireContainer(t)
	t.Run(Lane(), func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			t.Run(string(sh), func(t *testing.T) {
				for _, mode := range modes {
					t.Run(mode.String(), func(t *testing.T) { fn(t, sh, mode) })
				}
			})
		}
	})
}
