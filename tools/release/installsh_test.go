package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	testDefaultSource = "https://github.com/o/r/releases/download/v{version}"
	testLatestSource  = "https://github.com/o/r/releases/latest/download"
)

func stampOrFail(t *testing.T, def, latest string) []byte {
	t.Helper()
	out, err := stampInstallSh(installShTemplate, def, latest)
	if err != nil {
		t.Fatalf("stampInstallSh(%q, %q): %v", def, latest, err)
	}
	return out
}

func TestInstallShStamped(t *testing.T) {
	if !bytes.Contains(installShTemplate, []byte("__MW_DEFAULT_SOURCE__")) ||
		!bytes.Contains(installShTemplate, []byte("__MW_LATEST_SOURCE__")) {
		t.Fatal("template lacks the __MW_ tokens")
	}
	out := stampOrFail(t, testDefaultSource, testLatestSource)
	if bytes.Contains(out, []byte("__MW_")) {
		t.Errorf("stamped output still holds a __MW_ token")
	}
	for _, v := range []string{testDefaultSource, testLatestSource} {
		if !bytes.Contains(out, []byte("'"+v+"'")) {
			t.Errorf("stamped output lacks '%s' in single quotes", v)
		}
	}

	// The subcommand writes the same bytes with mode 0755.
	dst := filepath.Join(t.TempDir(), "install.sh")
	args := []string{"--out", dst, "--default-source", testDefaultSource, "--latest-source", testLatestSource}
	if code := runInstallSh(args); code != 0 {
		t.Fatalf("installsh %q: exit %d", args, code)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, out) {
		t.Error("installsh output differs from stampInstallSh")
	}
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("install.sh mode = %v, want 0755", fi.Mode().Perm())
	}
}

func TestInstallShEmptySources(t *testing.T) {
	out := stampOrFail(t, "", "")
	if bytes.Contains(out, []byte("__MW_")) {
		t.Error("stamped output still holds a __MW_ token")
	}
	if !bytes.Contains(out, []byte("default_source=''")) || !bytes.Contains(out, []byte("latest_source=''")) {
		t.Error("empty sources are not stamped as ''")
	}
	if !bytes.Contains(out, []byte("set MW_INSTALL_SOURCE")) {
		t.Error("the script does not tell an unstamped copy's user to set MW_INSTALL_SOURCE")
	}
}

func TestInstallShRefusesBadSource(t *testing.T) {
	bad := []string{
		"https://example.com/o'r",
		"https://example.com/$(id)",
		"https://example.com/$HOME",
		"https://example.com/`id`",
		"https://example.com/a b",
		"https://example.com/a\tb",
		"https://example.com/a\nb",
		"https://example.com/a\\b",
		`https://example.com/a"b`,
		"ftp://example.com/r",
		"/srv/mirror",
		"example.com/r",
		"https://",
		"https://fake-user:fake-pass-for-tests@example.com/r",
		// C-WR-01: plain http is only for loopback hosts.
		"http://example.com/r",
		"http://127.0.0.1.example.com/r",
		"http://localhost.example.com/r",
		"http://128.0.0.1/r",
		"http://0.0.0.0/r",
		"http://[::2]:8080/r",
		"http://127.1/r",
	}
	for _, v := range bad {
		if _, err := stampInstallSh(installShTemplate, v, testLatestSource); err == nil {
			t.Errorf("default source %q accepted", v)
		}
		if _, err := stampInstallSh(installShTemplate, testDefaultSource, v); err == nil {
			t.Errorf("latest source %q accepted", v)
		}
	}
	if code := runInstallSh([]string{"--out", filepath.Join(t.TempDir(), "x"), "--default-source", bad[0]}); code == 0 {
		t.Error("installsh accepted a quote in --default-source")
	}
}

// loopbackHTTP are the plain http sources install.sh and the stamping accept
// (C-WR-01): 127.0.0.0/8, ::1 and localhost, with or without a port.
var loopbackHTTP = []string{
	"http://127.0.0.1/r",
	"http://127.0.0.1:8080/r/{version}",
	"http://127.1.2.3:9/r",
	"http://localhost/r",
	"http://localhost:8080/r",
	"http://[::1]:8080/r",
	"http://[::1]/r",
}

func TestInstallShAcceptsLoopbackHTTP(t *testing.T) {
	for _, v := range loopbackHTTP {
		if _, err := stampInstallSh(installShTemplate, v, v); err != nil {
			t.Errorf("loopback source %q refused: %v", v, err)
		}
	}
}

