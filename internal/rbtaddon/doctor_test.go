package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

const (
	rbtHelpFixture = "../../test/fixtures/rbt-help.txt"
	listTwoRepos   = `{"profiles":[{"alias":"p72","dir":"prod-7.2","path":"/w/prod-7.2"},{"alias":"p73","dir":"prod-7.3","path":"/w/prod-7.3"},{"dir":"notes","path":"/w/notes"}],"truncated":false}`
	resolveHome    = `{"found":false}`
)

// queryCore is a stand-in `my-workspace` that answers `query repo.list` and
// `query repo.resolve` separately: each with its body and exit status.
func queryCore(t *testing.T, listBody string, listCode int, resolveBody string, resolveCode int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "my-workspace")
	script := fmt.Sprintf(`#!/bin/sh
cat >/dev/null
case "$2" in
repo.list) printf '%%s' '%s'; exit %d ;;
repo.resolve) printf '%%s' '%s'; exit %d ;;
esac
exit 2
`, listBody, listCode, resolveBody, resolveCode)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// doctorEnv is what a __doctor call runs against: an rbt.yaml with the given
// text (and no rbt.reviews.yaml unless a test writes one), real rbt found at
// /usr/local/bin/rbt that answers --version and help from the fixtures, and a core
// that knows the repos. Command names are rb (wrapper), rb-orig (escape hatch) and
// rv (verbs).
type doctorEnv struct {
	ctx     addonsdk.Context
	dir     string
	version func() (string, string, error)
	help    func() (string, string, error)
}

