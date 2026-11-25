package rbtaddon

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
)

// countingCore is a stand-in `my-workspace` whose query answers body and appends a
// line to the returned count file, so a test can say how often the core was asked.
func countingCore(t *testing.T, body string) (core, count string) {
	t.Helper()
	dir := t.TempDir()
	core, count = filepath.Join(dir, "my-workspace"), filepath.Join(dir, "count")
	script := fmt.Sprintf("#!/bin/sh\ncat >/dev/null\necho q >> '%s'\nprintf '%%s' '%s'\n", count, body)
	if err := os.WriteFile(core, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return core, count
}

func queries(t *testing.T, count string) int {
	t.Helper()
	b, err := os.ReadFile(count)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "q\n")
}

// linkWorld is one wrapped call with its seams replaced: the repo the core reports,
// a store with profiles work and other, a state directory, a terminal that is there
// or not and the answer the question gets.
type linkWorld struct {
	a              *App
	stdout, stderr *bytes.Buffer
	store          *ProfileStore
	state          string
	ttyOpens       int
	asked          []string // "key profile" for each question
	answer         func() (yes, answered bool)
}

func newLinkWorld(t *testing.T, repoBody string, tty bool) *linkWorld {
	t.Helper()
	t.Setenv("MW_COMMAND_NAMES", `{"review":"rv","rbt":"rbt"}`)
	w := &linkWorld{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, state: t.TempDir()}
	w.store = storeWith(t, named("work"), named("other"))
	ctx := addonsdk.FromEnv()
	ctx.AddonConfig, ctx.CommandID, ctx.StateDir = w.store.Path, "rbt", w.state
	if repoBody != "" {
		core, _ := countingCore(t, repoBody)
		ctx.Core = core
	}
	w.a = &App{Ctx: ctx, Stdout: w.stdout, Stderr: w.stderr, StateDir: w.state, Getenv: func(string) string { return "" }}
	w.answer = func() (bool, bool) { return false, true }
	oldTTY, oldAsk := openTTY, askLink
	t.Cleanup(func() { openTTY, askLink = oldTTY, oldAsk })
	openTTY = func() (*os.File, error) {
		w.ttyOpens++
		if !tty {
			return nil, fmt.Errorf("no controlling terminal")
		}
		return os.Open(os.DevNull)
	}
	askLink = func(_ *os.File, key, profile string) (bool, bool) {
		w.asked = append(w.asked, key+" "+profile)
		return w.answer()
	}
	return w
}

func (w *linkWorld) plan(why string, profile string) Plan {
	p, _ := mustFind(w.store, profile)
	var sel Selection
	if p != nil {
		sel = Selection{Profile: p, Why: why}
	}
	return buildPlan("status", nil, sel)
}

func mustFind(s *ProfileStore, name string) (*Profile, bool) {
	f, _, err := s.Load()
	if err != nil {
		return nil, false
	}
	p, ok := f.find(name)
	return &p, ok
}

