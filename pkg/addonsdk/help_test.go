package addonsdk

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// helpSpec is a spec with a command name that can be renamed through the
// context: two flags (one with a shorthand), a positional argument and examples.
func helpSpec() CommandSpec {
	fs := pflag.NewFlagSet("clone", pflag.ContinueOnError)
	fs.String("ref", "", "branch or tag to check out")
	fs.String("dir", "", "directory name inside the parent")
	fs.BoolP("no-cd", "n", false, "do not cd into the clone")
	return CommandSpec{
		Sub:      "clone",
		Summary:  "clone a repo and register it",
		Usage:    "clone <url> [<ref>] [--ref REF] [--dir NAME] [--no-cd]",
		Examples: []string{"clone git@host:p.git main", "clone https://host/n.git"},
		Flags:    fs,
		MinArgs:  1,
		MaxArgs:  2,
	}
}

// renamed is a context where the user renamed the repo command to rp.
func renamed() Context {
	return Context{names: map[string]string{"repo": "rp"}, defaults: map[string]string{"repo": "repo"}}
}

func TestCommandSpecParse(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantDone bool
		wantOut  string // substring of stdout
		wantErr  string // substring of stderr; empty means stderr must be empty
		wantRest []string
	}{
		{"help word", []string{"help"}, 0, true, "usage: rp clone <url>", "", nil},
		{"long flag", []string{"--help"}, 0, true, "usage: rp clone <url>", "", nil},
		{"short flag", []string{"-h"}, 0, true, "usage: rp clone <url>", "", nil},
		{"help beside another argument is data", []string{"x", "help"}, 0, false, "", "", []string{"x", "help"}},
		{"help after the maximum is a usage error", []string{"x", "y", "help"}, 2, true, "", "rp clone: takes at most 2 arguments, received 3", nil},
		{"unknown flag", []string{"--nope"}, 2, true, "", "rp clone: unknown flag: --nope", nil},
		{"missing argument", nil, 2, true, "", "rp clone: missing <url>", nil},
		{"flags and arguments", []string{"u", "--ref", "r", "main"}, 0, false, "", "", []string{"u", "main"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			rest, code, done := helpSpec().Parse(renamed(), "repo", c.args, &out, &errb)
			if code != c.wantCode || done != c.wantDone {
				t.Fatalf("code, done = %d, %v; want %d, %v (stderr %q)", code, done, c.wantCode, c.wantDone, errb.String())
			}
			if !strings.Contains(out.String(), c.wantOut) {
				t.Errorf("stdout %q lacks %q", out.String(), c.wantOut)
			}
			if c.wantErr == "" && errb.Len() != 0 {
				t.Errorf("stderr = %q, want empty", errb.String())
			}
			if c.wantErr != "" {
				if !strings.Contains(errb.String(), c.wantErr) {
					t.Errorf("stderr %q lacks %q", errb.String(), c.wantErr)
				}
				if out.Len() != 0 {
					t.Errorf("a usage error wrote stdout: %q", out.String())
				}
				if n := strings.Count(errb.String(), "\n"); n != 3 {
					t.Errorf("a usage error is %d lines, want 3: %q", n, errb.String())
				}
			}
			if !c.wantDone && strings.Join(rest, "|") != strings.Join(c.wantRest, "|") {
				t.Errorf("rest = %q, want %q", rest, c.wantRest)
			}
		})
	}
}

// TestMissingSecondArgument: a spec that needs two arguments names the one that
// is missing, not always the first placeholder.
func TestMissingSecondArgument(t *testing.T) {
	spec := CommandSpec{
		Sub:     "mv",
		Summary: "rename a checkout",
		Usage:   "mv <target> <name-or-path>",
		Flags:   pflag.NewFlagSet("mv", pflag.ContinueOnError),
		MinArgs: 2,
		MaxArgs: 2,
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "rp mv: missing <target>"},
		{[]string{"p72"}, "rp mv: missing <name-or-path>"},
	} {
		var out, errb bytes.Buffer
		_, code, done := spec.Parse(renamed(), "repo", c.args, &out, &errb)
		if code != 2 || !done || !strings.Contains(errb.String(), c.want) {
			t.Errorf("Parse(%q) = %d, %v, stderr %q; want 2, true, %q", c.args, code, done, errb.String(), c.want)
		}
	}
}