func newDoctorEnv(t *testing.T, yamlText string) *doctorEnv {
	t.Helper()
	t.Setenv("MW_COMMAND_NAMES", `{"review":"rv","rbt":"rb","rbt.original":"rb-orig"}`)
	t.Setenv(envTerminal, "")
	dir := t.TempDir()
	ctx := addonsdk.FromEnv()
	ctx.ConfigDir, ctx.AddonConfig, ctx.StateDir = dir, filepath.Join(dir, "rbt.yaml"), filepath.Join(dir, "state")
	ctx.Core = queryCore(t, listTwoRepos, 0, resolveHome, 0)
	if yamlText != "" {
		if err := os.WriteFile(ctx.AddonConfig, []byte(yamlText), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	helpText, err := os.ReadFile(rbtHelpFixture)
	if err != nil {
		t.Fatal(err)
	}
	e := &doctorEnv{ctx: ctx, dir: dir}
	e.version = func() (string, string, error) { return "", "RBTools 0.6.3\n", nil }
	e.help = func() (string, string, error) { return string(helpText), "", nil }

	oldLook, oldRun := lookRbt, runRbt
	t.Cleanup(func() { lookRbt, runRbt = oldLook, oldRun })
	lookRbt = func() (string, error) { return "/usr/local/bin/rbt", nil }
	runRbt = func(path string, timeout time.Duration, args ...string) (string, string, error) {
		if len(args) > 0 && args[0] == "--version" {
			return e.version()
		}
		if len(args) > 0 && args[0] == "help" {
			return e.help()
		}
		return "", "", fmt.Errorf("unexpected rbt call %q", args)
	}
	return e
}

func (e *doctorEnv) checks(t *testing.T) []protocol.DoctorCheck {
	t.Helper()
	got, err := Doctor(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// all is every message and fix of cs, for "this text never appears" assertions.
func allText(cs []protocol.DoctorCheck) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString(c.Status + "|" + c.Message + "|" + c.Fix + "\n")
	}
	return b.String()
}

func findCheck(cs []protocol.DoctorCheck, status, sub string) (protocol.DoctorCheck, int) {
	n := 0
	var found protocol.DoctorCheck
	for _, c := range cs {
		if c.Status == status && strings.Contains(c.Message, sub) {
			found = c
			n++
		}
	}
	return found, n
}

func wantOne(t *testing.T, cs []protocol.DoctorCheck, status, sub string) protocol.DoctorCheck {
	t.Helper()
	c, n := findCheck(cs, status, sub)
	if n != 1 {
		t.Fatalf("%d %s checks contain %q, want 1:\n%s", n, status, sub, allText(cs))
	}
	return c
}

func wantNone(t *testing.T, cs []protocol.DoctorCheck, status, sub string) {
	t.Helper()
	if _, n := findCheck(cs, status, sub); n != 0 {
		t.Fatalf("%d %s checks contain %q, want none:\n%s", n, status, sub, allText(cs))
	}
}

// writeReviews puts text in the doctor environment's rbt.reviews.yaml.
func writeReviews(t *testing.T, e *doctorEnv, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "rbt.reviews.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

const healthyYAML = `schema: 1
default: work
profiles:
  - name: work
    server: https://rb.work
  - name: other
    server: https://rb.other
links:
  - repo: p72
    profile: work
`

// TestDoctor (D-02, D-14, D-30): what `my-workspace doctor` shows under rbt.
func TestDoctor(t *testing.T) {
	t.Run("a healthy setup has only ok lines, and names the rbt found with its version", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		got := e.checks(t)
		for _, c := range got {
			if c.Status != "ok" {
				t.Errorf("%s check %q (fix %q) in a healthy setup", c.Status, c.Message, c.Fix)
			}
		}
		wantOne(t, got, "ok", "rbt /usr/local/bin/rbt (RBTools 0.6.3)")
		wantOne(t, got, "ok", "no rbt command is shadowed")
		wantOne(t, got, "ok", "repo.resolve is available")
		wantOne(t, got, "ok", "rbt.yaml: 2 profiles, 1 link")
	})

	t.Run("a wrapper verb that is also a real rbt verb is a warning naming both ways in", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		e.help = func() (string, string, error) {
			b, _ := os.ReadFile(rbtHelpFixture)
			return strings.Replace(string(b), "  status\n", "  status\n  update\n  link\n", 1), "", nil
		}
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt update is also a wrapper command")
		for _, want := range []string{"rb update", "rb-orig update"} {
			if !strings.Contains(c.Message+" "+c.Fix, want) {
				t.Errorf("the warning %q (fix %q) lacks %q", c.Message, c.Fix, want)
			}
		}
		wantOne(t, got, "warn", "rbt link is also a wrapper command")
		wantNone(t, got, "ok", "no rbt command is shadowed")
	})

	t.Run("without an escape-hatch function the way in is `command rbt`", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		t.Setenv("MW_COMMAND_NAMES", `{"review":"rv","rbt":"rb"}`)
		e.ctx = addonsdk.FromEnv()
		e.ctx.ConfigDir, e.ctx.AddonConfig, e.ctx.StateDir = e.dir, filepath.Join(e.dir, "rbt.yaml"), filepath.Join(e.dir, "state")
		e.ctx.Core = queryCore(t, listTwoRepos, 0, resolveHome, 0)
		e.help = func() (string, string, error) {
			b, _ := os.ReadFile(rbtHelpFixture)
			return strings.Replace(string(b), "  status\n", "  status\n  update\n", 1), "", nil
		}
		c := wantOne(t, e.checks(t), "warn", "rbt update is also a wrapper command")
		if !strings.Contains(c.Message+" "+c.Fix, "command rbt update") {
			t.Errorf("warning %q (fix %q) lacks `command rbt update`", c.Message, c.Fix)
		}
	})

	t.Run("rbt gone is an error with the fix, and the offline checks still run", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML+"  - repo: nosuch\n    profile: work\n")
		lookRbt = func() (string, error) { return "", errors.New("not found") }
		got := e.checks(t)
		c := wantOne(t, got, "error", "rbt is not on PATH; the rbt wrapper cannot run rbt")
		if c.Fix != "install RBTools, or run: my-workspace addons disable rbt" {
			t.Errorf("fix = %q", c.Fix)
		}
		wantOne(t, got, "warn", "dangling")
		wantOne(t, got, "ok", "rbt.yaml: 2 profiles")
		wantNone(t, got, "ok", "no rbt command is shadowed")
	})

	t.Run("rbt that cannot say its version, or list its commands, is a warning each, with no rbt output in it", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		e.version = func() (string, string, error) { return "secret-token-in-output", "", errors.New("timed out after 3s") }
		e.help = func() (string, string, error) { return "secret-token-in-output", "", errors.New("exit status 2") }
		got := e.checks(t)
		wantOne(t, got, "warn", "rbt /usr/local/bin/rbt did not report its version (timed out after 3s)")
		wantOne(t, got, "warn", "rbt commands not checked: exit status 2")
		if strings.Contains(allText(got), "secret-token") {
			t.Errorf("rbt's output reached the report:\n%s", allText(got))
		}
	})

	t.Run("escapes in rbt's output never reach the report; only a version token and verb names do", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		e.version = func() (string, string, error) { return "", "\x1b[2JRBTools 0.6.3\x1b]0;evil\x07 rest\n", nil }
		e.help = func() (string, string, error) {
			return "The most commonly used commands are:\n  post\n  \x1b[31mevil\n  status\n", "", nil
		}
		got := e.checks(t)
		if strings.ContainsAny(allText(got), "\x1b\x07") {
			t.Errorf("a control character reached the report: %q", allText(got))
		}
		wantOne(t, got, "ok", "(RBTools 0.6.3)")
	})

	t.Run("an rbt.yaml that does not parse is an error naming the line, with the way to edit it", func(t *testing.T) {
		e := newDoctorEnv(t, "schema: 1\nprofiles: [a\n")
		got := e.checks(t)
		c := wantOne(t, got, "error", "rbt.yaml line")
		if c.Fix != "my-workspace config edit rbt" {
			t.Errorf("fix = %q", c.Fix)
		}
		wantOne(t, got, "ok", "rbt /usr/local/bin/rbt")
	})

	t.Run("an rbt.reviews.yaml that does not parse is an error naming the line", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		if err := os.WriteFile(filepath.Join(e.dir, "rbt.reviews.yaml"), []byte("schema: 1\nrequests: [a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := e.checks(t)
		c := wantOne(t, got, "error", "rbt.reviews.yaml line")
		if c.Fix != "my-workspace config edit rbt" {
			t.Errorf("fix = %q", c.Fix)
		}
		wantOne(t, got, "ok", "rbt.yaml: 2 profiles")
	})

	t.Run("a readable rbt.reviews.yaml is counted", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		if err := os.WriteFile(filepath.Join(e.dir, "rbt.reviews.yaml"), []byte(`schema: 1
bugs:
  - id: BUG-1
requests:
  - alias: fix1
    server: https://rb.work
    id: 12
`), 0o600); err != nil {
			t.Fatal(err)
		}
		wantOne(t, e.checks(t), "ok", "rbt.reviews.yaml: 1 alias, 1 bug")
	})

	t.Run("a bug that names a profile rbt.yaml lacks is a warning; one that names a real profile is not", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		writeReviews(t, e, "schema: 1\nbugs:\n  - id: A-1\n    profile: gone\n  - id: A-2\n    profile: work\n  - id: A-3\n")
		got := e.checks(t)
		wantOne(t, got, "warn", "bug A-1: profile gone is not in rbt.yaml; its link uses the active profile's bug_url")
		wantNone(t, got, "warn", "bug A-2")
		wantNone(t, got, "warn", "bug A-3")
	})

	t.Run("a bug ID rbt would split is a warning with the alias fix", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		writeReviews(t, e, "schema: 1\nbugs:\n  - id: A B\n  - id: C,D\n  - id: OK-1\nrequests:\n  - alias: fix1\n    server: https://rb.work\n    id: 12\n    bugs:\n      - A B\n")
		got := e.checks(t)
		c := wantOne(t, got, "warn", "bug A B holds a space or comma, so review update cannot send it to rbt")
		if c.Fix != "rv alias edit fix1 --drop-bug 'A B' --bug <new id>" {
			t.Errorf("fix = %q", c.Fix)
		}
		c = wantOne(t, got, "warn", "bug C,D holds a space or comma")
		if c.Fix != "rv alias edit <alias> --drop-bug C,D --bug <new id>" {
			t.Errorf("fix with no alias = %q", c.Fix)
		}
		wantNone(t, got, "warn", "OK-1")
	})

	t.Run("records with neither problem leave the checks as before", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		writeReviews(t, e, "schema: 1\nbugs:\n  - id: A-1\n    profile: work\n  - id: A-2\nrequests:\n  - alias: fix1\n    server: https://rb.work\n    id: 12\n    bugs:\n      - A-1\n")
		for _, c := range e.checks(t) {
			if c.Status != "ok" {
				t.Errorf("%s check %q in a healthy setup", c.Status, c.Message)
			}
		}
	})

	t.Run("bad profile bug fields are one warning each with the config-edit fix", func(t *testing.T) {
		e := newDoctorEnv(t, `schema: 1
profiles:
  - name: work
    server: https://rb.work
    bug_from_branch: "("
  - name: other
    server: https://rb.other
    bug_url: ftp://x/{id}
  - name: third
    server: https://rb.third
    bug_url: https://x/
  - name: fine
    server: https://rb.fine
    bug_from_branch: '^([A-Z]+-[0-9]+)'
    bug_url: https://jira.example.com/browse/{id}
`)
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt profile work: bug_from_branch is not a valid regular expression")
		if !strings.Contains(c.Message, "; new posts ignore it") || c.Fix != "my-workspace config edit rbt" {
			t.Errorf("check = %+v", c)
		}
		c = wantOne(t, got, "warn", "rbt profile other: bug_url must start with http:// or https://")
		if c.Fix != "my-workspace config edit rbt" {
			t.Errorf("fix = %q", c.Fix)
		}
		wantOne(t, got, "warn", "rbt profile third: bug_url must contain {id}")
		wantNone(t, got, "warn", "rbt profile fine")
	})

	t.Run("profiles without bug fields leave the checks as before", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		for _, c := range e.checks(t) {
			if c.Status != "ok" {
				t.Errorf("%s check %q in a healthy setup", c.Status, c.Message)
			}
		}
	})

	t.Run("a default that names a missing profile is a warning", func(t *testing.T) {
		e := newDoctorEnv(t, "schema: 1\ndefault: ghost\nprofiles:\n  - name: work\n    server: https://rb.work\n")
		c := wantOne(t, e.checks(t), "warn", "default rbt profile ghost does not exist")
		if !strings.Contains(c.Fix, "rv profile use --auto --global") {
			t.Errorf("fix = %q", c.Fix)
		}
	})

	t.Run("a dangling link, a repo two patterns match and a link to a missing profile are one warning each", func(t *testing.T) {
		e := newDoctorEnv(t, `schema: 1
profiles:
  - name: work
    server: https://rb.work
links:
  - repo: nosuch
    profile: work
  - repo: p72
    profile: work
  - repo: "p7*"
    profile: work
  - repo: "*3"
    profile: work
  - repo: notes
    profile: gone
`)
		got := e.checks(t)
		d := wantOne(t, got, "warn", "dangling")
		if !strings.Contains(d.Message, "nosuch") || !strings.Contains(d.Fix, "rv unlink nosuch") {
			t.Errorf("dangling check = %+v", d)
		}
		o := wantOne(t, got, "warn", "repo p73 matches two rbt profile links")
		if !strings.Contains(o.Fix, "rv link p73 <profile>") {
			t.Errorf("overlap fix = %q", o.Fix)
		}
		m := wantOne(t, got, "warn", "names profile gone, which does not exist")
		if !strings.Contains(m.Message, "notes") {
			t.Errorf("missing-profile check = %+v", m)
		}
		// p72 has its own link, so two patterns matching it is not a problem
		wantNone(t, got, "warn", "repo p72 matches")
	})

	t.Run("a pattern link is quoted in the fix", func(t *testing.T) {
		e := newDoctorEnv(t, "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.work\nlinks:\n  - repo: \"q*\"\n    profile: gone\n")
		c := wantOne(t, e.checks(t), "warn", "names profile gone")
		if !strings.Contains(c.Fix, "rv unlink 'q*'") {
			t.Errorf("fix = %q, want the pattern quoted", c.Fix)
		}
	})

	t.Run("a cut-short repo list means dangling links are not judged", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML+"  - repo: nosuch\n    profile: work\n")
		e.ctx.Core = queryCore(t, `{"profiles":[{"alias":"p72","dir":"prod-7.2","path":"/w/p"}],"truncated":true}`, 0, resolveHome, 0)
		got := e.checks(t)
		wantOne(t, got, "warn", "the repo list was cut short")
		wantNone(t, got, "warn", "is dangling")
	})

	t.Run("without the repo add-on, links cannot apply: one warning", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		e.ctx.Core = queryCore(t, ``, 127, ``, 127)
		got := e.checks(t)
		c := wantOne(t, got, "warn", "the repo add-on is not enabled; rbt profile links will not apply")
		if c.Fix != "my-workspace addons enable repo" {
			t.Errorf("fix = %q", c.Fix)
		}
		wantNone(t, got, "warn", "dangling")
	})

	t.Run("without the repo add-on and without links there is nothing to warn about", func(t *testing.T) {
		e := newDoctorEnv(t, "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.work\n")
		e.ctx.Core = queryCore(t, ``, 127, ``, 127)
		got := e.checks(t)
		for _, c := range got {
			if c.Status != "ok" {
				t.Errorf("%s check %q with no links", c.Status, c.Message)
			}
		}
		wantOne(t, got, "ok", "the repo add-on is not enabled")
	})

	t.Run("no core to ask (started by hand) is the same warning", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		e.ctx.Core = ""
		wantOne(t, e.checks(t), "warn", "the repo add-on is not enabled; rbt profile links will not apply")
	})

	t.Run("repo.resolve that fails is a warning of its own", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		e.ctx.Core = queryCore(t, listTwoRepos, 0, ``, 69)
		got := e.checks(t)
		wantOne(t, got, "warn", "repo.resolve failed")
		wantNone(t, got, "ok", "repo.resolve is available")
	})

	t.Run("an extra option that looks secret is named, its value never printed", func(t *testing.T) {
		e := newDoctorEnv(t, `schema: 1
profiles:
  - name: work
    server: https://rb.work
    extra:
      - --password=s3cret
      - --depends-on=12
  - name: other
    server: https://rb.other
    extra:
      - "--password=hunter2"
  - name: third
    server: https://rb.third
    extra:
      - "--api-token=abcdef123"
`)
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt profile work keeps --password in rbt.yaml")
		if !strings.Contains(c.Fix, "rv profile edit work") {
			t.Errorf("fix = %q", c.Fix)
		}
		wantOne(t, got, "warn", "rbt profile other keeps --password in rbt.yaml")
		wantNone(t, got, "warn", "--depends-on")
		// an option rbt 0.6 does not have is left out by the loader, which names the
		// option and never the value
		wantOne(t, got, "warn", "--api-token is not an rbt 0.6 option; put an API token in api_token instead")
		// D-28: the plain-text warning points to the api_token field
		c = wantOne(t, got, "warn", "rbt profile other keeps --password in rbt.yaml in plain text; put an API token in api_token instead: rv profile edit other --api-token=...")
		if !strings.Contains(c.Fix, "rv profile edit other --no-extra") {
			t.Errorf("fix = %q", c.Fix)
		}
		for _, secret := range []string{"s3cret", "hunter2", "abcdef123"} {
			if strings.Contains(allText(got), secret) {
				t.Errorf("the value %q appears in the report:\n%s", secret, allText(got))
			}
		}
	})

	t.Run("a terminal switch that names a missing profile is a warning with the way to clear it", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		t.Setenv(envTerminal, "ghost")
		c := wantOne(t, e.checks(t), "warn", "switch names profile ghost, which does not exist")
		if c.Fix != "rv profile use --auto" {
			t.Errorf("fix = %q", c.Fix)
		}
	})

	t.Run("a terminal switch that names a real profile is fine", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		t.Setenv(envTerminal, "other")
		wantNone(t, e.checks(t), "warn", "switch")
	})

	t.Run("no config path is an error and nothing is run", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		e.ctx.AddonConfig = ""
		if _, err := Doctor(e.ctx); err == nil {
			t.Error("no error")
		}
	})

	t.Run("doctor changes nothing on disk", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		before, _ := os.ReadFile(e.ctx.AddonConfig)
		e.checks(t)
		after, _ := os.ReadFile(e.ctx.AddonConfig)
		if string(before) != string(after) {
			t.Error("rbt.yaml changed")
		}
		if _, err := os.Stat(filepath.Join(e.dir, "rbt.reviews.yaml")); err == nil {
			t.Error("rbt.reviews.yaml was created")
		}
		if _, err := os.Stat(e.ctx.StateDir); err == nil {
			t.Error("the state directory was created")
		}
	})
}