// installShShells are the shells the script is run under on the host.
func installShShells(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, shell := range []string{"sh", "dash", "bash"} {
		if exe, err := exec.LookPath(shell); err == nil {
			out = append(out, exe)
		} else if shell == "sh" {
			t.Fatal("no sh on PATH")
		}
	}
	return out
}

// shRun is the result of runInstallShFuncs.
type shRun struct {
	RC             int
	Stdout, Stderr string
}

// runInstallShFuncs loads the stamped script without its final main call
// into shell and runs body after it, in a clean environment plus env. The
// script defines functions only, so this reaches pick_source and fetch
// without a Linux host.
func runInstallShFuncs(t *testing.T, shell string, env []string, body string) shRun {
	t.Helper()
	lib := bytes.TrimSuffix(stampOrFail(t, testDefaultSource, testLatestSource), []byte("main \"$@\"\n"))
	if bytes.Contains(lib, []byte("main \"$@\"")) {
		t.Fatal("install.sh does not end with the main call")
	}
	p := filepath.Join(t.TempDir(), "lib.sh")
	if err := os.WriteFile(p, lib, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shell, "-c", ". '"+p+"'\n"+body)
	cmd.Env = append([]string{"HOME=" + t.TempDir()}, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	res := shRun{}
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%q: %v", cmd.Args, err)
		}
		res.RC = ee.ExitCode()
	}
	res.Stdout, res.Stderr = stdout.String(), stderr.String()
	return res
}

func TestInstallShHTTPPolicy(t *testing.T) {
	bad := []string{
		"http://example.com/r",
		"http://127.0.0.1.example.com/r",
		"http://localhost.example.com/r",
		"http://128.0.0.1/r",
		"http://0.0.0.0/r",
		"http://[::2]:8080/r",
		"http://127.1/r",
		"http://127.0.0.01/r",
		"http://127.0.0.256/r",
		"http://127.0.0.1@example.com/r",
		"http://localhost@example.com/r",
		"http://LOCALHOST/r",
		"http://",
	}
	for _, shell := range installShShells(t) {
		for _, v := range loopbackHTTP {
			r := runInstallShFuncs(t, shell, []string{"MW_INSTALL_SOURCE=" + v, "MW_VERSION=0.1.0"},
				`pick_source; printf '%s' "$src"`)
			want := strings.ReplaceAll(v, "{version}", "0.1.0")
			if r.RC != 0 || r.Stdout != want {
				t.Errorf("%s: loopback %q: rc = %d, src %q, want %q\n%s", shell, v, r.RC, r.Stdout, want, r.Stderr)
			}
		}
		for _, v := range bad {
			r := runInstallShFuncs(t, shell, []string{"MW_INSTALL_SOURCE=" + v}, `pick_source; printf '%s' "$src"`)
			if r.RC == 0 || !strings.Contains(r.Stderr, "plain http") {
				t.Errorf("%s: %q: rc = %d, want a plain http refusal\n%s%s", shell, v, r.RC, r.Stdout, r.Stderr)
			}
		}
		r := runInstallShFuncs(t, shell, []string{"MW_INSTALL_SOURCE=https://example.com/r"}, `pick_source; printf '%s' "$src"`)
		if r.RC != 0 || r.Stdout != "https://example.com/r" {
			t.Errorf("%s: https source: rc = %d, src %q\n%s", shell, r.RC, r.Stdout, r.Stderr)
		}
	}
}

