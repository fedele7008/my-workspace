package directive

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
	"my-workspace/pkg/protocol"
)

func sp(s string) *string { return &s }

func TestParse(t *testing.T) {
	t.Run("blank lines are ignored", func(t *testing.T) {
		in := "\n{\"op\":\"cd\",\"path\":\"/a\"}\n   \n\t\n{\"op\":\"export\",\"name\":\"X\",\"value\":\"1\"}\n\n"
		ds, err := Parse(strings.NewReader(in))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if len(ds) != 2 || ds[0].Op != "cd" || ds[1].Op != "export" || ds[1].Value == nil || *ds[1].Value != "1" {
			t.Fatalf("Parse = %+v", ds)
		}
	})
	t.Run("empty input is no directives", func(t *testing.T) {
		ds, err := Parse(strings.NewReader(""))
		if err != nil || len(ds) != 0 {
			t.Fatalf("Parse = %+v, %v", ds, err)
		}
	})
	for name, in := range map[string]string{
		"unknown field":    `{"op":"export","name":"X","vaule":"1"}`,
		"not json":         `cd /tmp`,
		"trailing data":    `{"op":"cd","path":"/a"} {"op":"cd","path":"/b"}`,
		"wrong field type": `{"op":"cd","path":7}`,
	} {
		t.Run(name+" is rejected", func(t *testing.T) {
			if _, err := Parse(strings.NewReader(in)); !errors.Is(err, ErrRejected) {
				t.Fatalf("Parse err = %v, want ErrRejected", err)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "afile")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		ds   []protocol.Directive
		ctx  Context
		ok   bool
	}{
		{"valid cd plus export", []protocol.Directive{{Op: "cd", Path: dir}, {Op: "export", Name: "A_1", Value: sp("v")}}, ContextRun, true},
		{"export of the empty string", []protocol.Directive{{Op: "export", Name: "A", Value: sp("")}}, ContextRun, true},
		{"relative cd path", []protocol.Directive{{Op: "cd", Path: "work"}}, ContextRun, false},
		{"relative cd path that exists", []protocol.Directive{{Op: "cd", Path: "."}}, ContextRun, false},
		{"empty cd path", []protocol.Directive{{Op: "cd"}}, ContextRun, false},
		{"nonexistent cd target", []protocol.Directive{{Op: "cd", Path: filepath.Join(dir, "nope")}}, ContextRun, false},
		{"cd target is a file", []protocol.Directive{{Op: "cd", Path: file}}, ContextRun, false},
		{"NUL in a value", []protocol.Directive{{Op: "export", Name: "A", Value: sp("a\x00b")}}, ContextRun, false},
		{"NUL in a path", []protocol.Directive{{Op: "cd", Path: dir + "\x00"}}, ContextRun, false},
		{"env name starting with a digit", []protocol.Directive{{Op: "export", Name: "1X", Value: sp("v")}}, ContextRun, false},
		{"env name with a dash", []protocol.Directive{{Op: "export", Name: "A-B", Value: sp("v")}}, ContextRun, false},
		{"empty env name", []protocol.Directive{{Op: "export", Value: sp("v")}}, ContextRun, false},
		{"export without value", []protocol.Directive{{Op: "export", Name: "A"}}, ContextRun, false},
		{"cd under ContextInit", []protocol.Directive{{Op: "cd", Path: dir}}, ContextInit, false},
		{"export under ContextInit", []protocol.Directive{{Op: "export", Name: "A", Value: sp("v")}}, ContextInit, true},
		{"unknown op", []protocol.Directive{{Op: "eval", Name: "A"}}, ContextRun, false},
		{"unknown op among valid ones", []protocol.Directive{{Op: "export", Name: "A", Value: sp("v")}, {Op: "rm"}, {Op: "cd", Path: dir}}, ContextRun, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.ds, tc.ctx, "example")
			if tc.ok && err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrRejected) {
				t.Fatalf("Validate err = %v, want ErrRejected", err)
			}
		})
	}
}

