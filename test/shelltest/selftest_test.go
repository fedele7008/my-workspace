package shelltest

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const fixturesBin = "/opt/mw/fixtures/bin"

// fakePATH puts the fake kubectl, rbt and git first; they are not on the default
// session PATH.
const fakePATH = "PATH=" + fixturesBin + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"

// TestFakeBins (TEST-05): the fake kubectl, rbt and git record their argv NUL
// separated and byte for byte, and exit with $MW_FAKE_RC.
func TestFakeBins(t *testing.T) {
	cases := []struct {
		name, cmd string
		want      []string
	}{
		{"kubectl", `kubectl -n 'a b' delete pod "it's"`, []string{"kubectl", "-n", "a b", "delete", "pod", "it's"}},
		{"rbt", `rbt post -r 42`, []string{"rbt", "post", "-r", "42"}},
		{"git", `git clone --single-branch -b 7.3 ssh://host/x`, []string{"git", "clone", "--single-branch", "-b", "7.3", "ssh://host/x"}},
	}
	ForEachShellMode(t, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableExample(h)
		logPath := h.Path("fake.log")
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})
		for _, tc := range cases {
			_ = os.Remove(logPath)
			if r := s.Run(tc.cmd); r.RC != 0 {
				t.Fatalf("%s: rc = %d, want 0\ntranscript:\n%s", tc.name, r.RC, s.Transcript())
			}
			got, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatalf("%s: read log: %v\ntranscript:\n%s", tc.name, err, s.Transcript())
			}
			want := strings.Join(tc.want, "\x00") + "\x00\n"
			if string(got) != want {
				t.Errorf("%s: log = %q, want %q", tc.name, got, want)
			}
		}

		s3 := Start(t, NewHome(t), sh, mode, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath, "MW_FAKE_RC=3"}})
		if r := s3.Run("kubectl get pods"); r.RC != 3 {
			t.Errorf("MW_FAKE_RC=3: rc = %d, want 3", r.RC)
		}
	})
}

// TestFakeBinsOptIn: without the opt-in PATH prefix the fakes are not reachable,
// so a test can never call them by accident.
func TestFakeBinsOptIn(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})
			for _, name := range []string{"kubectl", "rbt"} {
				if got := s.TypeOf(name); got != "" {
					t.Errorf("type of %s on the default PATH = %q, want not found", name, got)
				}
			}
		})
	}
}

// TestHarnessIsolation (TEST-01) proves from inside each lane that the container
// is the hermetic box the Makefile promises: non-root, read-only root, tmpfs
// HOME and /tmp, loopback only, and no host mounts.
func TestHarnessIsolation(t *testing.T) {
	RequireContainer(t)

	if got := os.Geteuid(); got != 1000 {
		t.Errorf("euid = %d, want 1000", got)
	}

	f, err := os.OpenFile("/opt/mw/probe", os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_ = f.Close()
		_ = os.Remove("/opt/mw/probe")
		t.Error("created /opt/mw/probe: the root filesystem is writable")
	} else if !errors.Is(err, syscall.EROFS) {
		t.Errorf("creating /opt/mw/probe: %v, want EROFS", err)
	}

	mounts := readMounts(t)
	root, ok := mounts["/"]
	if !ok {
		t.Fatalf("no root mount in mountinfo: %v", mounts)
	}
	if !hasOpt(root.opts, "ro") {
		t.Errorf("root mount options %q lack ro", root.opts)
	}
	for _, mp := range []string{"/home/tester", "/tmp"} {
		m, ok := mounts[mp]
		if !ok {
			t.Errorf("%s is not a mount point", mp)
			continue
		}
		if m.fstype != "tmpfs" {
			t.Errorf("%s fstype = %q, want tmpfs", mp, m.fstype)
		}
	}

	// Only loopback may be up. Some kernels (Docker Desktop's among them) put
	// down-state fallback tunnel devices (tunl0, gre0, sit0, ...) into every new
	// network namespace, so the assertion is "nothing but lo is usable", checked by
	// interface flags and by a connection that must fail.
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatalf("list network interfaces: %v", err)
	}
	var haveLo bool
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagLoopback != 0 {
			haveLo = true
			continue
		}
		if ifc.Flags&net.FlagUp != 0 {
			t.Errorf("network interface %s is up (%v); the lane must have loopback only", ifc.Name, ifc.Flags)
		}
	}
	if !haveLo {
		t.Error("no loopback interface")
	}
	if c, err := net.DialTimeout("tcp", "192.0.2.1:80", 2*time.Second); err == nil {
		_ = c.Close()
		t.Error("connected to 192.0.2.1:80: the lane has network access")
	}

	for mp := range mounts {
		if !allowedMount(mp) {
			t.Errorf("unexpected mount point %q (a host mount would show up here)", mp)
		}
	}

	if _, err := os.Stat(containerSentinel); err != nil {
		t.Errorf("container sentinel: %v", err)
	}
}

