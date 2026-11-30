package shelltest

import (
	"os"
	"strings"
	"testing"
)

// TestUninstallWrapFallsThrough (D-17, T-04.2-33): in a live bash, zsh and fish
// whose rbt wrapper came from an installed core, `my-workspace uninstall --yes`
// run inside the session removes the core; `rbt` then says the core binary is
// not found and runs the original rbt with the words typed, and the escape
// hatch `rbt-ordinary` still reaches it. The uninstall prints the live-shell
// lines. The sibling of TestWrapCoreGone, with the real uninstall as the
// removal.
func TestUninstallWrapFallsThrough(t *testing.T) {
	ForEachShellModeIn(t, wrapModes, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		installer := copyExe(t, h, embeddedCore, "mw-installer")
		env := append([]string{fakePATH}, installEnv...)
		r := runExe(t, h, installer, env, "install", "--addons", "rbt", "--allow-shadow", "rbt", "--yes", "--shell", string(sh))
		if r.RC != 0 {
			t.Fatalf("install --addons rbt: rc = %d\n%s", r.RC, r.Stderr)
		}
		// The session keeps the rc file install wrote (KeepRC), so the
		// harness prompt is not there; fish's default prompt would run git
		// (the fake one on fakePATH logs too), so autoload a prompt that runs
		// nothing, as the harness rc does.
		h.WriteFile(".config/fish/functions/fish_prompt.fish", "function fish_prompt; printf '> '; end\n")
		h.WriteFile(".config/fish/functions/fish_right_prompt.fish", "function fish_right_prompt; end\n")
		logPath := h.Path("fake.log")
		s := Start(t, h, sh, mode, StartOpts{KeepRC: true, ExtraEnv: []string{
			fakePATH, "MW_ADDON_DIR=", "SHELL=/bin/bash", "MW_FAKE_LOG=" + logPath,
		}})
		if got := s.TypeOf("rbt"); got != "function" {
			t.Fatalf("type of rbt = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}

		core := h.Path(".local/bin/my-workspace")
		if r := s.Run("'" + core + "' uninstall --yes"); r.RC != 0 {
			t.Fatalf("uninstall --yes rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		for _, want := range []string{
			"open a new terminal (or run exec $SHELL) to drop the old functions;",
			"the original rbt and kubectl keep working",
		} {
			if !strings.Contains(s.Transcript(), want) {
				t.Errorf("transcript lacks %q\ntranscript:\n%s", want, s.Transcript())
			}
		}
		if _, err := os.Stat(core); !os.IsNotExist(err) {
			t.Fatalf("the core is still there (stat err = %v)\ntranscript:\n%s", err, s.Transcript())
		}

		mark := len(s.Transcript())
		if r := s.Run("rbt status --all"); r.RC != 0 {
			t.Fatalf("rbt status --all rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if want := "my-workspace: rbt: core binary not found; running the original rbt"; !strings.Contains(s.Transcript()[mark:], want) {
			t.Errorf("transcript lacks %q\ntranscript:\n%s", want, s.Transcript())
		}
		if got, want := fakeLog(t, logPath), "rbt\x00status\x00--all\x00\n"; got != want {
			t.Errorf("rbt status --all reached the fake rbt as %q, want %q", got, want)
		}

		_ = os.Remove(logPath)
		if r := s.Run("rbt-ordinary status"); r.RC != 0 {
			t.Fatalf("rbt-ordinary status rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got, want := fakeLog(t, logPath), "rbt\x00status\x00\n"; got != want {
			t.Errorf("rbt-ordinary status reached the fake rbt as %q, want %q", got, want)
		}
	})
}