// finalizeFixture writes the add-on's directive lines and an empty shell file.
func finalizeFixture(t *testing.T, lines string) (addonFile, shellFile string) {
	t.Helper()
	dir := t.TempDir()
	addonFile = filepath.Join(dir, "mw.addon.1")
	shellFile = filepath.Join(dir, "mw.shell.1")
	if err := os.WriteFile(addonFile, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shellFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return addonFile, shellFile
}

func TestFinalizeRejectsUnknownOp(t *testing.T) {
	work := t.TempDir()
	in := `{"op":"cd","path":"` + work + `"}` + "\n" +
		`{"op":"teleport","path":"/tmp"}` + "\n" +
		`{"op":"export","name":"A","value":"1"}` + "\n"
	addonFile, shellFile := finalizeFixture(t, in)
	_, err := Finalize(addonFile, shellFile, dialect.Bash, "example")
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("Finalize err = %v, want ErrRejected", err)
	}
	if info, err := os.Stat(shellFile); err != nil || info.Size() != 0 {
		t.Fatalf("shell file after rejection: %v, %v; want 0 bytes", info, err)
	}
}

func TestFinalizeWritesInOrder(t *testing.T) {
	work := t.TempDir()
	in := `{"op":"cd","path":"` + work + `"}` + "\n" + `{"op":"export","name":"MW_EXAMPLE_LAST","value":"it's"}` + "\n"
	addonFile, shellFile := finalizeFixture(t, in)
	n, err := Finalize(addonFile, shellFile, dialect.Bash, "example")
	if err != nil || n != 2 {
		t.Fatalf("Finalize = %d, %v; want 2, nil", n, err)
	}
	cd, _ := dialect.Bash.RenderCd(work)
	ex, _ := dialect.Bash.RenderExport("MW_EXAMPLE_LAST", "it's")
	got, err := os.ReadFile(shellFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != cd+ex {
		t.Fatalf("shell file = %q, want %q", got, cd+ex)
	}
}

func TestFinalizeRefusesSymlinkedShellFile(t *testing.T) {
	work := t.TempDir()
	addonFile, shellFile := finalizeFixture(t, `{"op":"cd","path":"`+work+`"}`+"\n")
	victim := filepath.Join(filepath.Dir(shellFile), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(shellFile), "link")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Finalize(addonFile, link, dialect.Bash, "example"); err == nil {
		t.Fatalf("Finalize followed a symlink")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("symlink target was modified: %q", b)
	}
}

func TestFinalizeEmptyAddonFile(t *testing.T) {
	addonFile, shellFile := finalizeFixture(t, "")
	n, err := Finalize(addonFile, shellFile, dialect.Fish, "example")
	if err != nil || n != 0 {
		t.Fatalf("Finalize = %d, %v; want 0, nil", n, err)
	}
}

func exportMW(name, value string) protocol.Directive {
	return protocol.Directive{Op: protocol.OpExport, Name: name, Value: sp(value)}
}

func TestValidateRejects(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		ds   []protocol.Directive
	}{
		{"unknown op", []protocol.Directive{{Op: "bogus"}}},
		{"NUL in a value", []protocol.Directive{exportMW("MW_EXAMPLE_A", "a\x00b")}},
		{"export IFS", []protocol.Directive{exportMW("IFS", "x")}},
		{"export PATH", []protocol.Directive{exportMW("PATH", "/x")}},
		{"export PROMPT_COMMAND", []protocol.Directive{exportMW("PROMPT_COMMAND", "x")}},
		{"export BASH_ENV", []protocol.Directive{exportMW("BASH_ENV", "/x")}},
		{"export fish_function_path", []protocol.Directive{exportMW("fish_function_path", "/x")}},
		{"export zsh tied path", []protocol.Directive{exportMW("path", "/x")}},
		{"export __mw_x", []protocol.Directive{exportMW("__mw_x", "x")}},
		{"unset PATH", []protocol.Directive{{Op: protocol.OpUnset, Name: "PATH"}}},
		{"export MW_CORE from add-on example", []protocol.Directive{exportMW("MW_CORE", "x")}},
		{"cd relative", []protocol.Directive{{Op: protocol.OpCd, Path: "rel/dir"}}},
		{"cd nonexistent", []protocol.Directive{{Op: protocol.OpCd, Path: filepath.Join(dir, "nope")}}},
		{"path_prepend empty", []protocol.Directive{{Op: protocol.OpPathPrepend, Path: ""}}},
		{"path_prepend relative", []protocol.Directive{{Op: protocol.OpPathPrepend, Path: "rel"}}},
		{"path_prepend with a colon", []protocol.Directive{{Op: protocol.OpPathPrepend, Path: "/a:b"}}},
		{"path_remove with a colon", []protocol.Directive{{Op: protocol.OpPathRemove, Path: "/a:b"}}},
		{"path_prepend carrying a name", []protocol.Directive{{Op: protocol.OpPathPrepend, Path: "/a", Name: "X"}}},
		{"path_remove carrying a value", []protocol.Directive{{Op: protocol.OpPathRemove, Path: "/a", Value: sp("v")}}},
		{"unset carrying a value", []protocol.Directive{{Op: protocol.OpUnset, Name: "MW_EXAMPLE_A", Value: sp("v")}}},
		{"1001 directives", func() []protocol.Directive {
			ds := make([]protocol.Directive, 1001)
			for i := range ds {
				ds[i] = exportMW("MW_EXAMPLE_A", "v")
			}
			return ds
		}()},
		{"over 1 MiB of directive data", []protocol.Directive{exportMW("MW_EXAMPLE_A", strings.Repeat("x", 1<<20+1))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.ds, ContextRun, "example")
			if !errors.Is(err, ErrRejected) {
				t.Fatalf("Validate err = %v, want ErrRejected", err)
			}
			if !strings.Contains(err.Error(), "no directives applied") {
				t.Fatalf("error %q does not say that nothing was applied", err)
			}
		})
	}
	t.Run("a 1000-directive batch is accepted", func(t *testing.T) {
		ds := make([]protocol.Directive, 1000)
		for i := range ds {
			ds[i] = exportMW("MW_EXAMPLE_A", "v")
		}
		if err := Validate(ds, ContextRun, "example"); err != nil {
			t.Fatalf("Validate: %v", err)
		}
	})

	parseCases := []struct {
		name, in, wantLine string
	}{
		{"extra field", `{"op":"export","name":"MW_EXAMPLE_A","vaule":"1"}`, "directive line 1"},
		{"malformed JSON at line 3", "{\"op\":\"cd\",\"path\":\"/\"}\n{\"op\":\"cd\",\"path\":\"/\"}\n{not json\n", "directive line 3"},
		{"1001 lines", strings.Repeat(`{"op":"unset","name":"MW_EXAMPLE_A"}`+"\n", 1001), "no directives applied"},
		{"over 1 MiB", strings.Repeat(" ", 1<<20+1), "no directives applied"},
	}
	for _, tc := range parseCases {
		t.Run("Parse: "+tc.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tc.in))
			if !errors.Is(err, ErrRejected) {
				t.Fatalf("Parse err = %v, want ErrRejected", err)
			}
			if !strings.Contains(err.Error(), tc.wantLine) {
				t.Fatalf("error %q lacks %q", err, tc.wantLine)
			}
		})
	}
	t.Run("Parse: 1000 lines are accepted", func(t *testing.T) {
		ds, err := Parse(strings.NewReader(strings.Repeat(`{"op":"unset","name":"MW_EXAMPLE_A"}`+"\n", 1000)))
		if err != nil || len(ds) != 1000 {
			t.Fatalf("Parse = %d directives, %v", len(ds), err)
		}
	})
}

