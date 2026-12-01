package shelltest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"my-workspace/internal/install"
)

// install.sh in the lanes (Phase 04.2 plan 12, D-05, D-09, D-22, INST-01,
// INST-04, INST-13): the bootstrap script from a local HTTP mirror under the
// lane's /bin/sh (dash in latest and fish31, bash in min, busybox ash in the
// busybox one-shot), every refusal it makes, and the installer's lock under
// two installs at once.

// releaseFixtures is where the lane images keep the 9.9.8-test and 9.9.9-test
// release folders (Plan 07). Their install.sh has no built-in source.
const releaseFixtures = "/opt/mw/release"

// mirror is an HTTP server on 127.0.0.1 over a private copy of the release
// fixtures, so a subtest may damage files. Every request path is logged.
type mirror struct {
	URL  string // base URL, no trailing slash
	Root string // the served folder

	mu   sync.Mutex
	reqs []string
}

// startMirror copies the release fixtures into a temp folder and serves it
// until the test ends. The lanes run with --network none: loopback is enough.
func startMirror(t *testing.T) *mirror {
	t.Helper()
	m := &mirror{Root: filepath.Join(t.TempDir(), "release")}
	if err := copyTree(releaseFixtures, m.Root); err != nil {
		t.Fatalf("copy %s: %v", releaseFixtures, err)
	}
	files := http.FileServer(http.Dir(m.Root))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.reqs = append(m.reqs, r.URL.Path)
		m.mu.Unlock()
		files.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("mirror: %v", err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	m.URL = "http://" + ln.Addr().String()
	return m
}

// Requests returns the request paths so far and forgets them.
func (m *mirror) Requests() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.reqs
	m.reqs = nil
	return out
}

// Copy copies the release folder version under a new name in the served tree
// and returns its path, for a subtest that damages files.
func (m *mirror) Copy(t *testing.T, version, name string) string {
	t.Helper()
	dst := filepath.Join(m.Root, name)
	if err := copyTree(filepath.Join(m.Root, version), dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

// copyTree copies the folder src to dst (regular files and folders only),
// keeping permission bits.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case info.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(target, b, info.Mode().Perm())
		}
		return fmt.Errorf("%s is not a regular file or folder", p)
	})
}

// corruptFile flips the byte in the middle of p, so the size stays and the
// sha256 no longer matches.
func corruptFile(t *testing.T, p string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		t.Fatalf("corrupt %s: %v (len %d)", p, err, len(b))
	}
	b[len(b)/2] ^= 0xff
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// shResult is one `/bin/sh -c` run.
type shResult struct {
	RC             int
	Stdout, Stderr string
}

// runSh runs script with /bin/sh -c in home h, with the home's environment
// plus extra (a later entry wins), stdin /dev/null.
func runSh(t *testing.T, h *Home, extra []string, script string) shResult {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = h.Dir
	cmd.Env = mergeEnv(h.Env(), extra)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := shResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run /bin/sh -c %q: %v", script, err)
		}
		res.RC = ee.ExitCode()
	}
	return res
}

// curlPipe and wgetPipe are the documented one-liners. $SCRIPT is the URL of
// install.sh; $FLAGS the flags passed through to `my-workspace install`.
const (
	curlPipe = `curl -fsSL "$SCRIPT" | sh -s -- $FLAGS`
	wgetPipe = `wget -qO- "$SCRIPT" | sh -s -- $FLAGS`
)

// installShEnv is the environment of one install.sh run in home h: the
// default add-on dir, bash as the user's shell, a narrow PATH, and a TMPDIR of
// its own so a leftover temp folder is seen.
func installShEnv(h *Home, script, flags string, extra ...string) []string {
	env := append([]string{}, installEnv...)
	env = append(env,
		"PATH=/usr/bin:/bin",
		"TMPDIR="+h.Path("tmp"),
		"SCRIPT="+script,
		"FLAGS="+flags,
		"MW_INSTALL_SOURCE=",
		"MW_VERSION=",
	)
	return append(env, extra...)
}

