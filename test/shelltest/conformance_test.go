package shelltest

import (
	"strings"
	"testing"
)

// confCase is one row of the conformance table. Every row runs in every lane,
// shell and mode (ForEachShellMode), as the subtest <lane>/<shell>/<mode>/<name>.
type confCase struct {
	name string
	// configYAML is config.yaml and exampleYAML is example.yaml. An empty value
	// means the default: example enabled, and one bookmark work -> $HOME/work.
	// The token @HOME@ stands for the test home directory.
	configYAML  string
	exampleYAML string
	// setup runs before the shell starts, for directories and extra files.
	setup func(t *testing.T, h *Home)
	// prelude is rc text that runs before the documented init line, per shell.
	prelude map[Shell]string
	// check drives the started session. In NonInteractive mode every Run is a
	// fresh process, so a sequence-dependent step must share one command line.
	check func(t *testing.T, h *Home, s *Session, mode Mode)
}

const (
	defaultConfYAML    = "schema: 1\naddons:\n  example:\n    enabled: true\n"
	defaultExampleYAML = "schema: 1\nbookmarks:\n  work: @HOME@/work\n"
)

func (c confCase) files(h *Home) (config, example string) {
	config, example = c.configYAML, c.exampleYAML
	if config == "" {
		config = defaultConfYAML
	}
	if example == "" {
		example = defaultExampleYAML
	}
	return strings.ReplaceAll(config, "@HOME@", h.Dir), strings.ReplaceAll(example, "@HOME@", h.Dir)
}

// confCases is the conformance table: every protocol feature of the example
// add-on, in one place (ADDON-07).
func confCases() []confCase {
	return []confCase{
		{
			// go: cd plus export through the manifest's default function name bm.
			name: "go",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				r := s.RunEnv("bm go work", "MW_EXAMPLE_LAST")
				if r.RC != 0 {
					t.Fatalf("bm go work rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if want := h.Path("work"); r.PWD != want {
					t.Fatalf("PWD after bm go work = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
				}
				if v := r.Env["MW_EXAMPLE_LAST"]; v == nil || *v != "work" {
					t.Fatalf("MW_EXAMPLE_LAST = %v, want work\ntranscript:\n%s", v, s.Transcript())
				}
			},
		},
	}
}

// TestConformance runs every table row in every lane, shell and mode (ADDON-07,
// SC1, SC2).
func TestConformance(t *testing.T) {
	cases := confCases()
	ForEachShellMode(t, func(t *testing.T, sh Shell, mode Mode) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				h := NewHome(t)
				config, example := c.files(h)
				h.WriteConfig(config)
				h.WriteFile(".config/my-workspace/example.yaml", example)
				if c.setup != nil {
					c.setup(t, h)
				}
				s := Start(t, h, sh, mode, StartOpts{RCPrelude: c.prelude[sh]})
				c.check(t, h, s, mode)
			})
		}
	})
}