func TestValidateNamespace(t *testing.T) {
	ok := func(addon, name string) bool {
		return Validate([]protocol.Directive{exportMW(name, "v")}, ContextRun, addon) == nil
	}
	if !ok("example", "MW_EXAMPLE_LAST") {
		t.Error("example may not export MW_EXAMPLE_LAST")
	}
	if ok("other", "MW_EXAMPLE_LAST") {
		t.Error("add-on other exported MW_EXAMPLE_LAST")
	}
	if !ok("my-tool", "MW_MY_TOOL_X") {
		t.Error("add-on my-tool may not export MW_MY_TOOL_X")
	}
	for _, name := range []string{"MW_MY_TOOL", "MW_MY_TOOLX", "MW_DIRECTIVE_FILE", "MW_DISABLE", "MW_CONFIG_DIR"} {
		if ok("my-tool", name) {
			t.Errorf("add-on my-tool exported %s", name)
		}
	}
	if err := Validate([]protocol.Directive{{Op: protocol.OpUnset, Name: "MW_CORE"}}, ContextRun, "example"); !errors.Is(err, ErrRejected) {
		t.Errorf("unset MW_CORE err = %v, want ErrRejected", err)
	}
	if !ok("example", "HOME_EXTRA") {
		t.Error("an ordinary name outside MW_ was rejected")
	}
}

