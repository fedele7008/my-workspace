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
	Interactive Mode = iota
	Login
	NonInteractive
)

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
// line, RCPostlude after it.
type StartOpts struct {
	RCPrelude, RCPostlude string
	ExtraEnv              []string
}

// Result is the outcome of one Run step.
type Result struct {
	RC  int
	PWD string
}

// Session is a live shell in a pty.
type Session struct {
	t    *testing.T
	h    *Home
	sh   Shell
	f    *os.File
	cmd  *exec.Cmd
	mu   sync.Mutex
	buf  bytes.Buffer
	step int
	done chan struct{}
	once sync.Once
}

// Start launches the shell with an rc file that holds only the documented init
// line (plus the optional prelude and postlude) and waits until it is ready.
func Start(t *testing.T, h *Home, sh Shell, mode Mode, o StartOpts) *Session {
	t.Helper()
	RequireContainer(t)
	if mode != Interactive {
		t.Fatalf("mode %d is not supported by the harness yet (Plan 01-08 adds login and non-interactive)", mode)
	}

	var cmd *exec.Cmd
	switch sh {
	case Bash:
		rc := o.RCPrelude + "\neval \"$(my-workspace init bash)\"\n" + o.RCPostlude + "\n"
		h.WriteFile(".bashrc", rc)
		cmd = exec.Command("bash", "--noprofile", "--rcfile", h.Path(".bashrc"), "-i")
	case Zsh:
		// ZDOTDIR (set in Env) points zsh at this rc instead of the real one.
		rc := o.RCPrelude + "\neval \"$(my-workspace init zsh)\"\n" + o.RCPostlude + "\n"
		h.WriteFile("z/.zshrc", rc)
		cmd = exec.Command("zsh", "-i")
	case Fish:
		// fish 3.1 has no --no-config (Pitfall 8): isolation comes from the temp
		// XDG_CONFIG_HOME and XDG_DATA_HOME in Env.
		rc := o.RCPrelude + "\nset -g fish_greeting\nmy-workspace init fish | source\n" + o.RCPostlude + "\n"
		h.WriteFile(".config/fish/config.fish", rc)
		cmd = exec.Command("fish", "-i")
	default:
		t.Fatalf("unknown shell %q", sh)
	}
	cmd.Dir = h.Dir
	cmd.Env = append(h.Env(), o.ExtraEnv...)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 200})
	if err != nil {
		t.Fatalf("start %s in a pty: %v", sh, err)
	}
	s := &Session{t: t, h: h, sh: sh, f: f, cmd: cmd, done: make(chan struct{})}
	t.Cleanup(s.Close)
	go s.pump()

	if r := s.Run(":"); r.RC != 0 {
		t.Fatalf("shell not ready: rc=%d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	return s
}

// pump copies pty output into the transcript buffer until the pty closes.
func (s *Session) pump() {
	defer close(s.done)
	b := make([]byte, 4096)
	for {
		n, err := s.f.Read(b)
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
func (s *Session) Run(cmdline string) Result {
	s.t.Helper()
	s.step++
	n := s.step
	marker := fmt.Sprintf("MWDONE%d.", n)
	half := len("MWDO")
	status := "$?"
	if s.sh == Fish {
		status = "$status"
	}
	line := cmdline + "; echo " + status + " > \"$MW_OUT/rc\"; printf %s \"$PWD\" > \"$MW_OUT/pwd\"; " +
		fmt.Sprintf("printf '%%s%%s\\n' %s %s\n", marker[:half], marker[half:])
	if _, err := io.WriteString(s.f, line); err != nil {
		s.t.Fatalf("write to pty: %v", err)
	}
	deadline := time.Now().Add(stepTimeout)
	for {
		s.mu.Lock()
		got := strings.Contains(s.buf.String(), marker+"\r\n") || strings.Contains(s.buf.String(), marker+"\n")
		s.mu.Unlock()
		if got {
			break
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timeout waiting for %q after %q\ntranscript:\n%s", marker, cmdline, s.Transcript())
		}
		time.Sleep(5 * time.Millisecond)
	}
	rcb, err := os.ReadFile(s.h.Path("out/rc"))
	if err != nil {
		s.t.Fatalf("read rc file: %v", err)
	}
	rc, err := strconv.Atoi(strings.TrimSpace(string(rcb)))
	if err != nil {
		s.t.Fatalf("parse rc %q: %v", rcb, err)
	}
	pwd, err := os.ReadFile(s.h.Path("out/pwd"))
	if err != nil {
		s.t.Fatalf("read pwd file: %v", err)
	}
	return Result{RC: rc, PWD: string(pwd)}
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Getenv reports the value of a variable in the live shell and whether it is
// set, distinguishing set-but-empty from unset.
func (s *Session) Getenv(name string) (string, bool) {
	s.t.Helper()
	if !envName.MatchString(name) {
		s.t.Fatalf("invalid variable name %q", name)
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
		_ = s.f.Close()
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.cmd.Wait()
		<-s.done
	})
}