type mountEntry struct{ opts, fstype string }

// readMounts parses /proc/self/mountinfo into mount point -> entry. When a mount
// point appears more than once the last (topmost) entry wins.
func readMounts(t *testing.T) map[string]mountEntry {
	t.Helper()
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		t.Fatalf("open mountinfo: %v", err)
	}
	defer f.Close()
	out := map[string]mountEntry{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// id parent major:minor root mountpoint opts [optional...] - fstype source superopts
		before, after, ok := strings.Cut(sc.Text(), " - ")
		if !ok {
			t.Fatalf("malformed mountinfo line %q", sc.Text())
		}
		fields := strings.Fields(before)
		rest := strings.Fields(after)
		if len(fields) < 6 || len(rest) < 1 {
			t.Fatalf("malformed mountinfo line %q", sc.Text())
		}
		out[unescapeMount(fields[4])] = mountEntry{opts: fields[5], fstype: rest[0]}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read mountinfo: %v", err)
	}
	return out
}

// unescapeMount decodes the octal escapes (\040 for a space) mountinfo uses.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			n := 0
			ok := true
			for _, c := range s[i+1 : i+4] {
				if c < '0' || c > '7' {
					ok = false
					break
				}
				n = n*8 + int(c-'0')
			}
			if ok {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func hasOpt(opts, want string) bool {
	for _, o := range strings.Split(opts, ",") {
		if o == want {
			return true
		}
	}
	return false
}

// allowedMount lists every mount point a hermetic lane may have: the root, the
// kernel filesystems, the two tmpfs and the files Docker manages itself.
func allowedMount(mp string) bool {
	for _, exact := range []string{"/", "/tmp", "/home/tester", "/etc/hosts", "/etc/hostname", "/etc/resolv.conf"} {
		if mp == exact {
			return true
		}
	}
	for _, dir := range []string{"/proc", "/dev", "/sys"} {
		if under(mp, dir) {
			return true
		}
	}
	return false
}

// fakeRun is one call of a fake from the fixtures directory, with a minimal
// environment (the fakes are POSIX sh) plus env.
type fakeRun struct {
	stdout, stderr string
	rc             int
}

func runFake(t *testing.T, name string, env []string, stdin string, args ...string) fakeRun {
	t.Helper()
	cmd := exec.Command(fixturesBin+"/"+name, args...)
	cmd.Env = append([]string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + t.TempDir()}, env...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	rc := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %s %q: %v", name, args, err)
		}
		rc = ee.ExitCode()
	}
	return fakeRun{stdout: out.String(), stderr: errb.String(), rc: rc}
}