// newInstallShHome is NewHome plus the TMPDIR folder installShEnv names.
func newInstallShHome(t *testing.T) *Home {
	t.Helper()
	h := NewHome(t)
	if err := os.MkdirAll(h.Path("tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	return h
}

// assertTmpEmpty fails when install.sh left anything in its TMPDIR.
func assertTmpEmpty(t *testing.T, h *Home) {
	t.Helper()
	ents, err := os.ReadDir(h.Path("tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) > 0 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("install.sh left %v in TMPDIR", names)
	}
}

// assertNothingInstalled fails when anything of my-workspace landed in h.
func assertNothingInstalled(t *testing.T, h *Home) {
	t.Helper()
	for _, rel := range []string{".local/bin", ".local/lib", ".local/state/my-workspace", ".bashrc", "opt"} {
		if _, err := os.Lstat(h.Path(rel)); err == nil {
			t.Errorf("%s exists although nothing may be installed", rel)
		}
	}
	if ents, err := os.ReadDir(h.Path(".config/my-workspace")); err != nil || len(ents) > 0 {
		t.Errorf(".config/my-workspace is not empty (%v): %d entries", err, len(ents))
	}
	assertTmpEmpty(t, h)
}

// loadRecord reads installed.yaml of the home.
func loadRecord(t *testing.T, h *Home) install.Record {
	t.Helper()
	rec, err := install.LoadRecord(h.Path(".local/state/my-workspace"))
	if err != nil {
		t.Fatalf("installed.yaml does not parse: %v", err)
	}
	return rec
}

// assertInstalled checks the core and the repo add-on under prefix (relative
// to the home) and returns the record.
func assertInstalled(t *testing.T, h *Home, prefix, version string) install.Record {
	t.Helper()
	core := h.Path(prefix + "/bin/my-workspace")
	repo := h.Path(prefix + "/lib/my-workspace/addons/my-workspace-repo")
	for _, p := range []string{core, repo} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o100 == 0 {
			t.Errorf("not installed as an executable: %s (%v)", p, err)
		}
	}
	if out, rc := runOut(t, h, core, "version"); rc != 0 || !strings.Contains(out, "my-workspace "+version+" ") {
		t.Errorf("%s version: rc = %d, out %q, want %s", core, rc, out, version)
	}
	rec := loadRecord(t, h)
	if rec.Core == nil || rec.Core.Version != version {
		t.Errorf("record core = %+v, want version %s", rec.Core, version)
	}
	if _, ok := rec.Addons["repo"]; !ok {
		t.Errorf("record lacks the repo add-on: %+v", rec.Addons)
	}
	return rec
}

// TestInstallSh: `curl -fsSL <mirror>/install.sh | sh -s -- ...` installs the
// core and repo under the lane's /bin/sh and records the mirror as the core's
// source; every refusal installs nothing and leaves no temp folder.
func TestInstallSh(t *testing.T) {
	RequireContainer(t)
	if Lane() == "busybox" {
		t.Skip("the busybox one-shot runs TestInstallShBusybox")
	}
	if target, err := filepath.EvalSymlinks("/bin/sh"); err == nil {
		t.Logf("lane %s: /bin/sh is %s", Lane(), target)
	}
	m := startMirror(t)
	script := m.URL + "/9.9.9-test/install.sh"
	src := m.URL + "/9.9.9-test"
	const flags = "--addons repo --yes --no-hook"

	t.Run("ok", func(t *testing.T) {
		h := newInstallShHome(t)
		// umask 022 outside; install.sh works under 077 and must give the
		// core the user's umask back, so new folders are 0755.
		r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+src), "umask 022; "+curlPipe)
		if r.RC != 0 {
			t.Fatalf("rc = %d\n%s", r.RC, r.Stderr)
		}
		rec := assertInstalled(t, h, ".local", "9.9.9-test")
		if rec.Core != nil && rec.Core.Source != src {
			t.Errorf("core source = %q, want the mirror %q", rec.Core.Source, src)
		}
		if fi, err := os.Stat(h.Path(".local/lib/my-workspace/addons")); err != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("add-on dir mode = %v (%v), want 0755: the user's umask was not restored", fi.Mode().Perm(), err)
		}
		if strings.TrimSpace(r.Stdout) != "" {
			t.Errorf("stdout not empty: %q", r.Stdout)
		}
		assertTmpEmpty(t, h)
	})

	t.Run("version template", func(t *testing.T) {
		h := newInstallShHome(t)
		r := runSh(t, h, installShEnv(h, script, flags,
			"MW_INSTALL_SOURCE="+m.URL+"/{version}", "MW_VERSION=9.9.8-test"), curlPipe)
		if r.RC != 0 {
			t.Fatalf("rc = %d\n%s", r.RC, r.Stderr)
		}
		rec := assertInstalled(t, h, ".local", "9.9.8-test")
		if rec.Core != nil && rec.Core.Source != m.URL+"/9.9.8-test" {
			t.Errorf("core source = %q, want %s/9.9.8-test", rec.Core.Source, m.URL)
		}
		assertTmpEmpty(t, h)
	})

	t.Run("folder source", func(t *testing.T) {
		h := newInstallShHome(t)
		dir := filepath.Join(m.Root, "9.9.9-test")
		m.Requests()
		r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+dir), curlPipe)
		if r.RC != 0 {
			t.Fatalf("rc = %d\n%s", r.RC, r.Stderr)
		}
		rec := assertInstalled(t, h, ".local", "9.9.9-test")
		if rec.Core != nil && !strings.Contains(rec.Core.Source, dir) {
			t.Errorf("core source = %q, want the folder %s", rec.Core.Source, dir)
		}
		// Only the script came over HTTP; the core was copied from the folder.
		if reqs := m.Requests(); len(reqs) != 1 || reqs[0] != "/9.9.9-test/install.sh" {
			t.Errorf("mirror requests = %v, want only the script", reqs)
		}
		assertTmpEmpty(t, h)
	})

	t.Run("flags pass through", func(t *testing.T) {
		h := newInstallShHome(t)
		r := runSh(t, h, installShEnv(h, script, flags+" --prefix "+h.Path("opt"), "MW_INSTALL_SOURCE="+src), curlPipe)
		if r.RC != 0 {
			t.Fatalf("rc = %d\n%s", r.RC, r.Stderr)
		}
		assertInstalled(t, h, "opt", "9.9.9-test")
		if _, err := os.Stat(h.Path(".local/bin/my-workspace")); err == nil {
			t.Errorf("--prefix was not passed through: ~/.local/bin/my-workspace exists")
		}
	})

	t.Run("exit status passes through", func(t *testing.T) {
		h := newInstallShHome(t)
		r := runSh(t, h, installShEnv(h, script, "--prefix rel/dir --no-hook", "MW_INSTALL_SOURCE="+src), curlPipe)
		if r.RC != 2 || !strings.Contains(r.Stderr, "is not an absolute path") {
			t.Fatalf("rc = %d, want the core's usage exit 2\n%s", r.RC, r.Stderr)
		}
		assertNothingInstalled(t, h)
	})

	t.Run("checksum mismatch", func(t *testing.T) {
		h := newInstallShHome(t)
		bad := m.Copy(t, "9.9.9-test", "bad-core")
		corruptFile(t, filepath.Join(bad, "my-workspace_linux_"+runtime.GOARCH))
		r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+m.URL+"/bad-core"), curlPipe)
		if r.RC == 0 || !strings.Contains(r.Stderr, "checksum mismatch") {
			t.Fatalf("rc = %d, want a checksum mismatch refusal\n%s", r.RC, r.Stderr)
		}
		assertNothingInstalled(t, h)
	})

	t.Run("core cannot start", func(t *testing.T) {
		// C-WR-05: a core that exits 126 or 127 (what a noexec temp folder
		// gives) is explained, and nothing is left behind.
		h := newInstallShHome(t)
		bad := m.Copy(t, "9.9.9-test", "no-start-core")
		name := "my-workspace_linux_" + runtime.GOARCH
		body := []byte("#!/nonexistent/mw-interpreter\n")
		if err := os.WriteFile(filepath.Join(bad, name), body, 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		sums, err := os.ReadFile(filepath.Join(bad, "checksums.txt"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(sums), "\n")
		for i, l := range lines {
			if strings.HasSuffix(l, "  "+name) {
				lines[i] = hex.EncodeToString(sum[:]) + "  " + name
			}
		}
		if err := os.WriteFile(filepath.Join(bad, "checksums.txt"), []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+m.URL+"/no-start-core"), curlPipe)
		if r.RC != 126 && r.RC != 127 {
			t.Fatalf("rc = %d, want 126 or 127\n%s", r.RC, r.Stderr)
		}
		for _, want := range []string{"could not run", "noexec", "TMPDIR"} {
			if !strings.Contains(r.Stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, r.Stderr)
			}
		}
		assertNothingInstalled(t, h)
	})

	t.Run("truncated", func(t *testing.T) {
		h := newInstallShHome(t)
		full, err := os.ReadFile(filepath.Join(m.Root, "9.9.9-test", "install.sh"))
		if err != nil {
			t.Fatal(err)
		}
		half := filepath.Join(m.Root, "9.9.9-test", "install-half.sh")
		if err := os.WriteFile(half, full[:len(full)/2], 0o644); err != nil {
			t.Fatal(err)
		}
		m.Requests()
		r := runSh(t, h, installShEnv(h, m.URL+"/9.9.9-test/install-half.sh", flags, "MW_INSTALL_SOURCE="+src), curlPipe)
		t.Logf("truncated script: rc = %d", r.RC)
		assertNothingInstalled(t, h)
		if reqs := m.Requests(); len(reqs) != 1 {
			t.Errorf("a truncated script downloaded something: %v", reqs)
		}
	})

	t.Run("unsupported CPU", func(t *testing.T) {
		h := newInstallShHome(t)
		h.WriteFile("fakebin/uname", "#!/bin/sh\ncase \"$1\" in -m) echo armv7l ;; *) echo Linux ;; esac\n")
		if err := os.Chmod(h.Path("fakebin/uname"), 0o755); err != nil {
			t.Fatal(err)
		}
		env := installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+src, "PATH="+h.Path("fakebin")+":/usr/bin:/bin")
		r := runSh(t, h, env, curlPipe)
		if r.RC == 0 || !strings.Contains(r.Stderr, "unsupported CPU: armv7l") {
			t.Fatalf("rc = %d, want an unsupported CPU refusal\n%s", r.RC, r.Stderr)
		}
		assertNothingInstalled(t, h)
	})

	t.Run("no source", func(t *testing.T) {
		h := newInstallShHome(t)
		r := runSh(t, h, installShEnv(h, script, flags), curlPipe)
		if r.RC == 0 || !strings.Contains(r.Stderr, "set MW_INSTALL_SOURCE") {
			t.Fatalf("rc = %d, want the no-source refusal\n%s", r.RC, r.Stderr)
		}
		assertNothingInstalled(t, h)
	})

	t.Run("version placeholder without MW_VERSION", func(t *testing.T) {
		h := newInstallShHome(t)
		r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+m.URL+"/{version}"), curlPipe)
		if r.RC == 0 || !strings.Contains(r.Stderr, "set MW_VERSION too") {
			t.Fatalf("rc = %d, want the {version} refusal\n%s", r.RC, r.Stderr)
		}
		assertNothingInstalled(t, h)
	})

	t.Run("plain http refused", func(t *testing.T) {
		// C-WR-01: http only for loopback hosts; the mirror is on 127.0.0.1, so
		// the other tests keep working. Nothing is downloaded for a refusal.
		for _, bad := range []string{"http://mirror.example.com/9.9.9-test", "http://127.0.0.1.example.com/9.9.9-test"} {
			h := newInstallShHome(t)
			m.Requests()
			r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+bad), curlPipe)
			if r.RC == 0 || !strings.Contains(r.Stderr, "plain http is refused") {
				t.Fatalf("%s: rc = %d, want the plain http refusal\n%s", bad, r.RC, r.Stderr)
			}
			assertNothingInstalled(t, h)
			if reqs := m.Requests(); len(reqs) != 1 || reqs[0] != "/9.9.9-test/install.sh" {
				t.Errorf("%s: mirror requests = %v, want only the script", bad, reqs)
			}
		}
	})

	t.Run("bad version", func(t *testing.T) {
		h := newInstallShHome(t)
		m.Requests()
		r := runSh(t, h, installShEnv(h, script, flags,
			"MW_INSTALL_SOURCE="+m.URL+"/{version}", "MW_VERSION=1.0;rm"), curlPipe)
		if r.RC == 0 || !strings.Contains(r.Stderr, "MW_VERSION may hold only") {
			t.Fatalf("rc = %d, want the version charset refusal\n%s", r.RC, r.Stderr)
		}
		assertNothingInstalled(t, h)
		// The script itself is the only request: nothing was downloaded.
		if reqs := m.Requests(); len(reqs) != 1 || reqs[0] != "/9.9.9-test/install.sh" {
			t.Errorf("mirror requests = %v, want only the script", reqs)
		}
	})
}