// TestValidateCoreNamesDeniedForOverlappingAddon: an add-on whose name makes
// MW_<ADDON>_ a prefix of a core variable must still not export or unset it
// (WR-02), while its genuine namespace stays usable.
func TestValidateCoreNamesDeniedForOverlappingAddon(t *testing.T) {
	cases := []struct{ addon, name string }{
		{"state", "MW_STATE_DIR"}, {"cache", "MW_CACHE_DIR"},
		{"addon", "MW_ADDON_DIR"}, {"addon", "MW_ADDON_CONFIG"},
		{"command", "MW_COMMAND_ID"}, {"core", "MW_CORE_VERSION"},
		{"directive", "MW_DIRECTIVE_FILE"}, {"directives", "MW_DIRECTIVES"},
		{"config", "MW_CONFIG_DIR"}, {"disable", "MW_DISABLE"},
		{"addon", "MW_ADDON_SETTINGS"},
		// MW_QUERY_ is the add-on `query`'s own namespace and a prefix of the
		// query depth guard: only coreNames keeps it from being cleared.
		{"query", "MW_QUERY_DEPTH"},
		// The lifecycle contract names (Phase 3).
		{"request", "MW_REQUEST_FD"}, {"result", "MW_RESULT_FD"}, {"bundle", "MW_BUNDLE_PASSWORD"},
		// `doctor --online` (Phase 3.1): an add-on named doctor owns MW_DOCTOR_.
		{"doctor", "MW_DOCTOR_ONLINE"},
		// The names and symbols channels (Phase 03.2).
		{"ui", "MW_UI"}, {"command", "MW_COMMAND_NAMES"},
	}
	for _, c := range cases {
		if err := Validate([]protocol.Directive{exportMW(c.name, "v")}, ContextRun, c.addon); !errors.Is(err, ErrRejected) {
			t.Errorf("add-on %s export %s err = %v, want ErrRejected", c.addon, c.name, err)
		}
		if err := Validate([]protocol.Directive{{Op: protocol.OpUnset, Name: c.name}}, ContextRun, c.addon); !errors.Is(err, ErrRejected) {
			t.Errorf("add-on %s unset %s err = %v, want ErrRejected", c.addon, c.name, err)
		}
	}
	if err := Validate([]protocol.Directive{exportMW("MW_STATE_LAST", "v")}, ContextRun, "state"); err != nil {
		t.Errorf("add-on state own namespace MW_STATE_LAST rejected: %v", err)
	}
}

// TestValidateDeniesShellControlNames: the tied zsh uppercase twins and the
// read-only names of every shell are refused for export and unset (WR-03).
func TestValidateDeniesShellControlNames(t *testing.T) {
	for _, name := range []string{
		"path", "PATH", "fpath", "FPATH", "cdpath", "CDPATH", "manpath", "MANPATH",
		"module_path", "MODULE_PATH", "mailpath", "MAILPATH", "psvar", "PSVAR",
		"UID", "EUID", "PPID", "ARGC", "HISTCMD", "LINENO", "RANDOM", "SECONDS", "BASHPID",
		"version", "hostname", "history", "umask", "last_pid", "fish_pid", "status", "pipestatus", "SHLVL", "_",
	} {
		for _, d := range []protocol.Directive{exportMW(name, "v"), {Op: protocol.OpUnset, Name: name}} {
			if err := Validate([]protocol.Directive{d}, ContextRun, "example"); !errors.Is(err, ErrRejected) {
				t.Errorf("%s %s err = %v, want ErrRejected", d.Op, name, err)
			}
		}
	}
}

func TestContextInit(t *testing.T) {
	dir := t.TempDir()
	for name, d := range map[string]protocol.Directive{
		"cd":          {Op: protocol.OpCd, Path: dir},
		"path_remove": {Op: protocol.OpPathRemove, Path: "/a"},
	} {
		if err := Validate([]protocol.Directive{d}, ContextInit, "example"); !errors.Is(err, ErrRejected) {
			t.Errorf("ContextInit accepted %s: %v", name, err)
		}
	}
	for name, d := range map[string]protocol.Directive{
		"path_prepend": {Op: protocol.OpPathPrepend, Path: "/a"},
		"export":       exportMW("MW_EXAMPLE_A", "v"),
		"unset":        {Op: protocol.OpUnset, Name: "MW_EXAMPLE_A"},
	} {
		if err := Validate([]protocol.Directive{d}, ContextInit, "example"); err != nil {
			t.Errorf("ContextInit rejected %s: %v", name, err)
		}
	}
	// Init text is replayable, so path_prepend renders the shell-side idempotent
	// form and never a Go-computed PATH snapshot.
	got, err := RenderAllFor(dialect.Bash, "example", []protocol.Directive{{Op: protocol.OpPathPrepend, Path: "/opt/x"}}, ContextInit, func(string) string { return "/stale" })
	want, _ := dialect.Bash.RenderPathPrepend("/opt/x")
	if err != nil || got != want || strings.Contains(got, "/stale") {
		t.Errorf("init render = %q, %v; want %q", got, err, want)
	}
}

