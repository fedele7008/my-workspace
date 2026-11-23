package shelltest

import (
	"strings"
	"testing"

	"my-workspace/internal/rchook"
)

// hookShellCases name the rc file `hook install <shell>` writes in the harness
// home (it sets ZDOTDIR and XDG_CONFIG_HOME), and the init line the block holds.
var hookShellCases = []struct {
	sh       Shell
	rc       string
	initLine string
}{
	{Bash, ".bashrc", `eval "$(my-workspace init bash)"`},
	{Zsh, "z/.zshrc", `eval "$(my-workspace init zsh)"`},
	{Fish, ".config/fish/config.fish", `my-workspace init fish | source`},
}

// TestHookTracer (MIG-05, D-14): in a home with no rc hook, one `hook install
// <shell> --yes` writes one marker block holding the documented init line into
// the shell's rc file, and a new interactive shell started from that rc, with no
// help from the harness, has the entry function mw.
func TestHookTracer(t *testing.T) {
	RequireContainer(t)
	for _, c := range hookShellCases {
		t.Run(string(c.sh), func(t *testing.T) {
			h := NewHome(t)
			h.WriteConfig("schema: 1\n")
			r := runCore(t, h, nil, "hook", "install", string(c.sh), "--yes")
			if r.RC != 0 {
				t.Fatalf("hook install rc = %d\n%s", r.RC, r.Stderr)
			}
			rc := readFile(t, h.Path(c.rc))
			if n := strings.Count(rc, rchook.BeginMarker+"\n"); n != 1 {
				t.Errorf("%s holds %d begin markers, want 1:\n%s", c.rc, n, rc)
			}
			if !strings.Contains(rc, "\n"+c.initLine+"\n") {
				t.Errorf("%s lacks the init line %q:\n%s", c.rc, c.initLine, rc)
			}

			s := Start(t, h, c.sh, Interactive, StartOpts{KeepRC: true})
			if got := s.TypeOf("mw"); got != "function" {
				t.Errorf("TypeOf(mw) = %q, want function (rc:\n%s\ntranscript:\n%s)", got, rc, s.Transcript())
			}
		})
	}
}