// TestInstallShBusybox: the busybox one-shot (alpine, no curl) installs
// through busybox wget and ash, and refuses a damaged core.
func TestInstallShBusybox(t *testing.T) {
	if Lane() != "busybox" {
		t.Skip("runs in the busybox one-shot only (make test-install-oneshots)")
	}
	RequireContainer(t)
	for _, p := range []string{"/usr/bin/curl", "/bin/curl", "/usr/local/bin/curl"} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s exists: the busybox image must not have curl", p)
		}
	}
	m := startMirror(t)
	script := m.URL + "/9.9.9-test/install.sh"
	const flags = "--addons repo --yes --no-hook"

	t.Run("ok", func(t *testing.T) {
		h := newInstallShHome(t)
		src := m.URL + "/9.9.9-test"
		m.Requests()
		r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+src), wgetPipe)
		if r.RC != 0 {
			t.Fatalf("rc = %d\n%s", r.RC, r.Stderr)
		}
		rec := assertInstalled(t, h, ".local", "9.9.9-test")
		if rec.Core != nil && rec.Core.Source != src {
			t.Errorf("core source = %q, want the mirror %q", rec.Core.Source, src)
		}
		reqs := strings.Join(m.Requests(), "\n")
		if !strings.Contains(reqs, "/9.9.9-test/checksums.txt") ||
			!strings.Contains(reqs, "/9.9.9-test/my-workspace_linux_"+runtime.GOARCH) {
			t.Errorf("wget did not fetch checksums.txt and the core:\n%s", reqs)
		}
		assertTmpEmpty(t, h)
	})

	t.Run("checksum mismatch", func(t *testing.T) {
		h := newInstallShHome(t)
		bad := m.Copy(t, "9.9.9-test", "bad-core")
		corruptFile(t, filepath.Join(bad, "my-workspace_linux_"+runtime.GOARCH))
		r := runSh(t, h, installShEnv(h, script, flags, "MW_INSTALL_SOURCE="+m.URL+"/bad-core"), wgetPipe)
		if r.RC == 0 || !strings.Contains(r.Stderr, "checksum mismatch") {
			t.Fatalf("rc = %d, want a checksum mismatch refusal\n%s", r.RC, r.Stderr)
		}
		assertNothingInstalled(t, h)
	})
}

