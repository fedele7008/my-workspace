package repoaddon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

const asciiUI = `{"symbols":{"arrow":"->","ok":"ok","warn":"!!","error":"x"}}`

func TestParseColumns(t *testing.T) {
	all := slices.Clone(AllColumns)

	t.Run("order, case and duplicates", func(t *testing.T) {
		got, warns := ParseColumns([]string{"Path", "alias", "path"})
		if !slices.Equal(got, []Column{"path", "alias"}) || len(warns) != 0 {
			t.Errorf("got %v, warnings %v; want [path alias] and none", got, warns)
		}
	})
	t.Run("absent is the default, silently", func(t *testing.T) {
		got, warns := ParseColumns(nil)
		if !slices.Equal(got, all) || len(warns) != 0 {
			t.Errorf("got %v, warnings %v", got, warns)
		}
	})
	t.Run("unknown name falls back with one warning", func(t *testing.T) {
		got, warns := ParseColumns([]string{"alias", "nope", "path"})
		if !slices.Equal(got, all) || len(warns) != 1 {
			t.Fatalf("got %v, warnings %v", got, warns)
		}
		want := "addons.repo.settings.columns: unknown column nope (use alias, project, version, ref, path), using the default"
		if warns[0] != want {
			t.Errorf("warning = %q, want %q", warns[0], want)
		}
	})
	t.Run("empty list is every column, with no warning", func(t *testing.T) {
		got, warns := ParseColumns([]string{})
		if !slices.Equal(got, all) || len(warns) != 0 {
			t.Errorf("got %v, warnings %v", got, warns)
		}
	})
	t.Run("the returned default is a copy", func(t *testing.T) {
		got, _ := ParseColumns(nil)
		got[0] = "path"
		if AllColumns[0] != "alias" {
			t.Errorf("AllColumns was changed: %v", AllColumns)
		}
	})
	t.Run("a hostile name stays out of the terminal (T-03.2-54)", func(t *testing.T) {
		_, warns := ParseColumns([]string{"\x1b]0;PWNED\x07"})
		if len(warns) != 1 || strings.ContainsAny(warns[0], "\x1b\x07") {
			t.Errorf("warnings = %q", warns)
		}
	})
}

func TestCellsFor(t *testing.T) {
	const home = "/home/u"
	p := Profile{Alias: "a", Project: "proj", Version: "1.0", Ref: "main", Parent: "~/work", Dir: "d"}

	if got := CellsFor(p, home, []Column{"ref", "alias"}); !slices.Equal(got, []string{"main", "a"}) {
		t.Errorf("[ref alias] = %q", got)
	}
	if got := CellsFor(p, home, AllColumns); !slices.Equal(got, Cells(p, home)) || len(got) != 5 || got[4] != "~/work/d" {
		t.Errorf("all columns = %q, Cells = %q", got, Cells(p, home))
	}
	if got := HeaderFor([]Column{"path", "alias"}); !slices.Equal(got, []string{"path", "alias"}) {
		t.Errorf("HeaderFor = %q", got)
	}
	if !slices.Equal(Header, HeaderFor(AllColumns)) {
		t.Errorf("Header = %q", Header)
	}
}

// uiCtx is base with the symbols the core hands over in MW_UI. The set is
// private to the SDK, so it is read from the env the way an add-on does: the
// caller sets MW_UI first (asciiUI is what the core sends under a POSIX locale).
func uiCtx(base addonsdk.Context) addonsdk.Context {
	ctx := addonsdk.FromEnv()
	ctx.Addon, ctx.AddonConfig, ctx.Directives, ctx.StateDir = base.Addon, base.AddonConfig, base.Directives, base.StateDir
	ctx.Settings, ctx.Core = base.Settings, base.Core
	return ctx
}

