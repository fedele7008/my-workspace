package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfigYAML writes config.yaml into the isolated config dir.
func writeConfigYAML(t *testing.T, body string) {
	t.Helper()
	dir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// manifestExe writes an add-on that answers __manifest with the given JSON.
func manifestExe(t *testing.T, name, manifestJSON string) {
	t.Helper()
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-"+name,
		"#!/bin/sh\nif [ \"$1\" = __manifest ]; then\n  printf '%s\\n' '"+manifestJSON+"'\nfi\n")
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestEntryName(t *testing.T) {
	cases := []struct {
		name, config, want string
	}{
		{"no config", "", "mw"},
		{"renamed", "schema: 1\ncore:\n  entry_name: ws\n", "ws"},
		{"invalid name", "schema: 1\ncore:\n  entry_name: 1bad\n", "my-workspace"},
		{"name with a space", "schema: 1\ncore:\n  entry_name: \"a b\"\n", "my-workspace"},
		{"broken config", "schema: 1\ncore: [not closed\n", "my-workspace"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateEnv(t)
			if tc.config != "" {
				writeConfigYAML(t, tc.config)
			}
			if got := entryName(os.Getenv); got != tc.want {
				t.Errorf("entryName = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHelpShell(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"MW_SHELL wins", map[string]string{"MW_SHELL": "fish", "SHELL": "/usr/bin/zsh"}, "fish"},
		{"SHELL basename", map[string]string{"SHELL": "/usr/bin/zsh"}, "zsh"},
		{"unsupported SHELL", map[string]string{"SHELL": "/bin/dash"}, "bash"},
		{"nothing set", map[string]string{}, "bash"},
		{"bad MW_SHELL falls to SHELL", map[string]string{"MW_SHELL": "csh", "SHELL": "/usr/bin/fish"}, "fish"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(helpShell(envOf(tc.env))); got != tc.want {
				t.Errorf("helpShell = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAddonFunctions(t *testing.T) {
	t.Run("lists enabled add-ons under the user's names", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("MW_SHELL", "bash")
		manifestExe(t, "repo", `{"protocol":1,"name":"repo","version":"1","summary":"repos","commands":[`+
			`{"id":"repo","default_name":"repo","summary":"manage repo profiles or jump to one"},`+
			`{"id":"jump","default_name":"rj","summary":"jump to a repo profile"}]}`)
		manifestExe(t, "off", `{"protocol":1,"name":"off","version":"1","commands":[{"id":"x","default_name":"offcmd","summary":"never"}]}`)
		writeConfigYAML(t, "schema: 1\naddons:\n  repo:\n    enabled: true\n    commands:\n      repo: rp\n      jump: go2\n  off:\n    enabled: false\n")
		rows, problems := addonFunctions(os.Getenv)
		if len(problems) != 0 {
			t.Fatalf("problems = %v", problems)
		}
		if len(rows) != 2 || rows[0].Name != "go2" || rows[1].Name != "rp" {
			t.Fatalf("rows = %+v, want go2 then rp", rows)
		}
		if rows[1].Summary != "manage repo profiles or jump to one" || rows[1].Addon != "repo" || rows[1].ID != "repo" {
			t.Errorf("rp row = %+v", rows[1])
		}
	})

	t.Run("a missing executable is a problem and the others still list", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("MW_SHELL", "bash")
		manifestExe(t, "ok", `{"protocol":1,"name":"ok","version":"1","commands":[{"id":"main","default_name":"okcmd","summary":"does ok things"}]}`)
		writeConfigYAML(t, "schema: 1\naddons:\n  ok:\n    enabled: true\n  gone:\n    enabled: true\n")
		rows, problems := addonFunctions(os.Getenv)
		if len(rows) != 1 || rows[0].Name != "okcmd" {
			t.Errorf("rows = %+v, want just okcmd", rows)
		}
		if len(problems) != 1 || !strings.HasPrefix(problems[0], "gone: ") {
			t.Errorf("problems = %v, want one line for gone", problems)
		}
	})

	t.Run("a name dropped in the help shell is not listed", func(t *testing.T) {
		isolateEnv(t)
		manifestExe(t, "repo", `{"protocol":1,"name":"repo","version":"1","commands":[{"id":"repo","default_name":"repo","summary":"s"}]}`)
		// r is a zsh builtin, so init defines no function of that name in zsh.
		writeConfigYAML(t, "schema: 1\naddons:\n  repo:\n    enabled: true\n    commands:\n      repo: r\n")
		t.Setenv("MW_SHELL", "zsh")
		if rows, _ := addonFunctions(os.Getenv); len(rows) != 0 {
			t.Errorf("zsh rows = %+v, want none", rows)
		}
		t.Setenv("MW_SHELL", "bash")
		if rows, _ := addonFunctions(os.Getenv); len(rows) != 1 || rows[0].Name != "r" {
			t.Errorf("bash rows = %+v, want r", rows)
		}
	})

	t.Run("a hostile summary carries no control bytes", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("MW_SHELL", "bash")
		manifestExe(t, "esc", `{"protocol":1,"name":"esc","version":"1","commands":[{"id":"main","default_name":"esccmd","summary":"hi\u001b]0;PWNED\u0007\u001b[31m"}]}`)
		writeConfigYAML(t, "schema: 1\naddons:\n  esc:\n    enabled: true\n")
		rows, problems := addonFunctions(os.Getenv)
		all := strings.Join(problems, "\n")
		for _, r := range rows {
			all += r.Name + r.Summary + r.Addon + r.ID
		}
		if len(rows) != 1 || strings.ContainsAny(all, "\x1b\x07") {
			t.Errorf("rows = %+v problems = %v, want one row with no control byte", rows, problems)
		}
	})

	t.Run("a broken config is a problem line", func(t *testing.T) {
		isolateEnv(t)
		writeConfigYAML(t, "schema: 1\naddons: [not closed\n")
		rows, problems := addonFunctions(os.Getenv)
		if len(rows) != 0 || len(problems) != 1 {
			t.Errorf("rows = %+v problems = %v", rows, problems)
		}
	})

	t.Run("a manifest that fails the handshake is a problem line", func(t *testing.T) {
		isolateEnv(t)
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-bad", "#!/bin/sh\necho not json\n")
		writeConfigYAML(t, "schema: 1\naddons:\n  bad:\n    enabled: true\n")
		rows, problems := addonFunctions(os.Getenv)
		if len(rows) != 0 || len(problems) != 1 || !strings.HasPrefix(problems[0], "bad: ") {
			t.Errorf("rows = %+v problems = %v", rows, problems)
		}
	})
}

func TestRootHelp(t *testing.T) {
	t.Run("two sections under the entry name", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("MW_SHELL", "bash")
		manifestExe(t, "repo", `{"protocol":1,"name":"repo","version":"1","commands":[{"id":"repo","default_name":"repo","summary":"manage repo profiles or jump to one"}]}`)
		writeConfigYAML(t, "schema: 1\ncore:\n  entry_name: ws\naddons:\n  repo:\n    enabled: true\n    commands:\n      repo: rp\n")
		for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
			var out, errb bytes.Buffer
			if rc := Run(args, &out, &errb); rc != 0 {
				t.Fatalf("%v: rc = %d, stderr = %q", args, rc, errb.String())
			}
			got := out.String()
			for _, want := range []string{"ws [command]", "Available Commands:", "addons", "Add-on functions:", "rp", "manage repo profiles or jump to one", "(repo)"} {
				if !strings.Contains(got, want) {
					t.Errorf("%v: help lacks %q:\n%s", args, want, got)
				}
			}
			if errb.Len() != 0 {
				t.Errorf("%v: stderr = %q", args, errb.String())
			}
		}
	})

	t.Run("no add-on enabled", func(t *testing.T) {
		isolateEnv(t)
		var out, errb bytes.Buffer
		if rc := Run([]string{"help"}, &out, &errb); rc != 0 {
			t.Fatalf("rc = %d", rc)
		}
		if !strings.Contains(out.String(), "none enabled; see: my-workspace addons") {
			t.Errorf("help = %s", out.String())
		}
	})

	t.Run("an add-on that cannot load never fails help", func(t *testing.T) {
		isolateEnv(t)
		writeConfigYAML(t, "schema: 1\naddons:\n  gone:\n    enabled: true\n")
		var out, errb bytes.Buffer
		if rc := Run([]string{"help"}, &out, &errb); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb.String())
		}
		if !strings.Contains(out.String(), "gone: cannot be loaded") {
			t.Errorf("help = %s", out.String())
		}
	})

	t.Run("a sub-command keeps cobra's own help", func(t *testing.T) {
		isolateEnv(t)
		var out, errb bytes.Buffer
		if rc := Run([]string{"help", "addons"}, &out, &errb); rc != 0 {
			t.Fatalf("rc = %d", rc)
		}
		if strings.Contains(out.String(), "Add-on functions:") || !strings.Contains(out.String(), "mw addons") {
			t.Errorf("addons help = %s", out.String())
		}
	})

	t.Run("a usage error names the entry", func(t *testing.T) {
		isolateEnv(t)
		writeConfigYAML(t, "schema: 1\ncore:\n  entry_name: ws\n")
		var out, errb bytes.Buffer
		if rc := Run([]string{"nosuch"}, &out, &errb); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if !strings.Contains(errb.String(), "ws [command]") || out.Len() != 0 {
			t.Errorf("stderr = %q stdout = %q", errb.String(), out.String())
		}
		if !strings.HasPrefix(errb.String(), "my-workspace: ") {
			t.Errorf("the error prefix must name the program: %q", errb.String())
		}
	})
}