// lockBusy is what an installer command says when another holds the lock.
const lockBusy = "another my-workspace install is running"

// startExe starts exe in home h with the home's environment plus extra and
// returns a function that waits for it.
func startExe(t *testing.T, h *Home, exe string, extra []string, args ...string) func() runResult {
	t.Helper()
	cmd := exec.Command(exe, args...)
	cmd.Dir = h.Dir
	cmd.Env = mergeEnv(h.Env(), extra)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s %v: %v", exe, args, err)
	}
	return func() runResult {
		err := cmd.Wait()
		rc := 0
		if err != nil {
			var ee *exec.ExitError
			if !errors.As(err, &ee) {
				t.Fatalf("run %s %v: %v", exe, args, err)
			}
			rc = ee.ExitCode()
		}
		return runResult{RC: rc, Stderr: stderr.String()}
	}
}

// okOrBusy reports whether r is a success, or exit 1 with the lock message.
func okOrBusy(t *testing.T, what string, r runResult) bool {
	t.Helper()
	switch {
	case r.RC == 0:
		return true
	case r.RC == 1 && strings.Contains(r.Stderr, lockBusy):
		t.Logf("%s: %s", what, lockBusy)
		return false
	}
	t.Errorf("%s: rc = %d, want 0 or 1 with %q\n%s", what, r.RC, lockBusy, r.Stderr)
	return false
}

