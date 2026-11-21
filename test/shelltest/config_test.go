package shelltest

import (
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// configDirEntries lists the names in the test home's config dir.
func configDirEntries(t *testing.T, h *Home) []string {
	t.Helper()
	ents, err := os.ReadDir(h.Path(".config/my-workspace"))
	if err != nil {
		t.Fatalf("read config dir: %v", err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// brokenYAML is unparseable: an unclosed flow sequence.
const brokenYAML = "schema: 1\naddons: [\n"

// TestBrokenConfig: after a good session wrote the last-good snapshot, a
// syntax-broken config.yaml does not stop a new shell. It starts, warns once on
// stderr with the line, replays the last good init, and `bm go work` still
// changes the live cwd and env because run reads the same snapshot's config
// (D-13, CONF-05, SC4).
func TestBrokenConfig(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			want := configDirEntries(t, h)

			s1 := Start(t, h, sh, Interactive, StartOpts{})
			assertJump(t, h, s1, "bm")
			s1.Close()
			if got := configDirEntries(t, h); !reflect.DeepEqual(got, want) {
				t.Fatalf("session 1 changed the config dir: %v, want %v", got, want)
			}

			h.WriteConfig(brokenYAML)
			s2 := Start(t, h, sh, Interactive, StartOpts{})
			assertJump(t, h, s2, "bm")
			tr := s2.Transcript()
			for _, needle := range []string{"config.yaml line", "using last good init", "using last good config"} {
				if !strings.Contains(tr, needle) {
					t.Fatalf("transcript lacks %q:\n%s", needle, tr)
				}
			}
			if got := configDirEntries(t, h); !reflect.DeepEqual(got, want) {
				t.Fatalf("session 2 changed the config dir: %v, want %v", got, want)
			}
		})
	}
}

// TestBrokenConfigNoCache: a broken config.yaml and no snapshot give the entry
// function alone, and `run` fails closed with exit 78 and changes nothing.
func TestBrokenConfigNoCache(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			h.WriteConfig(brokenYAML)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if got := s.TypeOf("mw"); got != "function" {
				t.Fatalf("type of mw = %q, want function\ntranscript:\n%s", got, s.Transcript())
			}
			if got := s.TypeOf("bm"); got == "function" {
				t.Fatalf("bm is a function with no cached init\ntranscript:\n%s", s.Transcript())
			}
			if !strings.Contains(s.Transcript(), "only the entry function") {
				t.Fatalf("transcript lacks \"only the entry function\":\n%s", s.Transcript())
			}
			r := s.Run("env MW_SHELL=" + string(sh) + " my-workspace run example go -- go work")
			if r.RC != 78 {
				t.Fatalf("run rc = %d, want 78\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r.PWD != h.Dir {
				t.Fatalf("PWD changed to %q, want %q", r.PWD, h.Dir)
			}
			if got, want := configDirEntries(t, h), []string{"config.yaml"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("config dir holds %v, want only config.yaml", got)
			}
		})
	}
}