// TestFakeRbt06: the fake rbt prints what RBTools 0.6.3 prints (RESEARCH F2, F8,
// F13): the version on stderr only, the generated help text byte for byte, and
// the four post lines. The argv record stays first and unchanged, and the exit
// status is still MW_FAKE_RC.
func TestFakeRbt06(t *testing.T) {
	RequireContainer(t)
	help, err := os.ReadFile("/opt/mw/fixtures/rbt-help.txt")
	if err != nil {
		t.Fatalf("the lane image lacks rbt-help.txt: %v", err)
	}
	if !strings.HasPrefix(string(help), "usage: rbt [--version]") {
		t.Fatalf("rbt-help.txt does not look like rbt help: %.60q", help)
	}
	logPath := filepath.Join(t.TempDir(), "fake.log")
	base := []string{"MW_FAKE_LOG=" + logPath}
	record := func(args ...string) string {
		return strings.Join(append([]string{"rbt"}, args...), "\x00") + "\x00\n"
	}
	logIs := func(what, want string) {
		t.Helper()
		got, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("%s: read log: %v", what, err)
		}
		if string(got) != want {
			t.Errorf("%s: argv log = %q, want %q", what, got, want)
		}
		_ = os.Remove(logPath)
	}
	const post = "Review request #4567 posted.\n\nhttps://rb.test/r/4567/\nhttps://rb.test/r/4567/diff/\n"

	t.Run("version", func(t *testing.T) {
		r := runFake(t, "rbt", base, "", "--version")
		if r.stdout != "" || r.stderr != "RBTools 0.6.3\n" || r.rc != 0 {
			t.Errorf("--version = stdout %q stderr %q rc %d, want empty, %q, 0", r.stdout, r.stderr, r.rc, "RBTools 0.6.3\n")
		}
		logIs("--version", record("--version"))
	})
	t.Run("help", func(t *testing.T) {
		for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
			r := runFake(t, "rbt", base, "", args...)
			if r.stdout != string(help) || r.stderr != "" || r.rc != 0 {
				t.Errorf("rbt %v = stdout %q stderr %q rc %d, want the help file", args, r.stdout, r.stderr, r.rc)
			}
			logIs("rbt "+strings.Join(args, " "), record(args...))
		}
		if r := runFake(t, "rbt", base, "", "-h", "post"); r.stdout != "" {
			t.Errorf("-h with another argument printed %q, want nothing", r.stdout)
		}
		_ = os.Remove(logPath)
	})
	t.Run("post", func(t *testing.T) {
		r := runFake(t, "rbt", append([]string{"MW_FAKE_RBT_RR=4567"}, base...), "", "post", "-r", "7")
		if r.stdout != post || r.stderr != "" || r.rc != 0 {
			t.Errorf("post = stdout %q stderr %q rc %d, want %q", r.stdout, r.stderr, r.rc, post)
		}
		logIs("post", record("post", "-r", "7"))

		r = runFake(t, "rbt", append([]string{"MW_FAKE_RBT_RR=4567", "MW_FAKE_RBT_URL=https://rb.example.com/s/x"}, base...), "", "post")
		want := "Review request #4567 posted.\n\nhttps://rb.example.com/s/x/r/4567/\nhttps://rb.example.com/s/x/r/4567/diff/\n"
		if r.stdout != want {
			t.Errorf("MW_FAKE_RBT_URL: stdout = %q, want %q", r.stdout, want)
		}
		_ = os.Remove(logPath)

		r = runFake(t, "rbt", append([]string{"MW_FAKE_RBT_RR=4567", "MW_FAKE_RBT_OUT=garbage"}, base...), "", "post")
		if r.stdout != "ok\n" {
			t.Errorf("MW_FAKE_RBT_OUT=garbage: stdout = %q, want %q", r.stdout, "ok\n")
		}
		_ = os.Remove(logPath)

		r = runFake(t, "rbt", append([]string{"MW_FAKE_RBT_RR=4567", "MW_FAKE_RC=1"}, base...), "", "post", "-r", "7")
		if r.stdout != "" || r.rc != 1 {
			t.Errorf("MW_FAKE_RC=1: stdout %q rc %d, want empty and 1", r.stdout, r.rc)
		}
		logIs("post with MW_FAKE_RC=1", record("post", "-r", "7"))

		r = runFake(t, "rbt", base, "", "post")
		if r.stdout != "" || r.rc != 0 {
			t.Errorf("post without MW_FAKE_RBT_RR: stdout %q rc %d, want empty and 0", r.stdout, r.rc)
		}
	})
	t.Run("others unchanged", func(t *testing.T) {
		for _, name := range []string{"kubectl", "git"} {
			r := runFake(t, name, append([]string{"MW_FAKE_RBT_RR=4567"}, base...), "", "post", "--version", "help")
			if r.stdout != "" || r.stderr != "" || r.rc != 0 {
				t.Errorf("%s printed stdout %q stderr %q rc %d, want silence", name, r.stdout, r.stderr, r.rc)
			}
		}
	})
}