// TestInstallConcurrent (research Pitfall 9): installer commands started at
// the same time in one home either both finish or one reports the lock;
// installed.yaml parses afterwards and holds every add-on whose command
// succeeded (Plans 09 and 10 share one lock and one locked record write).
func TestInstallConcurrent(t *testing.T) {
	RequireContainer(t)
	if Lane() == "busybox" {
		t.Skip("the busybox one-shot runs TestInstallShBusybox")
	}
	const rounds = 3

	t.Run("two installs", func(t *testing.T) {
		for i := 0; i < rounds; i++ {
			h := NewHome(t)
			args := []string{"install", "--addons", "repo", "--yes", "--no-hook"}
			wa := startExe(t, h, embeddedCore, installEnv, args...)
			wb := startExe(t, h, embeddedCore, installEnv, args...)
			a, b := wa(), wb()
			okA, okB := okOrBusy(t, "install A", a), okOrBusy(t, "install B", b)
			rec := loadRecord(t, h)
			if okA || okB {
				if rec.Core == nil || rec.Core.Version != "9.9.9-test" {
					t.Errorf("round %d: record core = %+v", i, rec.Core)
				}
				if _, ok := rec.Addons["repo"]; !ok {
					t.Errorf("round %d: record lacks repo: %+v", i, rec.Addons)
				}
				if cfg := enableConfigOf(t, h); !strings.Contains(cfg, "  repo:\n    enabled: true") {
					t.Errorf("round %d: repo not enabled:\n%s", i, cfg)
				}
			} else {
				t.Errorf("round %d: neither install finished", i)
			}
		}
	})

	t.Run("install and addons install", func(t *testing.T) {
		for i := 0; i < rounds; i++ {
			h := NewHome(t)
			if r := runExe(t, h, embeddedCore, installEnv, "install", "--addons", "none", "--yes", "--no-hook"); r.RC != 0 {
				t.Fatalf("core-only install: rc = %d\n%s", r.RC, r.Stderr)
			}
			core := h.Path(".local/bin/my-workspace")
			env := append([]string{fakePATH}, installEnv...)
			wa := startExe(t, h, embeddedCore, env, "install", "--addons", "repo", "--yes", "--no-hook")
			wb := startExe(t, h, core, env, "addons", "install", "rbt", "--yes", "--allow-shadow", "rbt")
			a, b := wa(), wb()
			okA, okB := okOrBusy(t, "install --addons repo", a), okOrBusy(t, "addons install rbt", b)
			rec := loadRecord(t, h)
			cfg := enableConfigOf(t, h)
			for _, c := range []struct {
				ok   bool
				name string
			}{{okA, "repo"}, {okB, "rbt"}} {
				if !c.ok {
					continue
				}
				if _, ok := rec.Addons[c.name]; !ok {
					t.Errorf("round %d: %s exited 0 but the record lacks it: %+v", i, c.name, rec.Addons)
				}
				if !strings.Contains(cfg, "  "+c.name+":\n    enabled: true") {
					t.Errorf("round %d: %s exited 0 but is not enabled:\n%s", i, c.name, cfg)
				}
			}
			if rec.Core == nil {
				t.Errorf("round %d: the record lost the core", i)
			}
		}
	})
}