func TestPathFold(t *testing.T) {
	pre := func(p string) protocol.Directive { return protocol.Directive{Op: protocol.OpPathPrepend, Path: p} }
	rem := func(p string) protocol.Directive { return protocol.Directive{Op: protocol.OpPathRemove, Path: p} }
	cases := []struct {
		name    string
		entries []string
		ops     []protocol.Directive
		want    []string
	}{
		{"prepend a new entry", []string{"/a", "/b"}, []protocol.Directive{pre("/c")}, []string{"/c", "/a", "/b"}},
		{"prepend a present entry is a no-op", []string{"/a", "/b"}, []protocol.Directive{pre("/b")}, []string{"/a", "/b"}},
		{"remove an entry", []string{"/a", "/b"}, []protocol.Directive{rem("/a")}, []string{"/b"}},
		{"remove drops every occurrence", []string{"/x", "/a", "/x"}, []protocol.Directive{rem("/x")}, []string{"/a"}},
		{"remove an absent entry", []string{"/a", "/b"}, []protocol.Directive{rem("/zz")}, []string{"/a", "/b"}},
		{"prepend twice leaves one entry", []string{"/a"}, []protocol.Directive{pre("/c"), pre("/c")}, []string{"/c", "/a"}},
		{"prepend then remove", []string{"/a"}, []protocol.Directive{pre("/c"), rem("/c")}, []string{"/a"}},
		{"empty entries are kept verbatim", []string{"", "/a", ""}, []protocol.Directive{rem("/a")}, []string{"", ""}},
		{"empty starting PATH", nil, []protocol.Directive{pre("/c")}, []string{"/c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := foldPath(tc.entries, tc.ops)
			if !reflect.DeepEqual(append([]string(nil), got...), append([]string(nil), tc.want...)) {
				t.Fatalf("foldPath = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("RenderAll folds into one PATH assignment at the first PATH op", func(t *testing.T) {
		ds := []protocol.Directive{
			exportMW("MW_EXAMPLE_X", "1"),
			pre("/c"),
			exportMW("MW_EXAMPLE_Y", "2"),
			rem("/a"),
			{Op: protocol.OpUnset, Name: "MW_EXAMPLE_X"},
		}
		got, err := RenderAllFor(dialect.Bash, "example", ds, ContextRun, func(k string) string {
			if k == "PATH" {
				return "/a:/b"
			}
			return ""
		})
		if err != nil {
			t.Fatal(err)
		}
		x, _ := dialect.Bash.RenderExport("MW_EXAMPLE_X", "1")
		y, _ := dialect.Bash.RenderExport("MW_EXAMPLE_Y", "2")
		set, _ := dialect.Bash.RenderPathSet([]string{"/c", "/b"})
		un, _ := dialect.Bash.RenderUnset("MW_EXAMPLE_X")
		if want := x + set + y + un; got != want {
			t.Fatalf("RenderAll =\n%q\nwant\n%q", got, want)
		}
		if strings.Count(got, "PATH=") != 1 {
			t.Fatalf("expected exactly one PATH assignment in %q", got)
		}
	})
}

func TestRenderOrder(t *testing.T) {
	ds := []protocol.Directive{exportMW("MW_EXAMPLE_X", "1"), {Op: protocol.OpUnset, Name: "MW_EXAMPLE_X"}}
	for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
		got, err := RenderAllFor(sh, "example", ds, ContextRun, os.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		ex, _ := sh.RenderExport("MW_EXAMPLE_X", "1")
		un, _ := sh.RenderUnset("MW_EXAMPLE_X")
		if got != ex+un {
			t.Errorf("%s: RenderAll = %q, want export then unset %q", sh, got, ex+un)
		}
	}
}

func TestFinalizeSafety(t *testing.T) {
	work := t.TempDir()
	line := `{"op":"cd","path":"` + work + `"}` + "\n"
	t.Run("a fresh empty regular file is written", func(t *testing.T) {
		addonFile, shellFile := finalizeFixture(t, line)
		if n, err := Finalize(addonFile, shellFile, dialect.Bash, "example"); err != nil || n != 1 {
			t.Fatalf("Finalize = %d, %v", n, err)
		}
		if b, _ := os.ReadFile(shellFile); len(b) == 0 {
			t.Fatal("nothing was written")
		}
	})
	notRejected := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("Finalize succeeded on an unsafe shell file")
		}
		if errors.Is(err, ErrRejected) {
			t.Fatalf("Finalize err = %v wraps ErrRejected; an unsafe file is a write failure (exit 70), not a rejected batch (65)", err)
		}
	}
	t.Run("symlink", func(t *testing.T) {
		addonFile, shellFile := finalizeFixture(t, line)
		link := filepath.Join(filepath.Dir(shellFile), "link")
		if err := os.Symlink(shellFile, link); err != nil {
			t.Fatal(err)
		}
		_, err := Finalize(addonFile, link, dialect.Bash, "example")
		notRejected(t, err)
		if b, _ := os.ReadFile(shellFile); len(b) != 0 {
			t.Fatalf("symlink target was written: %q", b)
		}
	})
	t.Run("directory", func(t *testing.T) {
		addonFile, _ := finalizeFixture(t, line)
		_, err := Finalize(addonFile, t.TempDir(), dialect.Bash, "example")
		notRejected(t, err)
	})
	t.Run("owned by another uid", func(t *testing.T) {
		addonFile, shellFile := finalizeFixture(t, line)
		orig := euid
		euid = func() int { return orig() + 1 }
		defer func() { euid = orig }()
		_, err := Finalize(addonFile, shellFile, dialect.Bash, "example")
		notRejected(t, err)
		if b, _ := os.ReadFile(shellFile); len(b) != 0 {
			t.Fatalf("a foreign-owned file was written: %q", b)
		}
	})
	t.Run("non-empty", func(t *testing.T) {
		addonFile, shellFile := finalizeFixture(t, line)
		if err := os.WriteFile(shellFile, []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Finalize(addonFile, shellFile, dialect.Bash, "example")
		notRejected(t, err)
		if b, _ := os.ReadFile(shellFile); string(b) != "keep\n" {
			t.Fatalf("non-empty file was modified: %q", b)
		}
	})
	t.Run("missing", func(t *testing.T) {
		addonFile, shellFile := finalizeFixture(t, line)
		_, err := Finalize(addonFile, shellFile+".nope", dialect.Bash, "example")
		notRejected(t, err)
	})
}

func TestFinalizeLineNumbers(t *testing.T) {
	work := t.TempDir()
	// A blank line between the directives: the bad op sits on line 3.
	in := `{"op":"cd","path":"` + work + `"}` + "\n\n" + `{"op":"teleport"}` + "\n"
	addonFile, shellFile := finalizeFixture(t, in)
	_, err := Finalize(addonFile, shellFile, dialect.Bash, "example")
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("Finalize err = %v, want ErrRejected", err)
	}
	if want := "directive line 3: "; !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), "; no directives applied") {
		t.Fatalf("error %q, want prefix %q and suffix %q", err, want, "; no directives applied")
	}
	if b, _ := os.ReadFile(shellFile); len(b) != 0 {
		t.Fatalf("shell file written on rejection: %q", b)
	}
}

// TestValidateLifecycleNamesReservedMessage: the bundle password and the __import
// descriptors are core-owned. An add-on whose own namespace is a prefix of one of
// them (bundle, request, result) is told the name is reserved for my-workspace,
// for export and for unset alike (T-03-19).
func TestValidateLifecycleNamesReservedMessage(t *testing.T) {
	for _, c := range []struct{ addon, name string }{
		{"bundle", "MW_BUNDLE_PASSWORD"}, {"request", "MW_REQUEST_FD"}, {"result", "MW_RESULT_FD"},
	} {
		for op, d := range map[string]protocol.Directive{
			"export": exportMW(c.name, "v"),
			"unset":  {Op: protocol.OpUnset, Name: c.name},
		} {
			err := Validate([]protocol.Directive{d}, ContextRun, c.addon)
			if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "reserved for my-workspace") {
				t.Errorf("add-on %s %s %s: err = %v, want a rejection reserved for my-workspace", c.addon, op, c.name, err)
			}
		}
	}
}
