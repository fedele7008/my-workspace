package directive

import (
	"errors"
	"os"
	"path/filepath"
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
