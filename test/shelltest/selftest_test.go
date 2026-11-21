package shelltest

import (
	"bufio"
	"errors"
	"net"
	"os"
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
