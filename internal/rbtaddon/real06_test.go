package rbtaddon

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The fixtures under test/fixtures/rbt06-real are what real RBTools 0.6.3 printed
// against the real local Review Board of the manual sandbox (Phase 4.1, plan 05),
// copied byte for byte. These are characterization tests (D-24, fake vs real
// honesty): the wrapper's parser must read the real successful post and refuse the
// real failures, and the fake rbt the automated lanes use must print exactly what
// the real rbt prints.

const real06Dir = "../../test/fixtures/rbt06-real"

// real06Files returns the file names in the fixture directory that match re, and
// fails the test when there is none, so a renamed or missing fixture is loud.
func real06Files(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()
	entries, err := os.ReadDir(real06Dir)
	if err != nil {
		t.Fatalf("read %s: %v", real06Dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && re.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		t.Fatalf("no fixture in %s matches %s", real06Dir, re)
	}
	return names
}

func readReal06(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(real06Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// postedLineRE finds the number a real success transcript announces.
var postedLineRE = regexp.MustCompile(`(?m)^Review request #([0-9]+) posted\.$`)

// TestRealRbt06Posted: parsePosted reads real rbt 0.6's successful post. The
// selector takes a release number right after `post-`, so the denied and the
// duplicate transcripts never match.
func TestRealRbt06Posted(t *testing.T) {
	for _, name := range real06Files(t, regexp.MustCompile(`^post-(0\.6(\.[0-9]+)?)\.txt$`)) {
		t.Run(name, func(t *testing.T) {
			out := readReal06(t, name)
			m := postedLineRE.FindSubmatch(out)
			if m == nil {
				t.Fatalf("%s has no `Review request #N posted.` line:\n%s", name, out)
			}
			want, _ := strconv.Atoi(string(m[1]))
			id, url, server, ok := parsePosted(out)
			if !ok {
				t.Fatalf("parsePosted refused the real transcript:\n%s", out)
			}
			if id != want {
				t.Errorf("id = %d, want %d", id, want)
			}
			if wantURL := "http://reviewboard.test/r/" + string(m[1]) + "/"; url != wantURL {
				t.Errorf("reviewURL = %q, want %q", url, wantURL)
			}
			if server != "http://reviewboard.test" {
				t.Errorf("server = %q, want http://reviewboard.test", server)
			}
		})
	}
}

// TestRealRbt06NotPosted: the real refused `post -r` and the real repeated commit
// (HTTP 409) print no posted line, and parsePosted must not invent one. stdout and
// stderr are together in these files, which is the worst case for the parser.
func TestRealRbt06NotPosted(t *testing.T) {
	for _, pattern := range []string{
		`^post-r-denied-(0\.6(\.[0-9]+)?)\.txt$`,
		`^post-dup-(0\.6(\.[0-9]+)?)\.txt$`,
	} {
		for _, name := range real06Files(t, regexp.MustCompile(pattern)) {
			t.Run(name, func(t *testing.T) {
				out := readReal06(t, name)
				if id, url, server, ok := parsePosted(out); ok {
					t.Fatalf("parsePosted = (%d, %q, %q, true) on a transcript that posted nothing:\n%s", id, url, server, out)
				}
			})
		}
	}
}

// TestRealRbt06AuthBanner: what every pinned release prints on stdout when `rbt
// post` has no login cookie (F-01, D-29): a newline, the line
// `==> HTTP Authentication Required` and the line `Enter authorization information
// for "Web API" at <host>`, and nothing else; its `Username: ` prompt goes to
// stderr, so it is not in these files. The text is the same in every release.
func TestRealRbt06AuthBanner(t *testing.T) {
	const want063 = "auth-banner-0.6.3.txt"
	ref := readReal06(t, want063)
	re := regexp.MustCompile(`^Enter authorization information for "Web API" at [a-z0-9.]+$`)
	for _, name := range real06Files(t, regexp.MustCompile(`^auth-banner-(0\.6(\.[0-9]+)?)\.txt$`)) {
		t.Run(name, func(t *testing.T) {
			out := readReal06(t, name)
			if !bytes.HasPrefix(out, []byte("\n")) || !bytes.HasSuffix(out, []byte("\n")) {
				t.Fatalf("%s does not start and end with a newline: %q", name, out)
			}
			lines := strings.Split(strings.TrimSuffix(string(out[1:]), "\n"), "\n")
			if len(lines) != 2 || lines[0] != "==> HTTP Authentication Required" || !re.MatchString(lines[1]) {
				t.Errorf("%s = %q, want the login line and the `Enter authorization information` line", name, out)
			}
			if !bytes.Equal(out, ref) {
				t.Errorf("%s differs from %s:\n %q\n %q", name, want063, out, ref)
			}
		})
	}
}

// real06Releases are the two RBTools releases the 04.1 sandbox lanes pin: 0.6.3 in
// the latest lane (Debian trixie) and 0.6 in the min lane (Rocky Linux 8).
var real06Releases = []string{"0.6.3", "0.6"}

// TestRealRbt06NoAPIToken: neither pinned release knows `--api-token` (D-27,
// RBT-24). The post-help-<release>.txt files are `rbt post --help` (stdout and
// stderr, byte for byte) and the api-token-rejected-<release>.txt files are the
// stderr of `rbt post --api-token x` plus a final `exit status: <n>` line, both run
// in throwaway containers of the 04.1 sandbox images (mw-sandbox-latest with
// RBTools 0.6.3, the min lane built with RBTools 0.6), outside any repository and
// without a server. These are plain string checks; the probe that reads a help for
// the option is tested against the same files where it lives.
func TestRealRbt06NoAPIToken(t *testing.T) {
	for _, rel := range real06Releases {
		t.Run(rel, func(t *testing.T) {
			help, err := os.ReadFile(filepath.Join(real06Dir, "post-help-"+rel+".txt"))
			if err != nil {
				t.Errorf("real `rbt post --help` of %s not captured: %v", rel, err)
			} else {
				if bytes.Contains(help, []byte("--api-token")) {
					t.Errorf("post-help-%s.txt names --api-token, which RBTools %s does not have:\n%s", rel, rel, help)
				}
				if !bytes.Contains(help, []byte("--server")) {
					t.Errorf("post-help-%s.txt has no --server option, so it is not the real post help:\n%s", rel, help)
				}
			}
			rej, err := os.ReadFile(filepath.Join(real06Dir, "api-token-rejected-"+rel+".txt"))
			if err != nil {
				t.Errorf("real `rbt post --api-token x` of %s not captured: %v", rel, err)
				return
			}
			if !bytes.Contains(rej, []byte("unrecognized arguments: --api-token")) {
				t.Errorf("api-token-rejected-%s.txt does not refuse --api-token:\n%s", rel, rej)
			}
			if !regexp.MustCompile(`(?m)^exit status: 2\n\z`).Match(rej) {
				t.Errorf("api-token-rejected-%s.txt does not end with the line `exit status: 2`:\n%s", rel, rej)
			}
		})
	}
}

// TestFakeMatchesRealRbt06: the fake rbt of the automated lanes (mw-fake-argv, run
// under the name rbt) prints, byte for byte, what the real rbt printed: the post
// output on stdout and `--version` on stderr.
func TestFakeMatchesRealRbt06(t *testing.T) {
	realPost := readReal06(t, "post-0.6.3.txt")
	realVersion := readReal06(t, "version-0.6.3.txt")
	m := postedLineRE.FindSubmatch(realPost)
	if m == nil {
		t.Fatalf("post-0.6.3.txt has no posted line:\n%s", realPost)
	}

	fake, err := filepath.Abs("../../test/fixtures/bin/mw-fake-argv")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rbt := filepath.Join(dir, "rbt")
	if err := os.Symlink(fake, rbt); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"MW_FAKE_LOG=" + filepath.Join(dir, "fake.log"),
		"MW_FAKE_RBT_RR=" + string(m[1]),
		"MW_FAKE_RBT_URL=http://reviewboard.test",
		"PATH=/usr/bin:/bin",
	}
	run := func(args ...string) (stdout, stderr []byte) {
		t.Helper()
		var so, se bytes.Buffer
		cmd := exec.Command(rbt, args...)
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = &so, &se
		if err := cmd.Run(); err != nil {
			t.Fatalf("fake rbt %s: %v (stderr %q)", strings.Join(args, " "), err, se.String())
		}
		return so.Bytes(), se.Bytes()
	}

	stdout, _ := run("post")
	if !bytes.Equal(stdout, realPost) {
		t.Errorf("fake `rbt post` stdout differs from real 0.6.3:\n fake: %q\n real: %q", stdout, realPost)
	}
	// The login banner: the fake's auth mode prints what real rbt printed with no
	// login cookie, on stdout, and asks for the user name on stderr.
	realBanner := readReal06(t, "auth-banner-0.6.3.txt")
	authEnv := append(append([]string(nil), env...), "MW_FAKE_RBT_PROMPT=auth")
	authEnv = slices.DeleteFunc(authEnv, func(e string) bool { return strings.HasPrefix(e, "MW_FAKE_RBT_RR=") })
	var aso, ase bytes.Buffer
	authCmd := exec.Command(rbt, "post")
	authCmd.Env = authEnv
	authCmd.Stdin = strings.NewReader("")
	authCmd.Stdout, authCmd.Stderr = &aso, &ase
	if err := authCmd.Run(); err != nil {
		t.Fatalf("fake rbt post (auth): %v (stderr %q)", err, ase.String())
	}
	if !bytes.Equal(aso.Bytes(), realBanner) {
		t.Errorf("fake `rbt post` auth banner differs from real 0.6.3:\n fake: %q\n real: %q", aso.Bytes(), realBanner)
	}
	if !strings.HasPrefix(ase.String(), "Username: ") {
		t.Errorf("fake `rbt post` auth stderr = %q, want it to start with %q", ase.String(), "Username: ")
	}

	_, stderr := run("--version")
	if !bytes.Equal(stderr, realVersion) {
		t.Errorf("fake `rbt --version` stderr differs from real 0.6.3:\n fake: %q\n real: %q", stderr, realVersion)
	}

	// --api-token: real 0.6.3 has no such option. The fake reads the real post help
	// from MW_FAKE_RBT_POST_HELP (the lanes install it as
	// /opt/mw/fixtures/rbt-post-help.txt), and MW_FAKE_RBT_API_TOKEN=1 makes it play a
	// later rbt that lists `--api-token TOKEN` among its server options.
	helpPath, err := filepath.Abs(filepath.Join(real06Dir, "post-help-0.6.3.txt"))
	if err != nil {
		t.Fatal(err)
	}
	realHelp := readReal06(t, "post-help-0.6.3.txt")
	realRejected := readReal06(t, "api-token-rejected-0.6.3.txt")
	statusAt := bytes.LastIndex(realRejected, []byte("exit status: "))
	if statusAt < 0 {
		t.Fatalf("api-token-rejected-0.6.3.txt has no `exit status:` line:\n%s", realRejected)
	}
	realRejectedStderr := realRejected[:statusAt]
	tokenEnv := append(append([]string(nil), env...), "MW_FAKE_RBT_POST_HELP="+helpPath)
	runRC := func(extra []string, args ...string) (stdout, stderr []byte, rc int) {
		t.Helper()
		var so, se bytes.Buffer
		cmd := exec.Command(rbt, args...)
		cmd.Env = append(append([]string(nil), tokenEnv...), extra...)
		cmd.Stdout, cmd.Stderr = &so, &se
		err := cmd.Run()
		var ee *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &ee):
			rc = ee.ExitCode()
		default:
			t.Fatalf("fake rbt %s: %v", strings.Join(args, " "), err)
		}
		return so.Bytes(), se.Bytes(), rc
	}

	so, se, rc := runRC(nil, "post", "--api-token", "x")
	if rc != 2 || len(so) != 0 || !bytes.Equal(se, realRejectedStderr) {
		t.Errorf("fake `rbt post --api-token x` = rc %d, stdout %q, stderr %q; want rc 2, no stdout, stderr of real 0.6.3 %q", rc, so, se, realRejectedStderr)
	}
	so, se, rc = runRC(nil, "post", "--help")
	if rc != 0 || len(se) != 0 || !bytes.Equal(so, realHelp) {
		t.Errorf("fake `rbt post --help` = rc %d, stderr %q, stdout differs from real 0.6.3:\n fake: %q\n real: %q", rc, se, so, realHelp)
	}

	so, se, rc = runRC([]string{"MW_FAKE_RBT_API_TOKEN=1"}, "post", "-h")
	if rc != 0 || len(se) != 0 {
		t.Errorf("fake `rbt post -h` with MW_FAKE_RBT_API_TOKEN=1 = rc %d, stderr %q; want rc 0, no stderr", rc, se)
	}
	block := serverOptionsBlock(so)
	if block == "" {
		t.Fatalf("fake `rbt post -h` with MW_FAKE_RBT_API_TOKEN=1 has no `Review Board Server Options:` block:\n%s", so)
	}
	if !regexp.MustCompile(`(?m)^  --api-token TOKEN +\S`).MatchString(block) {
		t.Errorf("server options of the later rbt lack the line `  --api-token TOKEN ...`:\n%s", block)
	}
	serverLine := regexp.MustCompile(`(?m)^  --server SERVER .*$`).Find(realHelp)
	if serverLine == nil {
		t.Fatalf("post-help-0.6.3.txt has no `--server SERVER` line:\n%s", realHelp)
	}
	if !strings.Contains(block, string(serverLine)+"\n") {
		t.Errorf("server options of the later rbt lack the real --server line %q:\n%s", serverLine, block)
	}
	if got, want := bytes.Count(so, []byte("\n")), bytes.Count(realHelp, []byte("\n"))+1; got != want {
		t.Errorf("later rbt help has %d lines, want the real %d plus the --api-token line", got, want-1)
	}
	so, se, rc = runRC([]string{"MW_FAKE_RBT_API_TOKEN=1"}, "post", "--api-token", "x")
	if rc != 0 || len(se) != 0 || !bytes.Equal(so, realPost) {
		t.Errorf("fake `rbt post --api-token x` with MW_FAKE_RBT_API_TOKEN=1 = rc %d, stderr %q, stdout %q; want the normal post", rc, se, so)
	}
}

// serverOptionsBlock returns the `Review Board Server Options:` section of a post
// help, up to the next section heading (a line that starts with a letter), or "".
func serverOptionsBlock(help []byte) string {
	_, rest, ok := strings.Cut(string(help), "\nReview Board Server Options:\n")
	if !ok {
		return ""
	}
	if loc := regexp.MustCompile(`(?m)^[A-Za-z]`).FindStringIndex(rest); loc != nil {
		rest = rest[:loc[0]]
	}
	return rest
}