// enableConfigOf reads the home's config.yaml, or "" when there is none.
func enableConfigOf(t *testing.T, h *Home) string {
	t.Helper()
	b, err := os.ReadFile(h.Path(".config/my-workspace/config.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestInstallArch (D-09, INST-01): the core and every add-on record the CPU
// the lane runs on, and a download fetches only that CPU's assets.
func TestInstallArch(t *testing.T) {
	RequireContainer(t)
	if Lane() == "busybox" {
		t.Skip("the busybox one-shot runs TestInstallShBusybox")
	}
	t.Logf("lane %s: GOARCH %s", Lane(), runtime.GOARCH)
	m := startMirror(t)
	h := NewHome(t)
	env := append([]string{fakePATH}, installEnv...)
	if r := runExe(t, h, embeddedCore, env, "install", "--addons", "all", "--allow-shadow", "rbt", "--allow-shadow", "kubectl", "--yes", "--no-hook"); r.RC != 0 {
		t.Fatalf("install: rc = %d\n%s", r.RC, r.Stderr)
	}
	core := h.Path(".local/bin/my-workspace")
	m.Requests()
	if r := runExe(t, h, core, env, "addons", "install", "repo@9.9.8-test", "--from", m.URL+"/{version}", "--yes"); r.RC != 0 {
		t.Fatalf("addons install repo@9.9.8-test: rc = %d\n%s", r.RC, r.Stderr)
	}
	rec := loadRecord(t, h)
	if rec.Core == nil || rec.Core.Arch != runtime.GOARCH {
		t.Errorf("core arch = %+v, want %s", rec.Core, runtime.GOARCH)
	}
	for _, n := range []string{"repo", "rbt", "kube"} {
		if a, ok := rec.Addons[n]; !ok || a.Arch != runtime.GOARCH {
			t.Errorf("add-on %s = %+v (recorded %v), want arch %s", n, a, ok, runtime.GOARCH)
		}
	}
	if a := rec.Addons["repo"]; a.Version != "9.9.8-test" {
		t.Errorf("repo version = %q, want 9.9.8-test", a.Version)
	}
	reqs := m.Requests()
	assets := 0
	for _, p := range reqs {
		if !strings.Contains(p, "_linux_") {
			continue
		}
		assets++
		if !strings.HasSuffix(p, "_linux_"+runtime.GOARCH) {
			t.Errorf("fetched another CPU's asset: %s", p)
		}
	}
	if assets == 0 {
		t.Errorf("no asset was fetched: %v", reqs)
	}
}