func TestWriteHelp(t *testing.T) {
	spec := helpSpec()
	var b bytes.Buffer
	spec.WriteHelp(&b, renamed(), "repo")
	got := b.String()

	if !strings.HasPrefix(got, "usage: rp clone <url> [<ref>]") {
		t.Errorf("help starts with %q", strings.SplitN(got, "\n", 2)[0])
	}
	if !strings.Contains(got, "clone a repo and register it\n") {
		t.Errorf("the summary is missing:\n%s", got)
	}
	for _, ex := range []string{"  rp clone git@host:p.git main\n", "  rp clone https://host/n.git\n"} {
		if !strings.Contains(got, ex) {
			t.Errorf("example %q is missing:\n%s", ex, got)
		}
	}
	if !strings.Contains(got, "`rp clone help` (help as the only argument) also shows this help") {
		t.Errorf("the help-word note is missing:\n%s", got)
	}
	if strings.Contains(got, "repo clone") {
		t.Errorf("the help names the default command:\n%s", got)
	}

	// Every flag of the set is listed, one line each, plus the help flag.
	flags := 0
	spec.Flags.VisitAll(func(f *pflag.Flag) {
		flags++
		if !strings.Contains(got, "--"+f.Name) || !strings.Contains(got, f.Usage) {
			t.Errorf("flag --%s or its description is not listed:\n%s", f.Name, got)
		}
	})
	_, section, _ := strings.Cut(got, "flags:\n")
	section, _, _ = strings.Cut(section, "\n\n")
	if lines := strings.Count(section, "\n") + 1; lines != flags+1 {
		t.Errorf("flags section has %d lines, want %d flags plus the help line:\n%s", lines, flags, section)
	}

	// A context without names prints the id, so a default setup is unchanged.
	b.Reset()
	spec.WriteHelp(&b, Context{}, "repo")
	if !strings.HasPrefix(b.String(), "usage: repo clone <url>") {
		t.Errorf("default-name help starts with %q", strings.SplitN(b.String(), "\n", 2)[0])
	}
}

func TestUsageError(t *testing.T) {
	var b bytes.Buffer
	code := helpSpec().UsageError(&b, renamed(), "repo", errors.New("unknown flag: --\x1b[31mred"))
	if code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
	want := "rp clone: unknown flag: --[31mred\n" +
		"usage: rp clone <url> [<ref>] [--ref REF] [--dir NAME] [--no-cd]\n" +
		"run 'rp clone -h' for help\n"
	if b.String() != want {
		t.Errorf("usage error:\n%q\nwant\n%q", b.String(), want)
	}

	// Without sub-commands the display name is the command's name alone.
	spec := helpSpec()
	spec.Sub = ""
	spec.Usage = "<what>"
	b.Reset()
	spec.UsageError(&b, renamed(), "repo", errors.New("missing <what>"))
	if !strings.HasPrefix(b.String(), "rp: missing <what>\n") || !strings.HasSuffix(b.String(), "run 'rp -h' for help\n") {
		t.Errorf("no-Sub usage error = %q", b.String())
	}
}

func TestFlagCandidates(t *testing.T) {
	spec := helpSpec()
	values := func(prefix string) string {
		var vs []string
		for _, c := range spec.FlagCandidates(prefix) {
			vs = append(vs, c.Value)
		}
		return strings.Join(vs, " ")
	}
	if got := values("--re"); got != "--ref" {
		t.Errorf("--re candidates = %q, want only --ref", got)
	}
	if got := values("--d"); got != "--dir" {
		t.Errorf("--d candidates = %q, want only --dir", got)
	}
	if got := values("--h"); got != "--help" {
		t.Errorf("--h candidates = %q, want only --help", got)
	}
	if got := values("-"); got != "--dir --no-cd -n --ref --help" {
		t.Errorf("- candidates = %q", got)
	}
	if got := values("--zzz"); got != "" {
		t.Errorf("--zzz candidates = %q, want none", got)
	}
	for _, c := range spec.FlagCandidates("--ref") {
		if c.Description != "branch or tag to check out" {
			t.Errorf("description = %q, want the flag's usage line", c.Description)
		}
	}
}