// TestFakeRbt06Knobs: the probes wrapper tests use to see what rbt was given: the
// three environment variables, whether stdin is a terminal, and slow output. The
// stdin-is-tty case needs a pty and is proven by the wrapper tests of plans 04-06
// and 04-12.
func TestFakeRbt06Knobs(t *testing.T) {
	RequireContainer(t)
	dir := t.TempDir()
	logPath := filepath.Join(dir, "fake.log")
	envLog := filepath.Join(dir, "env.log")
	ttyLog := filepath.Join(dir, "tty.log")
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return string(b)
	}
	// argvIs checks that the log holds n identical records of rbt called with args.
	argvIs := func(what string, n int, args ...string) {
		t.Helper()
		want := strings.Repeat(strings.Join(append([]string{"rbt"}, args...), "\x00")+"\x00\n", n)
		if got := read(logPath); got != want {
			t.Errorf("%s: argv log = %q, want %q", what, got, want)
		}
		_ = os.Remove(logPath)
	}
	base := []string{"MW_FAKE_LOG=" + logPath}

	t.Run("environment", func(t *testing.T) {
		r := runFake(t, "rbt", append([]string{"MW_FAKE_ENV_LOG=" + envLog, "PYTHONUNBUFFERED=1"}, base...), "", "post")
		if r.rc != 0 {
			t.Fatalf("rc = %d, want 0", r.rc)
		}
		if got, want := read(envLog), "PYTHONUNBUFFERED=1 PYTHONIOENCODING= MW_RBT_WRAP_ACTIVE=\n"; got != want {
			t.Errorf("env log = %q, want %q", got, want)
		}
		r = runFake(t, "rbt", append([]string{"MW_FAKE_ENV_LOG=" + envLog, "PYTHONIOENCODING=utf-8", "MW_RBT_WRAP_ACTIVE=1"}, base...), "", "post")
		if got, want := read(envLog), "PYTHONUNBUFFERED=1 PYTHONIOENCODING= MW_RBT_WRAP_ACTIVE=\nPYTHONUNBUFFERED= PYTHONIOENCODING=utf-8 MW_RBT_WRAP_ACTIVE=1\n"; got != want {
			t.Errorf("env log after the second call = %q, want %q", got, want)
		}
		argvIs("environment", 2, "post")
	})
	t.Run("prompt", func(t *testing.T) {
		r := runFake(t, "rbt", append([]string{"MW_FAKE_RBT_PROMPT=1", "MW_FAKE_TTY_LOG=" + ttyLog}, base...), "alice\n", "post")
		if r.rc != 0 || r.stderr != "Username: " || r.stdout != "" {
			t.Errorf("prompt = stdout %q stderr %q rc %d, want empty, %q, 0", r.stdout, r.stderr, r.rc, "Username: ")
		}
		if got, want := read(ttyLog), "stdin-not-tty\n"; got != want {
			t.Errorf("tty log = %q, want %q", got, want)
		}
		argvIs("prompt", 1, "post")
	})
	t.Run("auth", func(t *testing.T) {
		// RBTools 0.6's credentials_prompt: the login message on stdout, then the
		// prompt on stderr (F-01).
		stdoutLog := filepath.Join(dir, "stdout.log")
		banner := func(host string) string {
			return "\n==> HTTP Authentication Required\nEnter authorization information for \"Web API\" at " + host + "\n"
		}
		r := runFake(t, "rbt", append([]string{"MW_FAKE_RBT_PROMPT=auth", "MW_FAKE_STDOUT_LOG=" + stdoutLog}, base...), "alice\n", "post")
		if r.rc != 0 || r.stdout != banner("rb.test") || r.stderr != "Username: " {
			t.Errorf("auth = stdout %q stderr %q rc %d, want %q, %q, 0", r.stdout, r.stderr, r.rc, banner("rb.test"), "Username: ")
		}
		if got, want := read(stdoutLog), "stdout-not-tty\n"; got != want {
			t.Errorf("stdout log = %q, want %q", got, want)
		}
		argvIs("auth", 1, "post")
		r = runFake(t, "rbt", append([]string{"MW_FAKE_RBT_PROMPT=auth", "MW_FAKE_RBT_URL=http://reviewboard.test/s/x"}, base...), "alice\n", "post")
		if r.stdout != banner("reviewboard.test") {
			t.Errorf("auth banner for a URL with a path = %q, want %q", r.stdout, banner("reviewboard.test"))
		}
		_ = os.Remove(logPath)
	})
	t.Run("sleep", func(t *testing.T) {
		start := time.Now()
		r := runFake(t, "rbt", append([]string{"MW_FAKE_RBT_SLEEP=1"}, base...), "", "post")
		if d := time.Since(start); d < time.Second {
			t.Errorf("MW_FAKE_RBT_SLEEP=1 took %v, want at least 1s", d)
		}
		if r.rc != 0 {
			t.Errorf("rc = %d, want 0", r.rc)
		}
		argvIs("sleep", 1, "post")
	})
	t.Run("kubectl ignores the probes", func(t *testing.T) {
		r := runFake(t, "kubectl", append([]string{"MW_FAKE_RBT_PROMPT=1", "MW_FAKE_ENV_LOG=" + envLog, "MW_FAKE_TTY_LOG=" + ttyLog}, base...), "", "get", "pods")
		if r.stderr != "" || r.rc != 0 {
			t.Errorf("kubectl stderr %q rc %d, want silence", r.stderr, r.rc)
		}
		if got := read(envLog); strings.Count(got, "\n") != 2 {
			t.Errorf("kubectl wrote to the env log: %q", got)
		}
		_ = os.Remove(logPath)
	})
}