// funcOpenRE and funcEndRE are the only function opener and closer forms the
// shape scanner accepts at the start of a line.
var (
	funcOpenRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*\(\) \{$`)
	funcEndRE  = regexp.MustCompile(`^\}$`)
)

func TestInstallShShape(t *testing.T) {
	for name, body := range map[string][]byte{
		"template": installShTemplate,
		"stamped":  stampOrFail(t, testDefaultSource, testLatestSource),
	} {
		t.Run(name, func(t *testing.T) {
			lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
			if !strings.HasPrefix(lines[0], "#!/bin/sh") {
				t.Errorf("first line %q is not #!/bin/sh", lines[0])
			}
			last := len(lines) - 1
			for last >= 0 && strings.TrimSpace(lines[last]) == "" {
				last--
			}
			if last < 0 || lines[last] != `main "$@"` {
				t.Fatalf(`last non-blank line is not main "$@"`)
			}
			inFunc, funcs := false, 0
			for i, l := range lines[:last] {
				switch {
				case inFunc && funcEndRE.MatchString(l):
					inFunc = false
				case inFunc:
					if funcOpenRE.MatchString(l) {
						t.Errorf("line %d: function opened inside a function: %q", i+1, l)
					}
				case funcOpenRE.MatchString(l):
					inFunc = true
					funcs++
				case strings.TrimSpace(l) == "", strings.HasPrefix(l, "#"), l == "set -eu":
				default:
					t.Errorf("line %d: top-level command outside a function: %q", i+1, l)
				}
			}
			if inFunc {
				t.Error("a function is not closed before the final call")
			}
			if funcs == 0 {
				t.Error("no functions found")
			}
		})
	}
}

func TestInstallShSyntax(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string][]byte{
		"stamped": stampOrFail(t, testDefaultSource, testLatestSource),
		"empty":   stampOrFail(t, "", ""),
	} {
		p := filepath.Join(dir, name+".sh")
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, shell := range []string{"sh", "dash", "bash"} {
			exe, err := exec.LookPath(shell)
			if err != nil {
				if shell == "sh" {
					t.Fatal("no sh on PATH")
				}
				continue
			}
			argv := []string{exe, "-n", p}
			if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
				t.Errorf("%q: %v\n%s", argv, err, out)
			}
		}
	}
}

// fakeFetchTool writes an executable shell script named name into dir that
// records its arguments, one per line, in dir/name.args and exits 0. A wget
// answers --help like GNU wget when gnuWget is set, like busybox otherwise.
func fakeFetchTool(t *testing.T, dir, name string, gnuWget bool) string {
	t.Helper()
	body := "#!/bin/sh\n"
	if name == "wget" {
		help := "BusyBox v1.36 multi-call binary.\\n\\nUsage: wget [-qc] URL"
		if gnuWget {
			help = "GNU Wget 1.21\\n  --https-only  follow only secure links"
		}
		body += "case \"$1\" in --help) printf '" + help + "\\n' >&2; exit 1;; esac\n"
	}
	rec := filepath.Join(dir, name+".args")
	body += "printf '%s\\n' \"$@\" > '" + rec + "'\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return rec
}

// fetchArgs runs fetch for url under shell with only the fake tool on PATH
// and returns the tool's recorded arguments (one per line).
func fetchArgs(t *testing.T, shell, tool string, gnuWget bool, url string) string {
	t.Helper()
	bin := t.TempDir()
	rec := fakeFetchTool(t, bin, tool, gnuWget)
	r := runInstallShFuncs(t, shell, []string{"PATH=" + bin}, "fetch '"+url+"' /dev/null")
	if r.RC != 0 {
		t.Fatalf("%s: fetch %s with %s: rc = %d\n%s", shell, url, tool, r.RC, r.Stderr)
	}
	b, err := os.ReadFile(rec)
	if err != nil {
		t.Fatalf("%s: %s was not run: %v", shell, tool, err)
	}
	return "\n" + string(b)
}

// C-WR-02: an https source never follows a redirect to another protocol.
func TestInstallShFetchPinsHTTPS(t *testing.T) {
	for _, shell := range installShShells(t) {
		args := fetchArgs(t, shell, "curl", false, "https://example.com/r/checksums.txt")
		for _, want := range []string{"\n--proto\n=https\n", "\n--proto-redir\n=https\n", "\n--tlsv1.2\n"} {
			if !strings.Contains(args, want) {
				t.Errorf("%s: curl for an https source lacks %q:%s", shell, strings.TrimSpace(want), args)
			}
		}
		args = fetchArgs(t, shell, "wget", true, "https://example.com/r/checksums.txt")
		if !strings.Contains(args, "\n--https-only\n") {
			t.Errorf("%s: GNU wget for an https source lacks --https-only:%s", shell, args)
		}
		// busybox wget has no such option: it must not be passed.
		args = fetchArgs(t, shell, "wget", false, "https://example.com/r/checksums.txt")
		if strings.Contains(args, "--https-only") {
			t.Errorf("%s: busybox wget was given --https-only:%s", shell, args)
		}
	}
}

// A loopback http source (the test mirror) must still work: no pinning.
func TestInstallShFetchLoopbackHTTP(t *testing.T) {
	for _, shell := range installShShells(t) {
		args := fetchArgs(t, shell, "curl", false, "http://127.0.0.1:8080/r/checksums.txt")
		for _, bad := range []string{"--proto", "--proto-redir", "--tlsv1.2"} {
			if strings.Contains(args, "\n"+bad+"\n") {
				t.Errorf("%s: curl for a loopback http source has %s:%s", shell, bad, args)
			}
		}
		args = fetchArgs(t, shell, "wget", true, "http://localhost:8080/r/checksums.txt")
		if strings.Contains(args, "--https-only") {
			t.Errorf("%s: GNU wget for a loopback http source has --https-only:%s", shell, args)
		}
	}
}

// fakeLinuxBin returns a directory holding a uname that says Linux x86_64, so
// the whole script can run on a macOS host.
func fakeLinuxBin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	body := "#!/bin/sh\ncase \"$1\" in -m) echo x86_64 ;; *) echo Linux ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "uname"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// runWholeInstallSh runs the stamped script from start to end under shell
// with a folder source whose core is core, and TMPDIR tmp.
func runWholeInstallSh(t *testing.T, shell, tmp string, core []byte) shRun {
	t.Helper()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "my-workspace_linux_amd64"), core, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(core)
	line := hex.EncodeToString(sum[:]) + "  my-workspace_linux_amd64\n"
	if err := os.WriteFile(filepath.Join(src, "checksums.txt"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(script, stampOrFail(t, testDefaultSource, testLatestSource), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shell, script, "--yes")
	cmd.Env = []string{
		"HOME=" + t.TempDir(),
		"PATH=" + fakeLinuxBin(t) + ":/usr/bin:/bin",
		"TMPDIR=" + tmp,
		"MW_INSTALL_SOURCE=" + src,
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	res := shRun{}
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%q: %v", cmd.Args, err)
		}
		res.RC = ee.ExitCode()
	}
	res.Stdout, res.Stderr = stdout.String(), stderr.String()
	return res
}

// C-WR-05: when the downloaded core cannot be started (a noexec temp folder
// gives 126, a missing interpreter 127), the user is told what to do, and
// nothing is left behind.
func TestInstallShExecFailureHint(t *testing.T) {
	core := []byte("#!/nonexistent/mw-interpreter\n")
	checked := 0
	for _, shell := range installShShells(t) {
		tmp := t.TempDir()
		r := runWholeInstallSh(t, shell, tmp, core)
		if ents, _ := os.ReadDir(tmp); len(ents) > 0 {
			t.Errorf("%s: install.sh left %d entries in TMPDIR", shell, len(ents))
		}
		if r.RC != 126 && r.RC != 127 {
			// macOS's bash 3.2 reports a bad interpreter as 1; Linux shells
			// (and the Docker lanes) use 126 or 127.
			t.Logf("%s: exit status %d is not 126 or 127; hint not checked", shell, r.RC)
			continue
		}
		checked++
		for _, want := range []string{"could not run", "noexec", "TMPDIR"} {
			if !strings.Contains(r.Stderr, want) {
				t.Errorf("%s: stderr lacks %q:\n%s", shell, want, r.Stderr)
			}
		}
	}
	if checked == 0 {
		t.Skip("no shell here exits 126 or 127 for a core that cannot start")
	}
}

// The core's own exit status passes through without the noexec hint.
func TestInstallShNoHintOnCoreFailure(t *testing.T) {
	core := []byte("#!/bin/sh\nexit 3\n")
	for _, shell := range installShShells(t) {
		r := runWholeInstallSh(t, shell, t.TempDir(), core)
		if r.RC != 3 || strings.Contains(r.Stderr, "noexec") {
			t.Errorf("%s: rc = %d, stderr %q, want exit 3 and no noexec hint", shell, r.RC, r.Stderr)
		}
	}
}

// The core is downloaded into a folder under TMPDIR, not /tmp.
func TestInstallShHonoursTMPDIR(t *testing.T) {
	core := []byte("#!/bin/sh\nprintf '%s\\n' \"$0\"\n")
	for _, shell := range installShShells(t) {
		tmp, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		r := runWholeInstallSh(t, shell, tmp, core)
		if r.RC != 0 || !strings.HasPrefix(r.Stdout, tmp+"/") {
			t.Errorf("%s: rc = %d, core ran as %q, want a path under %s\n%s", shell, r.RC, r.Stdout, tmp, r.Stderr)
		}
	}
}