// TestLinkOffer (D-16, T-04-33): after a wrapped rbt call that succeeded in an
// unlinked repo with a profile the user chose by hand, the wrapper asks once whether
// to link the repo to it; y links, anything else is remembered and never asked
// again. The question is a run hook, so rbt runs as a waited child only when it
// will be asked.
func TestLinkOffer(t *testing.T) {
	t.Run("the hook is registered by name", func(t *testing.T) {
		if !slices.ContainsFunc(runHooks, func(h runHook) bool { return h.Name == "link-offer" && h.Wants != nil && h.After != nil }) {
			t.Error("no run hook named link-offer with Wants and After")
		}
	})

	t.Run("Wants", func(t *testing.T) {
		type tc struct {
			name    string
			repo    string // the core's answer, "" for no core
			tty     bool
			why     string
			profile string
			setup   func(t *testing.T, w *linkWorld)
			want    bool
		}
		cases := []tc{
			{"--profile in an unlinked repo on a terminal", inP72, true, whyFlag, "work", nil, true},
			{"MW_RBT_PROFILE", inP72, true, whyEnv, "work", nil, true},
			{"this terminal's switch", inP72, true, whyTerminal, "work", nil, true},
			{"the default profile never triggers it", inP72, true, whyDefault, "work", nil, false},
			{"already chosen by a link", inP72, true, whyLinked + "p72", "work", nil, false},
			{"no profile at all", inP72, true, whyFlag, "", nil, false},
			{"no terminal", inP72, false, whyFlag, "work", nil, false},
			{"outside a registered repo", inNoRepo, true, whyFlag, "work", nil, false},
			{"no core to ask", "", true, whyFlag, "work", nil, false},
			{"the repo has an exact link to another profile", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				if _, err := w.store.AddLink("p72", "other"); err != nil {
					t.Fatal(err)
				}
			}, false},
			{"a glob link matches the repo", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				if _, err := w.store.AddLink("p7*", "other"); err != nil {
					t.Fatal(err)
				}
			}, false},
			{"a link to some other repo does not matter", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				if _, err := w.store.AddLink("notes", "other"); err != nil {
					t.Fatal(err)
				}
			}, true},
			{"declined before", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				if err := DeclineLink(w.state, "p72", time.Now()); err != nil {
					t.Fatal(err)
				}
			}, false},
			{"another repo was declined, not this one", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				if err := DeclineLink(w.state, "p73", time.Now()); err != nil {
					t.Fatal(err)
				}
			}, true},
			{"no state directory to remember a no in", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				w.a.StateDir, w.a.Ctx.StateDir = "", ""
			}, false},
			{"a state file from a newer version: no offer", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				writeState(t, w.state, `{"version":2,"declined_links":{}}`)
			}, false},
			{"a corrupt state file is an empty state, with a warning", inP72, true, whyFlag, "work", func(t *testing.T, w *linkWorld) {
				writeState(t, w.state, "{broken")
			}, true},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				w := newLinkWorld(t, c.repo, c.tty)
				if c.setup != nil {
					c.setup(t, w)
				}
				if got := linkOfferWants(w.a, w.plan(c.why, c.profile)); got != c.want {
					t.Errorf("Wants = %v, want %v (stderr %q)", got, c.want, w.stderr)
				}
				if c.name == "a corrupt state file is an empty state, with a warning" && !strings.Contains(w.stderr.String(), "state.json") {
					t.Errorf("no warning about state.json: %q", w.stderr)
				}
			})
		}
	})

	t.Run("a verb that is not rbt's never gets the offer", func(t *testing.T) {
		w := newLinkWorld(t, inP72, true)
		p, _ := mustFind(w.store, "work")
		pl := buildPlan("rbt-frobnicate", nil, Selection{Profile: p, Why: whyFlag})
		if linkOfferWants(w.a, pl) {
			t.Error("Wants is true for a word rbt does not know")
		}
	})

	t.Run("After: y links the repo and says so", func(t *testing.T) {
		w := newLinkWorld(t, inP72, true)
		w.answer = func() (bool, bool) { return true, true }
		linkOfferAfter(w.a, w.plan(whyFlag, "work"))
		if !slices.Equal(w.asked, []string{"p72 work"}) {
			t.Errorf("asked = %v", w.asked)
		}
		if got := loadLinks(t, w.store); !slices.Equal(got, []Link{{"p72", "work"}}) {
			t.Errorf("links = %v", got)
		}
		if !strings.Contains(w.stderr.String(), "linked p72 -> work") {
			t.Errorf("stderr = %q", w.stderr)
		}
		if s, _ := LoadState(w.state); len(s.DeclinedLinks) != 0 {
			t.Errorf("a yes was remembered as a decline: %v", s.DeclinedLinks)
		}
	})

	t.Run("After: anything else is remembered and says how to link later", func(t *testing.T) {
		w := newLinkWorld(t, inP72, true)
		linkOfferAfter(w.a, w.plan(whyFlag, "work"))
		if got := loadLinks(t, w.store); len(got) != 0 {
			t.Errorf("links = %v after a no", got)
		}
		s, err := LoadState(w.state)
		if err != nil || s.DeclinedLinks["p72"].IsZero() {
			t.Errorf("state = %+v, %v, want p72 declined", s, err)
		}
		if want := "not asking again for p72; rv link p72 work links it later"; !strings.Contains(w.stderr.String(), want) {
			t.Errorf("stderr = %q, want %q", w.stderr, want)
		}
		// Declined, so the next call is not asked.
		if linkOfferWants(w.a, w.plan(whyFlag, "work")) {
			t.Error("Wants is true again after a decline")
		}
	})

	t.Run("After: no answer (the terminal closed, an interrupt) remembers nothing", func(t *testing.T) {
		w := newLinkWorld(t, inP72, true)
		w.answer = func() (bool, bool) { return false, false }
		linkOfferAfter(w.a, w.plan(whyFlag, "work"))
		if got := loadLinks(t, w.store); len(got) != 0 {
			t.Errorf("links = %v", got)
		}
		if s, _ := LoadState(w.state); len(s.DeclinedLinks) != 0 {
			t.Errorf("declines = %v, want none", s.DeclinedLinks)
		}
	})

	t.Run("After: a profile removed meanwhile is a message, not a crash", func(t *testing.T) {
		w := newLinkWorld(t, inP72, true)
		w.answer = func() (bool, bool) { return true, true }
		pl := w.plan(whyFlag, "work")
		if _, err := w.store.Remove("work"); err != nil {
			t.Fatal(err)
		}
		linkOfferAfter(w.a, pl)
		if !strings.Contains(w.stderr.String(), "does not exist") {
			t.Errorf("stderr = %q", w.stderr)
		}
	})

	t.Run("currentRepo is asked of the core at most once per call", func(t *testing.T) {
		core, count := countingCore(t, inP72)
		a := &App{Ctx: addonsdk.Context{Core: core}}
		for range 3 {
			if repo, _ := a.currentRepo(); repoKey(repo) != "p72" {
				t.Fatalf("repo = %v", repo)
			}
		}
		if n := queries(t, count); n != 1 {
			t.Errorf("the core was asked %d times, want 1", n)
		}
	})

	t.Run("a wrapped call: the question follows a successful rbt, and rbt's status is kept", func(t *testing.T) {
		for _, tc := range []struct {
			name                         string
			rc                           int
			wantAsked, wantChild, wantEx int
			wantLink                     bool
			args                         []string
		}{
			{"success, y", 0, 1, 1, 0, true, []string{"--profile", "work", "status"}},
			{"a failed rbt call is not offered anything", 2, 0, 1, 0, false, []string{"--profile", "work", "status"}},
			{"--dry-run runs nothing and asks nothing", 0, 0, 0, 0, false, []string{"--dry-run", "--profile", "work", "status"}},
			{"the default profile is not offered and rbt is exec'd as ever", 0, 0, 0, 1, false, []string{"status"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				lw := newLinkWorld(t, inP72, true)
				lw.answer = func() (bool, bool) { return true, true }
				if err := lw.store.SetDefault("other"); err != nil {
					t.Fatal(err)
				}
				w := newWrapEnv(t, nil, nil, nil)
				w.a.Ctx, w.a.StateDir, w.a.Stderr, w.a.Stdout = lw.a.Ctx, lw.state, lw.stderr, lw.stdout
				var child int
				runChildFn = func(path string, argv, envv []string, tee bool) (int, []byte, error) {
					child++
					return tc.rc, nil, nil
				}
				rc := w.a.safeWrap(tc.args)
				if rc != tc.rc && !(tc.wantEx == 1 && rc == 0) {
					t.Errorf("rc = %d, want rbt's %d (stderr %q)", rc, tc.rc, lw.stderr)
				}
				if len(lw.asked) != tc.wantAsked {
					t.Errorf("questions = %v, want %d", lw.asked, tc.wantAsked)
				}
				if got := len(loadLinks(t, lw.store)) == 1; got != tc.wantLink {
					t.Errorf("linked = %v, want %v", got, tc.wantLink)
				}
				if child != tc.wantChild || len(w.execs) != tc.wantEx {
					t.Errorf("rbt ran as a waited child %d times (want %d) and was exec'd %d times (want %d)", child, tc.wantChild, len(w.execs), tc.wantEx)
				}
			})
		}
	})
}

// TestReadLinkAnswer: the question is `link repo <key> to rbt profile <name>?
// [y/N] ` and the default is No (T-04-33); only y or yes (any case) links; EOF with
// nothing typed is no answer at all.
func TestReadLinkAnswer(t *testing.T) {
	for _, tc := range []struct {
		in       string
		yes, ans bool
	}{
		{"y\n", true, true},
		{"Y\n", true, true},
		{"yes\n", true, true},
		{" YES \n", true, true},
		{"\n", false, true},
		{"n\n", false, true},
		{"no\n", false, true},
		{"maybe\n", false, true},
		{"yy\n", false, true},
		{"y", true, true}, // typed y, then the terminal closed
		{"", false, false},
	} {
		var out bytes.Buffer
		yes, answered := readLinkAnswer(strings.NewReader(tc.in), &out, "p72", "work")
		if yes != tc.yes || answered != tc.ans {
			t.Errorf("answer %q: yes=%v answered=%v, want %v %v", tc.in, yes, answered, tc.yes, tc.ans)
		}
		if want := "link repo p72 to rbt profile work? [y/N] "; !strings.Contains(out.String(), want) {
			t.Errorf("answer %q: prompt = %q, want %q", tc.in, out.String(), want)
		}
	}
}