// TestDoctorRegistered: the manifest lists the doctor lifecycle verb, so the core
// asks, and the handler is Doctor.
func TestDoctorRegistered(t *testing.T) {
	m := Manifest("test")
	if !slices.Contains(m.Lifecycle, protocol.LifecycleDoctor) {
		t.Errorf("Manifest.Lifecycle = %q, want it to list doctor", m.Lifecycle)
	}
	if Handlers().Doctor == nil {
		t.Error("Handlers().Doctor is nil")
	}
}

// TestParseRbtHelpVerbs (D-02): the verbs of `rbt help` are the indented words
// under the two command headings, nothing else.
func TestParseRbtHelpVerbs(t *testing.T) {
	b, err := os.ReadFile(rbtHelpFixture)
	if err != nil {
		t.Fatal(err)
	}
	if got := parseRbtHelpVerbs(string(b)); !slices.Equal(got, rbtVerbs) {
		t.Errorf("verbs of the 0.6 help = %v, want %v", got, rbtVerbs)
	}
	extra := strings.Replace(string(b), "  status\n", "  status\n  update\n", 1)
	if got := parseRbtHelpVerbs(extra); !slices.Contains(got, "update") || len(got) != len(rbtVerbs)+1 {
		t.Errorf("verbs with update = %v", got)
	}
	for _, text := range []string{"", "usage: rbt\n  post\n", "Other commands:\n", "Other commands:\n  Bad Word\n  UPPER\n"} {
		if got := parseRbtHelpVerbs(text); len(got) != 0 {
			t.Errorf("parseRbtHelpVerbs(%q) = %v, want none", text, got)
		}
	}
	// the same verb twice is listed once, and the list is sorted
	if got := parseRbtHelpVerbs("Other commands:\n  zed\n  alpha\n  zed\n"); !slices.Equal(got, []string{"alpha", "zed"}) {
		t.Errorf("verbs = %v", got)
	}
}

