//go:build linux

package shelltest

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// enableFormEnv is the environment of the enable-form runs: the form is
// full-screen, so TERM is not dumb (the command is run directly under a pty, not
// inside a live shell, so nothing waits on a terminal-capability answer).
var enableFormEnv = []string{"TERM=xterm-256color"}

const (
	enableAsk       = "enable add-on repo? [y/N]"
	enableRepoTitle = "(command repo)"
	enableJumpTitle = "(command jump)"
)

// enableConfig reads the home's config.yaml, or "" when there is none.
func enableConfig(t *testing.T, h *Home) string {
	t.Helper()
	b, err := os.ReadFile(h.Path(".config/my-workspace/config.yaml"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestAddonsEnableForm (FB-04, D-11, D-12, D-13): on a terminal `addons enable
// repo` shows what the add-on adds, asks y/N, then opens a form prefilled with the
// default names; Enter keeps them, a typed name is written as an override, a name
// that cannot work reopens the form with the reason, and a name that would only
// hide a PATH command is put to the user as a y/N.
func TestAddonsEnableForm(t *testing.T) {
	RequireContainer(t)

	t.Run("rename in the form", func(t *testing.T) {
		h := NewHome(t) // no config.yaml: the starter is written
		res := ptyRunFull(t, h, enableFormEnv, []string{"addons", "enable", "repo"}, []Key{
			{WaitFor: enableAsk, Send: "y\r"},
			// Tab moves to the jump input; the help line then reads "enter submit",
			// which is when it is safe to type: huh moves the focus on a follow-up
			// message, so a key sent in the same write would land in the old field.
			// x appends to the prefilled rj, Enter submits.
			{WaitFor: enableJumpTitle, Send: "\t"},
			{WaitFor: "submit", Send: "x\r"},
		})
		if res.Code != 0 {
			t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
		}
		cfg := enableConfig(t, h)
		if !strings.Contains(cfg, "jump: rjx") {
			t.Errorf("config.yaml lacks `jump: rjx`:\n%s", cfg)
		}
		if regexp.MustCompile(`(?m)^ {6}repo:`).MatchString(cfg) {
			t.Errorf("config.yaml carries an override for the repo command, whose default name was kept:\n%s", cfg)
		}
		if !strings.Contains(cfg, "enabled: true") {
			t.Errorf("config.yaml does not enable the add-on:\n%s", cfg)
		}
		if !strings.Contains(res.Transcript, "exec $SHELL") {
			t.Errorf("transcript lacks the `exec $SHELL` hint:\n%s", res.Transcript)
		}
	})

	t.Run("clash reopens the form", func(t *testing.T) {
		h := NewHome(t)
		res := ptyRunFull(t, h, enableFormEnv, []string{"addons", "enable", "repo"}, []Key{
			{WaitFor: enableAsk, Send: "y\r"},
			// Replace the repo name by r, a zsh builtin, and submit.
			{WaitFor: enableRepoTitle, Send: "\x7f\x7f\x7f\x7fr\r"},
			{WaitFor: "submit", Send: "\r"},
			{WaitFor: "zsh builtin", Send: ""},
			// The form is back with r still typed: make it rp.
			{WaitFor: enableRepoTitle, Send: "p\r"},
			{WaitFor: "submit", Send: "\r"},
		})
		if res.Code != 0 {
			t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
		}
		cfg := enableConfig(t, h)
		if !strings.Contains(cfg, "repo: rp") || !strings.Contains(cfg, "enabled: true") {
			t.Errorf("config.yaml lacks the corrected name:\n%s", cfg)
		}
	})

	t.Run("shadow confirm", func(t *testing.T) {
		h := NewHome(t)
		h.WriteFile("bin/rj", "#!/bin/sh\n")
		if err := os.Chmod(h.Path("bin/rj"), 0o755); err != nil {
			t.Fatal(err)
		}
		env := append([]string{"PATH=" + h.Path("bin") + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"}, enableFormEnv...)
		res := ptyRunFull(t, h, env, []string{"addons", "enable", "repo"}, []Key{
			{WaitFor: enableAsk, Send: "y\r"},
			{WaitFor: enableJumpTitle, Send: "\r"},
			{WaitFor: "submit", Send: "\r"},
			{WaitFor: "use it anyway? [y/N]", Send: "y\r"},
		})
		if res.Code != 0 {
			t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
		}
		if !strings.Contains(res.Transcript, `"rj" shadows the PATH command`) {
			t.Errorf("the question does not name what is shadowed:\n%s", res.Transcript)
		}
		cfg := enableConfig(t, h)
		if !strings.Contains(cfg, "enabled: true") || strings.Contains(cfg, "jump: rj") {
			t.Errorf("config.yaml should enable with default names and no override:\n%s", cfg)
		}
	})

	t.Run("esc cancels", func(t *testing.T) {
		h := NewHome(t)
		const start = "schema: 1\n"
		h.WriteConfig(start)
		res := ptyRunFull(t, h, enableFormEnv, []string{"addons", "enable", "repo"}, []Key{
			{WaitFor: enableAsk, Send: "y\r"},
			{WaitFor: enableRepoTitle, Send: "\x1b"},
		})
		if res.Code != 1 {
			t.Fatalf("rc = %d, want 1\n%s", res.Code, res.Transcript)
		}
		if !strings.Contains(res.Transcript, "not enabled; nothing changed") {
			t.Errorf("transcript lacks the cancel message:\n%s", res.Transcript)
		}
		if got := enableConfig(t, h); got != start {
			t.Errorf("config.yaml changed to:\n%s", got)
		}
	})
}

// TestEnableRbtGuided (D-28, 03.2 D-12): on a terminal `addons enable rbt` says what
// the override does, asks y/N, shows the names form, and puts the intended shadow of
// the real rbt as one question that says it is on purpose. Yes enables with the
// wraps block and no name override; no leaves config.yaml as it was.
func TestEnableRbtGuided(t *testing.T) {
	RequireContainer(t)
	const (
		ask       = "enable add-on rbt? [y/N]"
		listing   = "rbt-ordinary  runs the original rbt"
		reviewIn  = "(command review)"
		onPurpose = "on purpose"
	)
	// The fake rbt of the fixtures stands in for the real one on PATH.
	env := append([]string{fakePATH}, enableFormEnv...)

	t.Run("yes enables", func(t *testing.T) {
		h := NewHome(t)
		res := ptyRunFull(t, h, env, []string{"addons", "enable", "rbt"}, []Key{
			{WaitFor: listing, Send: ""},
			{WaitFor: ask, Send: "y\r"},
			// Enter on the first input moves to the second; the help line then reads
			// "submit", which is when the last Enter is safe.
			{WaitFor: reviewIn, Send: "\r"},
			{WaitFor: "submit", Send: "\r"},
			{WaitFor: onPurpose, Send: "y\r"},
		})
		if res.Code != 0 {
			t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
		}
		if !strings.Contains(res.Transcript, `"rbt" wraps the PATH command `+fixturesBin+`/rbt on purpose`) {
			t.Errorf("the question does not say the shadow is on purpose:\n%s", res.Transcript)
		}
		cfg := enableConfig(t, h)
		for _, want := range []string{"enabled: true", "mode: override", "original: rbt-ordinary"} {
			if !strings.Contains(cfg, want) {
				t.Errorf("config.yaml lacks %q:\n%s", want, cfg)
			}
		}
		if regexp.MustCompile(`(?m)^ {6}(rbt|review): \S`).MatchString(cfg) {
			t.Errorf("config.yaml carries an override for a command whose default name was kept:\n%s", cfg)
		}
		if !strings.Contains(res.Transcript, "exec $SHELL") {
			t.Errorf("transcript lacks the `exec $SHELL` hint:\n%s", res.Transcript)
		}
	})

	t.Run("no changes nothing", func(t *testing.T) {
		h := NewHome(t)
		const start = "schema: 1\n"
		h.WriteConfig(start)
		res := ptyRunFull(t, h, env, []string{"addons", "enable", "rbt"}, []Key{
			{WaitFor: ask, Send: "y\r"},
			{WaitFor: reviewIn, Send: "\r"},
			{WaitFor: "submit", Send: "\r"},
			{WaitFor: onPurpose, Send: "n\r"},
			// A no reopens the form; Esc leaves it with nothing written.
			{WaitFor: reviewIn, Send: "\x1b"},
		})
		if res.Code != 1 {
			t.Fatalf("rc = %d, want 1\n%s", res.Code, res.Transcript)
		}
		if !strings.Contains(res.Transcript, "not enabled; nothing changed") {
			t.Errorf("transcript lacks the cancel message:\n%s", res.Transcript)
		}
		if got := enableConfig(t, h); got != start {
			t.Errorf("config.yaml changed to:\n%s", got)
		}
	})
}

// TestAddonsEnablePickTTY (D-11, UX-03): with no name, `addons enable` opens the
// core picker over the installed add-ons that are not enabled and `addons
// disable` over the enabled ones; the pick then goes through the same steps as a
// typed name (enable's y/N and names form).
func TestAddonsEnablePickTTY(t *testing.T) {
	RequireContainer(t)

	t.Run("enable picks", func(t *testing.T) {
		h := NewHome(t) // nothing enabled: example, kube, rbt and repo are offered
		res := ptyRunFull(t, h, enableFormEnv, []string{"addons", "enable"}, []Key{
			{WaitFor: "which add-on to enable?", Send: ""},
			{WaitFor: "4/4", Send: "exa"},
			{WaitFor: "1/4", Send: "\r"},
			{WaitFor: "enable add-on example? [y/N]", Send: "y\r"},
			// The form has one input, focused: x appends to the prefilled bm and
			// Enter submits.
			{WaitFor: "(command go)", Send: "x\r"},
		})
		if res.Code != 0 {
			t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
		}
		cfg := enableConfig(t, h)
		if !regexp.MustCompile(`(?m)^  example:\n    enabled: true$`).MatchString(cfg) {
			t.Errorf("config.yaml does not enable example:\n%s", cfg)
		}
		if !strings.Contains(cfg, "go: bmx") {
			t.Errorf("config.yaml lacks the name typed in the form:\n%s", cfg)
		}
		if regexp.MustCompile(`(?m)^  (kube|rbt|repo):`).MatchString(cfg) {
			t.Errorf("config.yaml carries an add-on that was not picked:\n%s", cfg)
		}
	})

	t.Run("disable picks", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n    commands:\n      go: bmx\n  repo:\n    enabled: true\n")
		res := ptyRunFull(t, h, enableFormEnv, []string{"addons", "disable"}, []Key{
			{WaitFor: "which add-on to disable?", Send: ""},
			{WaitFor: "2/2", Send: "exa"},
			{WaitFor: "1/2", Send: "\r"},
		})
		if res.Code != 0 {
			t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
		}
		if !strings.Contains(res.Transcript, "add-on example disabled") {
			t.Errorf("transcript lacks the disabled message:\n%s", res.Transcript)
		}
		cfg := enableConfig(t, h)
		if !regexp.MustCompile(`(?m)^  example:\n    enabled: false$`).MatchString(cfg) {
			t.Errorf("config.yaml does not disable example:\n%s", cfg)
		}
		if !strings.Contains(cfg, "go: bmx") {
			t.Errorf("config.yaml lost example's commands:\n%s", cfg)
		}
		if !regexp.MustCompile(`(?m)^  repo:\n    enabled: true$`).MatchString(cfg) {
			t.Errorf("config.yaml changed repo, which was not picked:\n%s", cfg)
		}
	})
}
