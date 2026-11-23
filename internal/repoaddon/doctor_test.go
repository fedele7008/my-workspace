package repoaddon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// doctorCtx runs Doctor for a repo.yaml with the given content in an isolated
// HOME, with MW_STATE_DIR under it.
func doctorCtx(t *testing.T, content string) (ctx addonsdk.Context, home string) {
	t.Helper()
	s, file := newStore(t, content)
	t.Setenv("HOME", s.Home)
	return addonsdk.Context{Addon: "repo", AddonConfig: file, StateDir: filepath.Join(s.Home, "state"), Settings: json.RawMessage("{}")}, s.Home
}

func doctorChecks(t *testing.T, ctx addonsdk.Context) []protocol.DoctorCheck {
	t.Helper()
	got, err := Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func hasCheck(cs []protocol.DoctorCheck, status, msgSub string) (protocol.DoctorCheck, bool) {
	for _, c := range cs {
		if c.Status == status && strings.Contains(c.Message, msgSub) {
			return c, true
		}
	}
	return protocol.DoctorCheck{}, false
}

const doctorProfiles = `schema: 1
profiles:
  - alias: here
    parent: ~/work
    dir: here
    project: prod
    version: "1.0"
    remote: git@example.com:team/here.git
    ref: main
  - alias: gone
    parent: ~/work
    dir: gone
    project: gone
    version: "1.0"
    remote: git@example.com:team/gone.git
    ref: main
`

// TestRepoDoctor (DOC-02, D-21, D-22): the repo add-on's own health checks.
func TestRepoDoctor(t *testing.T) {
	t.Run("a missing directory is a warning with the command to restore or forget it", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		if err := os.MkdirAll(filepath.Join(home, "work", "here"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "gone: ~/work/gone is missing")
		if !ok {
			t.Fatalf("checks = %+v", got)
		}
		if want := "repo clone git@example.com:team/gone.git main --parent ~/work --dir gone (or forget it: repo rm gone)"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		if _, ok := hasCheck(got, "warn", "here"); ok {
			t.Errorf("the present directory is reported: %+v", got)
		}
		if _, ok := hasCheck(got, "ok", "all directories present"); ok {
			t.Errorf("all-present line printed next to a problem: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(home, "work", "gone")); err == nil {
			t.Error("Doctor created the missing directory")
		}
	})

	t.Run("a profile that cannot be cloned again can only be forgotten", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: noremote\n    parent: ~/work\n    dir: noremote\n    project: a\n"+
			"  - alias: pinned\n    parent: ~/work\n    dir: pinned\n    project: b\n    remote: git@example.com:t/b.git\n    ref: abc1234\n    ref_type: commit\n"+
			"  - alias: noref\n    parent: ~/work\n    dir: noref\n    project: c\n    remote: git@example.com:t/c.git\n")
		got := doctorChecks(t, ctx)
		for _, n := range []string{"noremote", "pinned", "noref"} {
			c, ok := hasCheck(got, "warn", n+": ~/work/"+n+" is missing")
			if !ok || c.Fix != "repo rm "+n {
				t.Errorf("%s: %+v (found %v), want fix %q", n, c, ok, "repo rm "+n)
			}
		}
	})

	t.Run("a password in a remote is reported redacted and never printed", func(t *testing.T) {
		ctx, home := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: cred\n    parent: ~/work\n    dir: cred\n    project: a\n    remote: "+credentialRemote+"\n    ref: main\n")
		if err := os.MkdirAll(filepath.Join(home, "work", "cred"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "cred: the remote contains a password (")
		if !ok {
			t.Fatalf("checks = %+v", got)
		}
		if want := "repo edit cred --remote <an ssh URL>, or use a git credential helper"; c.Fix != want {
			t.Errorf("fix = %q, want %q", c.Fix, want)
		}
		for _, c := range got {
			if strings.Contains(c.Message, "s3cr3tpass") || strings.Contains(c.Fix, "s3cr3tpass") {
				t.Errorf("the password is in the answer: %+v", c)
			}
		}
		if !strings.Contains(c.Message, "bob:***@example.com") {
			t.Errorf("message = %q, want the redacted remote", c.Message)
		}
	})

	t.Run("a missing checkout whose remote has a password restores from the redacted remote", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: cred\n    parent: ~/work\n    dir: cred\n    project: a\n    remote: "+credentialRemote+"\n    ref: main\n")
		got := doctorChecks(t, ctx)
		for _, c := range got {
			if strings.Contains(c.Message+c.Fix, "s3cr3tpass") {
				t.Errorf("the password is in the answer: %+v", c)
			}
		}
		if _, ok := hasCheck(got, "warn", "cred: ~/work/cred is missing"); !ok {
			t.Errorf("checks = %+v", got)
		}
	})

	t.Run("all directories present", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		for _, d := range []string{"here", "gone"} {
			if err := os.MkdirAll(filepath.Join(home, "work", d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		got := doctorChecks(t, ctx)
		if len(got) != 1 || got[0].Status != "ok" || got[0].Message != "2 profiles, all directories present" {
			t.Errorf("checks = %+v", got)
		}
	})

	t.Run("no profiles", func(t *testing.T) {
		for _, content := range []string{"", "schema: 1\nprofiles: []\n"} {
			ctx, _ := doctorCtx(t, content)
			got := doctorChecks(t, ctx)
			if len(got) != 1 || got[0].Status != "ok" || got[0].Message != "no repo profiles" {
				t.Errorf("repo.yaml %q: checks = %+v", content, got)
			}
		}
	})

	t.Run("an unparseable repo.yaml is one error with its line and nothing else", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n  - alias: x\n   dir: [unclosed\n")
		got := doctorChecks(t, ctx)
		if len(got) != 1 || got[0].Status != "error" || !strings.HasPrefix(got[0].Message, "repo.yaml") || !strings.Contains(got[0].Message, "line ") {
			t.Fatalf("checks = %+v, want one error with a line", got)
		}
		if got[0].Message != strings.TrimSpace(got[0].Message) || strings.HasPrefix(got[0].Message, "repo.yaml: repo.yaml") {
			t.Errorf("message = %q repeats the file name", got[0].Message)
		}
		if !strings.HasPrefix(got[0].Fix, "edit ") || !strings.HasSuffix(got[0].Fix, "repo.yaml") {
			t.Errorf("fix = %q, want `edit <path to repo.yaml>`", got[0].Fix)
		}
	})

	t.Run("a newer schema is an error", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 9\nprofiles: []\n")
		got := doctorChecks(t, ctx)
		if len(got) != 1 || got[0].Status != "error" || !strings.Contains(got[0].Message, "schema 9") {
			t.Errorf("checks = %+v", got)
		}
	})

	t.Run("load warnings are warnings with an edit fix", func(t *testing.T) {
		ctx, home := doctorCtx(t, "schema: 1\nprofiles:\n"+
			"  - alias: odd\n    parent: ~/work\n    dir: odd\n    colour: red\n")
		if err := os.MkdirAll(filepath.Join(home, "work", "odd"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "unknown key")
		if !ok || c.Fix != "edit "+ctx.AddonConfig {
			t.Errorf("checks = %+v, want an unknown-key warning with fix edit <path>", got)
		}
	})

	t.Run("an unreadable recent.json is a warning that only costs the jump order", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		for _, d := range []string{"here", "gone"} {
			if err := os.MkdirAll(filepath.Join(home, "work", d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		rp := filepath.Join(ctx.StateDir, "repo", "recent.json")
		if err := os.MkdirAll(filepath.Dir(rp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rp, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := doctorChecks(t, ctx)
		c, ok := hasCheck(got, "warn", "recent.json: ")
		if !ok || c.Fix != "remove "+rp+"; it only holds the jump order" {
			t.Errorf("checks = %+v", got)
		}
		if _, ok := hasCheck(got, "ok", "all directories present"); !ok {
			t.Errorf("the profiles line is missing: %+v", got)
		}
		if b, err := os.ReadFile(rp); err != nil || string(b) != "{not json" {
			t.Errorf("recent.json was touched: %q, %v", b, err)
		}
	})

	t.Run("doctor changes nothing it reads", func(t *testing.T) {
		ctx, home := doctorCtx(t, doctorProfiles)
		before := fileText(t, ctx.AddonConfig)
		doctorChecks(t, ctx)
		if after := fileText(t, ctx.AddonConfig); after != before {
			t.Errorf("repo.yaml changed:\n%s", after)
		}
		if _, err := os.Stat(filepath.Join(home, "work")); err == nil {
			t.Error("Doctor created ~/work")
		}
	})

	t.Run("text from repo.yaml is sanitised", func(t *testing.T) {
		ctx, _ := doctorCtx(t, "schema: 1\nprofiles:\n  - alias: esc\n    parent: ~/work\n    dir: \"x\\e[31my\"\n    project: a\n")
		for _, c := range doctorChecks(t, ctx) {
			if strings.ContainsRune(c.Message+c.Fix, '\x1b') {
				t.Errorf("escape byte in %+v", c)
			}
		}
	})

	t.Run("refusals", func(t *testing.T) {
		if _, err := Doctor(addonsdk.Context{}); err == nil {
			t.Error("no MW_ADDON_CONFIG: want an error")
		}
		ctx, _ := doctorCtx(t, doctorProfiles)
		t.Setenv("HOME", "relative/home")
		got, err := Doctor(ctx)
		if err != nil || len(got) != 1 || got[0].Status != "error" || got[0].Fix == "" {
			t.Errorf("relative HOME: %+v, %v", got, err)
		}
	})
}