// TestRunRbt: the real probe runs the program with the wrapper marker set, returns
// stdout and stderr apart, cuts a program that outlives the timeout, and reports a
// failure without the program's own text.
func TestRunRbt(t *testing.T) {
	dir := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Run("stdout, stderr and the wrapper marker", func(t *testing.T) {
		p := script("ok", `echo "out:$1"; echo "err:$MW_RBT_WRAP_ACTIVE" >&2`)
		out, errOut, err := runRbt(p, 5*time.Second, "help")
		if err != nil || out != "out:help\n" || errOut != "err:1\n" {
			t.Errorf("got %q, %q, %v", out, errOut, err)
		}
	})
	t.Run("a program that outlives the timeout is cut", func(t *testing.T) {
		p := script("slow", "sleep 5\n")
		start := time.Now()
		_, _, err := runRbt(p, 200*time.Millisecond, "help")
		if err == nil || !strings.HasPrefix(err.Error(), "timed out after") {
			t.Errorf("err = %v, want timed out after ...", err)
		}
		if time.Since(start) > 4*time.Second {
			t.Errorf("took %v", time.Since(start))
		}
	})
	t.Run("a failing program is its exit status, never its text", func(t *testing.T) {
		p := script("bad", `echo "secret-text" >&2; exit 3`)
		_, _, err := runRbt(p, 5*time.Second)
		if err == nil || err.Error() != "exit status 3" {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("output is capped", func(t *testing.T) {
		p := script("loud", `i=0; while [ $i -lt 4000 ]; do echo "0123456789012345678901234567890123456789012345678901234567890123456789"; i=$((i+1)); done`)
		out, _, _ := runRbt(p, 5*time.Second)
		if len(out) > 64<<10 {
			t.Errorf("len(out) = %d, want at most 64 KiB", len(out))
		}
	})
}

// TestDoctorClashes (D-16): every name that is both an alias and a bug ID is one
// warning naming both kinds, with the way to tell them apart; none adds nothing.
func TestDoctorClashes(t *testing.T) {
	t.Run("two clashes are two warnings", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		writeReviews(t, e, "schema: 1\nbugs:\n  - id: JIRA-1\n  - id: OK-1\nrequests:\n"+
			"  - alias: JIRA-1\n    server: https://rb.work\n    id: 12\n"+
			"  - alias: fix\n    server: https://rb.work\n    id: 13\n    bugs:\n      - p72\n"+
			"  - alias: p72\n    server: https://rb.work\n    id: 14\n")
		got := e.checks(t)
		c := wantOne(t, got, "warn", "JIRA-1 is both a review request alias and a bug ID")
		if c.Fix != "use alias:JIRA-1 or bug:JIRA-1, or rename one" {
			t.Errorf("fix = %q", c.Fix)
		}
		c = wantOne(t, got, "warn", "p72 is both a review request alias and a bug ID")
		if c.Fix != "use alias:p72 or bug:p72, or rename one" {
			t.Errorf("fix = %q", c.Fix)
		}
		wantNone(t, got, "warn", "OK-1")
		wantNone(t, got, "warn", "fix is both")
	})
	t.Run("no clash adds no check", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		writeReviews(t, e, "schema: 1\nbugs:\n  - id: JIRA-1\nrequests:\n  - alias: fix1\n    server: https://rb.work\n    id: 12\n    bugs:\n      - JIRA-1\n")
		wantNone(t, e.checks(t), "warn", "is both a review request alias and a bug ID")
	})
}

// TestDoctorBugPatterns (D-22, D-23): doctor checks every profile's stored bug
// patterns, which loading never compiles: each compiles, a template uses only the
// groups its regex has, at most 16 entries. The old bug_from_branch and bug_detect
// are still checked.
func TestDoctorBugPatterns(t *testing.T) {
	profile := func(body string) string {
		return "schema: 1\nprofiles:\n  - name: w\n    server: https://rb.w\n" + body
	}
	t.Run("a pattern that does not compile is named by its entry", func(t *testing.T) {
		e := newDoctorEnv(t, profile("    bug_patterns:\n      - 'ok-([0-9]+)'\n      - '('\n"))
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt profile w: bug_patterns entry 2 is not a valid regular expression")
		if !strings.Contains(c.Message, "new posts skip it") || c.Fix != "my-workspace config edit rbt" {
			t.Errorf("check = %+v", c)
		}
		wantNone(t, got, "warn", "bug_patterns entry 1")
	})
	t.Run("entry 1 that does not compile", func(t *testing.T) {
		e := newDoctorEnv(t, profile("    bug_patterns:\n      - '('\n"))
		wantOne(t, e.checks(t), "warn", "rbt profile w: bug_patterns entry 1 is not a valid regular expression")
	})
	t.Run("a template group the regex lacks names the entry and the group", func(t *testing.T) {
		e := newDoctorEnv(t, profile("    bug_patterns:\n      - match: 'bug-([0-9]+)'\n        id: 'B{3}'\n"))
		c := wantOne(t, e.checks(t), "warn", "rbt profile w: bug_patterns entry 1")
		if !strings.Contains(c.Message, "{3}") || !strings.Contains(c.Message, "1 group") {
			t.Errorf("message = %q", c.Message)
		}
	})
	t.Run("more than 16 entries warns about the cap", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("    bug_patterns:\n")
		for i := 0; i < 17; i++ {
			fmt.Fprintf(&b, "      - 'p%d-([0-9]+)'\n", i)
		}
		e := newDoctorEnv(t, profile(b.String()))
		wantOne(t, e.checks(t), "warn", "rbt profile w: bug_patterns has 17 entries; only the first 16 are used")
	})
	t.Run("a bad bug_from_branch still warns", func(t *testing.T) {
		e := newDoctorEnv(t, profile("    bug_from_branch: '('\n"))
		wantOne(t, e.checks(t), "warn", "rbt profile w: bug_from_branch is not a valid regular expression")
	})
	t.Run("a bug_detect that is not on or off warns once", func(t *testing.T) {
		e := newDoctorEnv(t, profile("    bug_detect: maybe\n"))
		wantOne(t, e.checks(t), "warn", "bug_detect")
	})
	t.Run("valid patterns, a template and bug_detect add no warning", func(t *testing.T) {
		e := newDoctorEnv(t, profile("    bug_detect: off\n    bug_patterns:\n      - '[Bb]ug[ _-]?([0-9]+)'\n      - match: '(JIRA)-?([0-9]+)'\n        id: '{1}-{2}'\n"))
		got := e.checks(t)
		wantNone(t, got, "warn", "bug_patterns")
		wantNone(t, got, "warn", "bug_detect")
		wantOne(t, got, "ok", "rbt.yaml: 1 profile")
	})
}