func TestJumpSymbols(t *testing.T) {
	t.Run("ascii", func(t *testing.T) {
		ctx, _, _ := jumpEnv(t, "one", "two")
		t.Setenv(protocol.EnvUI, asciiUI)
		ctx = uiCtx(ctx)
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{"one"}, &out, &errb); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		if want := "-> one (~/work/one)"; !strings.Contains(errb.String(), want) {
			t.Errorf("stderr = %q, want %q", errb.String(), want)
		}
		if strings.Contains(errb.String(), "→") {
			t.Errorf("stderr holds the unicode arrow: %q", errb.String())
		}
	})
	t.Run("default is byte-identical", func(t *testing.T) {
		t.Setenv(protocol.EnvUI, "")
		ctx, _, _ := jumpEnv(t, "one", "two")
		var out, errb bytes.Buffer
		if code := run(ctx, "jump", []string{"one"}, &out, &errb); code != 0 {
			t.Fatalf("rc = %d", code)
		}
		if want := "→ one (~/work/one)\n"; !strings.Contains(errb.String(), want) {
			t.Errorf("stderr = %q, want %q", errb.String(), want)
		}
	})
	t.Run("picker mark", func(t *testing.T) {
		for _, tc := range []struct{ ui, want string }{{asciiUI, "x"}, {"", "✗"}} {
			ctx, home, _ := jumpEnv(t, "aa", "ab")
			if err := os.RemoveAll(filepath.Join(home, "work", "ab")); err != nil { // ab is missing
				t.Fatal(err)
			}
			t.Setenv(protocol.EnvUI, tc.ui)
			ctx = uiCtx(ctx)
			var reqFile string
			ctx.Core, reqFile = fakeCore(t)
			t.Setenv("FAKE_MODE", "notty")
			var out, errb bytes.Buffer
			if code := run(ctx, "jump", []string{"a"}, &out, &errb); code != protocol.PickExitNoTTY {
				t.Fatalf("rc = %d, stderr %q", code, errb.String())
			}
			var req protocol.PickRequest
			data, err := os.ReadFile(reqFile)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &req); err != nil {
				t.Fatalf("request %q: %v", data, err)
			}
			var marks []string
			for _, it := range req.Items {
				if it.Mark != "" {
					marks = append(marks, it.Mark)
					if !it.Dim || it.ID != filepath.Join(home, "work", "ab") {
						t.Errorf("mark on %+v", it)
					}
				}
			}
			if !slices.Equal(marks, []string{tc.want}) {
				t.Errorf("MW_UI %q: marks = %q, want [%s]", tc.ui, marks, tc.want)
			}
		}
	})
}

func TestLsSymbols(t *testing.T) {
	for _, tc := range []struct{ ui, want string }{{asciiUI, "x"}, {"", "✗"}} {
		a, out, errb, _ := manageApp(t, "", "work/b1") // work/a10 is missing
		t.Setenv(protocol.EnvUI, tc.ui)
		a.Ctx = addonsdk.FromEnv()
		a.Ctx.StateDir = filepath.Join(a.Home, ".state")
		addProfiles(t, a,
			Profile{Alias: "p1", Parent: "~/work", Dir: "b1", Project: "beta", Version: "1", Remote: "r", Ref: "main"},
			Profile{Alias: "p3", Parent: "~/work", Dir: "a10", Project: "alpha", Version: "10", Remote: "r", Ref: "main"},
		)
		if code := runLs(a, nil); code != 0 {
			t.Fatalf("ls rc = %d, stderr %q", code, errb.String())
		}
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[1], tc.want+" ") || strings.HasPrefix(lines[2], tc.want) {
			t.Errorf("MW_UI %q: want the mark %q only on the missing row:\n%s", tc.ui, tc.want, out.String())
		}
		if tc.ui != "" && strings.Contains(out.String(), "✗") {
			t.Errorf("ascii output holds ✗:\n%s", out.String())
		}
	}
}

func TestEditListSymbols(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/prod-1") // prod-2 is missing
	t.Setenv(protocol.EnvUI, asciiUI)
	a.Ctx = addonsdk.FromEnv()
	a.Ctx.StateDir = filepath.Join(a.Home, ".state")
	addProfiles(t, a,
		Profile{Alias: "p1", Parent: "~/work", Dir: "prod-1", Project: "prod", Version: "1", Remote: "r", Ref: "main"},
		Profile{Alias: "p2", Parent: "~/work", Dir: "prod-2", Project: "prod", Version: "2", Remote: "r", Ref: "main"},
	)
	reqs := pickNoTTY(t)
	if code := runEdit(a, []string{"prod", "--alias", "x"}); code != protocol.PickExitNoTTY {
		t.Fatalf("edit rc = %d, stderr %q", code, errb.String())
	}
	// D-05: the candidates go to the core picker; the missing one carries the ascii mark.
	if len(*reqs) != 1 || len((*reqs)[0].Items) != 2 {
		t.Fatalf("requests = %+v, want one over both profiles", *reqs)
	}
	marks := 0
	for _, it := range (*reqs)[0].Items {
		if it.Mark == "✗" {
			t.Errorf("ascii UI sent the ✗ mark: %+v", it)
		}
		if it.Mark == "x" && it.Dim && it.ID == filepath.Join(a.Home, "work", "prod-2") {
			marks++
		}
	}
	if marks != 1 {
		t.Errorf("want only the missing profile marked x: %+v", (*reqs)[0].Items)
	}
}