// TestDoctorAPITokenUnused (D-27): doctor says when a profile's api_token is not
// used because the installed rbt does not accept --api-token, and that it travels
// on rbt's command line when it is; the probe is asked once, and only when some
// profile has a token.
func TestDoctorAPITokenUnused(t *testing.T) {
	const two = "schema: 1\nprofiles:\n  - name: w\n    server: https://rb.w\n    api_token: s3cret\n  - name: v\n    server: https://rb.v\n    api_token: other-s3cret\n  - name: none\n    server: https://rb.n\n"
	t.Run("not accepted: a warning per profile with a token", func(t *testing.T) {
		e := newDoctorEnv(t, two)
		calls := stubAccepts(t, false)
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt profile w: api_token is not used: this rbt does not accept --api-token (RBTools 0.6 has none)")
		if !strings.Contains(c.Fix, "docs") || !strings.Contains(c.Fix, "rv profile edit w --api-token=-") {
			t.Errorf("fix = %q", c.Fix)
		}
		wantOne(t, got, "warn", "rbt profile v: api_token is not used")
		wantNone(t, got, "warn", "rbt profile none: api_token")
		if *calls != 1 {
			t.Errorf("the probe was asked %d times, want 1", *calls)
		}
	})
	t.Run("accepted: an ok line that says where the token travels", func(t *testing.T) {
		e := newDoctorEnv(t, two)
		calls := stubAccepts(t, true)
		got := e.checks(t)
		c := wantOne(t, got, "ok", "rbt profile w: api_token is sent as --api-token")
		if !strings.Contains(c.Message, "rbt's command line") {
			t.Errorf("message = %q", c.Message)
		}
		wantNone(t, got, "warn", "api_token is not used")
		if *calls != 1 {
			t.Errorf("the probe was asked %d times, want 1", *calls)
		}
	})
	// A-CR-01: the token is bound to the profile's server, so a profile without one
	// never sends it, whatever rbt accepts.
	t.Run("no server in the profile: a warning, never the ok line", func(t *testing.T) {
		e := newDoctorEnv(t, "schema: 1\nprofiles:\n  - name: w\n    api_token: s3cret\n")
		stubAccepts(t, true)
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt profile w: api_token is not used: the profile has no server")
		if !strings.Contains(c.Fix, "rv profile edit w --server") {
			t.Errorf("fix = %q", c.Fix)
		}
		wantNone(t, got, "ok", "api_token is sent")
	})
	// B-IN-03: a check that failed is not a "no".
	t.Run("the check failed: a warning that says so, not a definite no", func(t *testing.T) {
		e := newDoctorEnv(t, two)
		old := rbtAcceptsAPIToken
		t.Cleanup(func() { rbtAcceptsAPIToken = old })
		rbtAcceptsAPIToken = func(string) (bool, error) { return false, errors.New("timed out after 5s") }
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt profile w: api_token not checked: could not ask rbt whether it accepts --api-token (timed out after 5s)")
		if !strings.Contains(c.Fix, "rb-orig post --help") {
			t.Errorf("fix = %q", c.Fix)
		}
		wantNone(t, got, "warn", "does not accept --api-token")
	})
	t.Run("no token: the probe is never asked", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		calls := stubAccepts(t, true)
		got := e.checks(t)
		wantNone(t, got, "ok", "api_token")
		wantNone(t, got, "warn", "api_token")
		if *calls != 0 {
			t.Errorf("the probe was asked %d times, want 0", *calls)
		}
	})
	t.Run("rbt not on PATH: no token check and no probe", func(t *testing.T) {
		e := newDoctorEnv(t, two)
		lookRbt = func() (string, error) { return "", errors.New("not found") }
		calls := stubAccepts(t, true)
		got := e.checks(t)
		wantNone(t, got, "warn", "api_token")
		wantNone(t, got, "ok", "api_token")
		if *calls != 0 {
			t.Errorf("the probe was asked %d times, want 0", *calls)
		}
	})
}

// TestDoctorNeverPrintsToken (D-28): with a token in rbt.yaml, no doctor message or
// fix contains it, whatever the probe answers and whatever else is wrong.
func TestDoctorNeverPrintsToken(t *testing.T) {
	const yamlText = "schema: 1\ndefault: ghost\nprofiles:\n  - name: w\n    server: https://rb.w\n    api_token: s3cret\n    bug_patterns:\n      - '('\n    extra:\n      - --password=s3cret\n  - name: bad\n    api_token: \"s3cret\\x01\"\n"
	for _, accepted := range []bool{false, true} {
		e := newDoctorEnv(t, yamlText)
		stubAccepts(t, accepted)
		got := e.checks(t)
		if strings.Contains(allText(got), "s3cret") {
			t.Errorf("accepted=%v: the token appears in the report:\n%s", accepted, allText(got))
		}
		if _, n := findCheck(got, map[bool]string{false: "warn", true: "ok"}[accepted], "rbt profile w: api_token"); n != 1 {
			t.Errorf("accepted=%v: no token check:\n%s", accepted, allText(got))
		}
	}
}

// TestDoctorTokenFileMode (B-WR-01, D-28): doctor warns when rbt.yaml holds an
// api_token and others can read it, with the chmod that fixes it, and says
// nothing about the mode of a private file or of a file without a token.
func TestDoctorTokenFileMode(t *testing.T) {
	const withToken = "schema: 1\nprofiles:\n  - name: w\n    server: https://rb.w\n    api_token: s3cret\n"
	chmod := func(t *testing.T, e *doctorEnv, m os.FileMode) {
		t.Helper()
		if err := os.Chmod(e.ctx.AddonConfig, m); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a token in a file others can read", func(t *testing.T) {
		e := newDoctorEnv(t, withToken)
		stubAccepts(t, false)
		chmod(t, e, 0o644)
		got := e.checks(t)
		c := wantOne(t, got, "warn", "rbt.yaml holds an api_token and others can read it (mode 644)")
		if !strings.Contains(c.Fix, "chmod 600 ") {
			t.Errorf("fix = %q", c.Fix)
		}
		if strings.Contains(allText(got), "s3cret") {
			t.Errorf("the token appears in the report:\n%s", allText(got))
		}
	})
	t.Run("group-readable counts too, and rbt being gone does not hide it", func(t *testing.T) {
		e := newDoctorEnv(t, withToken)
		lookRbt = func() (string, error) { return "", errors.New("not found") }
		chmod(t, e, 0o640)
		wantOne(t, e.checks(t), "warn", "rbt.yaml holds an api_token and others can read it (mode 640)")
	})
	t.Run("a private file", func(t *testing.T) {
		e := newDoctorEnv(t, withToken)
		stubAccepts(t, false)
		wantNone(t, e.checks(t), "warn", "others can read it")
	})
	t.Run("no token", func(t *testing.T) {
		e := newDoctorEnv(t, healthyYAML)
		chmod(t, e, 0o644)
		wantNone(t, e.checks(t), "warn", "others can read it")
	})
}
