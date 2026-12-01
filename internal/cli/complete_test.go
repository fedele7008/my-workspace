//go:build unix

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
)

// completeAddon writes an add-on `probe` whose manifest lists the complete
// feature and whose __complete verb appends its argv and the protocol variables
// to <home>/complete.log, then prints the contents of <home>/answer.json (or
// exits with the code in <home>/exit when that file exists). It returns the log.
func completeAddon(t *testing.T, features string) string {
	t.Helper()
	home := os.Getenv("HOME")
	log := filepath.Join(home, "complete.log")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"probe\",\"version\":\"1\"," + features + "\"commands\":[{\"id\":\"go\",\"default_name\":\"pg\"}]}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"{ printf 'ARGV:'; for a in \"$@\"; do printf ' [%s]' \"$a\"; done; echo; echo \"ID=$MW_COMMAND_ID\"; echo \"NAMES=$MW_COMMAND_NAMES\"; echo \"KC=${KUBECONFIG-unset} KR=${KUBERC-unset}\"; echo \"CLUSTER=${MW_KUBE_CLUSTER-unset}\"; } >> '" + log + "'\n" +
		"[ -f '" + home + "/exit' ] && exit \"$(cat '" + home + "/exit')\"\n" +
		"cat '" + home + "/answer.json'\n"
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-probe", body)
	return log
}

func completeAnswer(t *testing.T, json string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "answer.json"), []byte(json), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runComplete(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	completeFn(args, os.Getenv, &out)
	return out.String()
}

const enabledProbe = "schema: 1\naddons:\n  probe:\n    enabled: true\n"

// TestCompleteFn (FB-03, D-07, D-09, D-10, T-03.2-24, T-03.2-27): the hidden
// __complete-fn prints cobra-style lines for the shell stub, only for an enabled
// add-on that declares the feature, and `:1` and nothing else on any failure.
func TestCompleteFn(t *testing.T) {
	t.Run("candidates are filtered by the current word and rendered", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("MW_SHELL", "bash")
		t.Setenv("PATH", "/usr/bin:/bin")
		writeConfigYAML(t, enabledProbe)
		log := completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[{"value":"p72","description":"prod 7.2"},{"value":"notes"},{"value":"p73"}]}`)

		got := runComplete(t, "probe", "go", "--", "p7")
		if want := "p72\tprod 7.2\np73\n:4\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
		logged, _ := os.ReadFile(log)
		for _, want := range []string{"ARGV: [__complete] [go] [--] [p7]\n", "ID=go\n", `NAMES={"go":"pg"}` + "\n"} {
			if !strings.Contains(string(logged), want) {
				t.Errorf("the add-on saw %q, want a line %q", logged, want)
			}
		}
	})

	t.Run("the terminal's KUBECONFIG and KUBERC reach the add-on", func(t *testing.T) {
		// kubectl's own completion, relayed by the kube add-on, must ask the
		// cluster this terminal uses, not the one ~/.kube/config points at.
		isolateEnv(t)
		t.Setenv("PATH", "/usr/bin:/bin")
		t.Setenv("KUBECONFIG", "/tmp/kc/dev.yaml")
		t.Setenv("KUBERC", "/tmp/kc/kuberc")
		// B-WR-06: the terminal's cluster name, so the relay can add the
		// context the cluster is pinned to.
		t.Setenv("MW_KUBE_CLUSTER", "stage")
		writeConfigYAML(t, enabledProbe)
		log := completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[]}`)
		runComplete(t, "probe", "go", "--", "")
		logged, _ := os.ReadFile(log)
		for _, want := range []string{"KC=/tmp/kc/dev.yaml KR=/tmp/kc/kuberc\n", "CLUSTER=stage\n"} {
			if !strings.Contains(string(logged), want) {
				t.Errorf("the add-on saw %q, want a line %q", logged, want)
			}
		}
	})

	t.Run("unset KUBECONFIG and KUBERC stay unset", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("PATH", "/usr/bin:/bin")
		t.Setenv("KUBECONFIG", "")
		t.Setenv("KUBERC", "")
		t.Setenv("MW_KUBE_CLUSTER", "")
		writeConfigYAML(t, enabledProbe)
		log := completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[]}`)
		runComplete(t, "probe", "go", "--", "")
		logged, _ := os.ReadFile(log)
		for _, want := range []string{"KC=unset KR=unset\n", "CLUSTER=unset\n"} {
			if !strings.Contains(string(logged), want) {
				t.Errorf("the add-on saw %q, want a line %q", logged, want)
			}
		}
	})

	t.Run("no_space adds 2 to the directive", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("PATH", "/usr/bin:/bin")
		writeConfigYAML(t, enabledProbe)
		completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[{"value":"p72/"}],"no_space":true}`)
		if got, want := runComplete(t, "probe", "go", "--", "p7"), "p72/\n:6\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
	})

	t.Run("nothing matching is just the directive", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("PATH", "/usr/bin:/bin")
		writeConfigYAML(t, enabledProbe)
		completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[{"value":"notes"}]}`)
		if got, want := runComplete(t, "probe", "go", "--", "zz"), ":4\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
	})

	t.Run("a new word completes every candidate", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("PATH", "/usr/bin:/bin")
		writeConfigYAML(t, enabledProbe)
		completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[{"value":"a"},{"value":"b"}]}`)
		if got, want := runComplete(t, "probe", "go", "--", ""), "a\nb\n:4\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
		if got, want := runComplete(t, "probe", "go", "--"), "a\nb\n:4\n"; got != want {
			t.Fatalf("no words: output = %q, want %q", got, want)
		}
	})

	failures := []struct {
		name  string
		setup func(t *testing.T)
		args  []string
	}{
		{"disabled add-on", func(t *testing.T) {
			writeConfigYAML(t, "schema: 1\naddons:\n  probe:\n    enabled: false\n")
			completeAddon(t, `"features":["complete"],`)
		}, nil},
		{"add-on not in the config", func(t *testing.T) {
			writeConfigYAML(t, "schema: 1\n")
			completeAddon(t, `"features":["complete"],`)
		}, nil},
		{"missing executable", func(t *testing.T) {
			writeConfigYAML(t, enabledProbe)
		}, nil},
		{"manifest without the complete feature", func(t *testing.T) {
			writeConfigYAML(t, enabledProbe)
			completeAddon(t, `"features":["help"],`)
		}, nil},
		{"manifest without features", func(t *testing.T) {
			writeConfigYAML(t, enabledProbe)
			completeAddon(t, ``)
		}, nil},
		{"broken config and no snapshot", func(t *testing.T) {
			writeConfigYAML(t, "schema: 1\naddons: [broken\n")
			completeAddon(t, `"features":["complete"],`)
		}, nil},
		{"the add-on exits 1", func(t *testing.T) {
			writeConfigYAML(t, enabledProbe)
			completeAddon(t, `"features":["complete"],`)
			if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "exit"), []byte("1"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"the add-on answers garbage", func(t *testing.T) {
			writeConfigYAML(t, enabledProbe)
			completeAddon(t, `"features":["complete"],`)
			completeAnswer(t, "Completion ended with directive: ShellCompDirectiveError\n")
		}, nil},
		{"no separator", func(t *testing.T) {
			writeConfigYAML(t, enabledProbe)
			completeAddon(t, `"features":["complete"],`)
			completeAnswer(t, `{"candidates":[{"value":"a"}]}`)
		}, []string{"probe", "go", "a"}},
		{"too few arguments", func(t *testing.T) {}, []string{"probe"}},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			isolateEnv(t)
			t.Setenv("PATH", "/usr/bin:/bin")
			tc.setup(t)
			args := tc.args
			if args == nil {
				args = []string{"probe", "go", "--", "p"}
			}
			got := runComplete(t, args...)
			if got != ":1\n" {
				t.Fatalf("output = %q, want exactly \":1\\n\"", got)
			}
			if strings.Contains(got, "Completion ended") {
				t.Errorf("output holds cobra's trailer: %q", got)
			}
		})
	}

	t.Run("a broken config completes from the last good snapshot", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("MW_SHELL", "bash")
		t.Setenv("PATH", "/usr/bin:/bin")
		writeConfigYAML(t, enabledProbe)
		completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[{"value":"p72"}]}`)
		script := initgen.Generate(initgen.Options{Shell: dialect.Bash, CorePath: "/bin/true", Getenv: os.Getenv})
		if !strings.Contains(string(script), "__mw_c_pg") {
			t.Fatalf("setup: init did not define the probe function:\n%s", script)
		}
		writeConfigYAML(t, "schema: 1\naddons: [broken\n")
		if got, want := runComplete(t, "probe", "go", "--", "p"), "p72\n:4\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
	})

	t.Run("the typed words reach the add-on dequoted and nothing is evaluated", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("PATH", "/usr/bin:/bin")
		writeConfigYAML(t, enabledProbe)
		log := completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[]}`)
		work := t.TempDir()
		t.Chdir(work)

		runComplete(t, "probe", "go", "--", `p72/a\ b/`, `'it'\''s'`, `"$(touch x)"`, `"a\"b"`)
		logged, _ := os.ReadFile(log)
		want := "ARGV: [__complete] [go] [--] [p72/a b/] [it's] [$(touch x)] [a\"b]\n"
		if !strings.Contains(string(logged), want) {
			t.Fatalf("the add-on saw:\n%swant a line %q", logged, want)
		}
		if _, err := os.Stat(filepath.Join(work, "x")); err == nil {
			t.Fatal("completion ran a command substitution: the file x exists")
		}
	})

	t.Run("through the command tree: hidden, silent, never an error", func(t *testing.T) {
		isolateEnv(t)
		t.Setenv("PATH", "/usr/bin:/bin")
		t.Setenv("MW_SHELL", "bash")
		writeConfigYAML(t, enabledProbe)
		completeAddon(t, `"features":["complete"],`)
		completeAnswer(t, `{"candidates":[{"value":"--flag"},{"value":"p72"}]}`)

		for _, args := range [][]string{
			{"__complete-fn", "probe", "go", "--", "p"},
			{"__complete-fn", "probe", "go", "--", "--"}, // a word that looks like a flag is a word
			{"__complete-fn", "probe", "go", "--", "-h"},
			{"__complete-fn", "probe", "go", "--help"}, // no separator: still just ":1"
			{"__complete-fn"},
			{"__complete-fn", "nosuch", "go", "--", "x"},
		} {
			var out, errb bytes.Buffer
			rc := Run(args, &out, &errb)
			if rc != 0 || errb.Len() != 0 {
				t.Errorf("%v: rc = %d, stderr = %q, want 0 and nothing on stderr", args, rc, errb.String())
			}
			lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
			if last := lines[len(lines)-1]; !strings.HasPrefix(last, ":") {
				t.Errorf("%v: last line = %q, want the directive", args, last)
			}
		}
		var out, errb bytes.Buffer
		Run([]string{"__complete-fn", "probe", "go", "--", "--"}, &out, &errb)
		if want := "--flag\n:4\n"; out.String() != want {
			t.Errorf("a `--` word: output = %q, want %q", out.String(), want)
		}
	})

	t.Run("the command is hidden from help", func(t *testing.T) {
		isolateEnv(t)
		var out, errb bytes.Buffer
		Run([]string{"--help"}, &out, &errb)
		if strings.Contains(out.String()+errb.String(), "__complete-fn") {
			t.Errorf("help lists the hidden command:\n%s", out.String())
		}
	})
}

// TestDequote (T-03.2-27): dequote is a pure parser of the shell's own quoting. It
// never evaluates a variable, a command substitution, a glob or a tilde.
func TestDequote(t *testing.T) {
	cases := []struct {
		sh   dialect.Shell
		in   string
		want string
	}{
		{dialect.Bash, ``, ``},
		{dialect.Bash, `plain`, `plain`},
		{dialect.Bash, `p72/a\ b/`, `p72/a b/`},
		{dialect.Bash, `a\\b`, `a\b`},
		{dialect.Bash, `a\`, `a`},
		{dialect.Bash, `'it''s'`, `its`},
		{dialect.Bash, `'it'\''s'`, `it's`},
		{dialect.Bash, `'a b'c`, `a bc`},
		{dialect.Bash, `'$(touch x)'`, `$(touch x)`},
		{dialect.Bash, `'a\b'`, `a\b`},
		{dialect.Bash, `"$(touch x)"`, `$(touch x)`},
		{dialect.Bash, "\"`touch x`\"", "`touch x`"},
		{dialect.Bash, `"$HOME"`, `$HOME`},
		{dialect.Bash, `$HOME`, `$HOME`},
		{dialect.Bash, `~/x`, `~/x`},
		{dialect.Bash, `*.go`, `*.go`},
		{dialect.Bash, `"a\"b"`, `a"b`},
		{dialect.Bash, `"a\$b"`, `a$b`},
		{dialect.Bash, `"a\nb"`, `a\nb`},
		{dialect.Bash, `"a\\b"`, `a\b`},
		{dialect.Bash, `'unterminated`, `unterminated`},
		{dialect.Bash, `"unterminated`, `unterminated`},
		{dialect.Bash, `é\ ü`, `é ü`},
		{dialect.Zsh, `p72/a\ b/`, `p72/a b/`},
		{dialect.Zsh, `"$(touch x)"`, `$(touch x)`},
		{dialect.Fish, `p72/a\ b/`, `p72/a b/`},
		{dialect.Fish, `'it\'s'`, `it's`},
		{dialect.Fish, `'a\\b'`, `a\b`},
		{dialect.Fish, `'a\nb'`, `a\nb`},
		{dialect.Fish, `"$(touch x)"`, `$(touch x)`},
		{dialect.Fish, `"a\$b"`, `a$b`},
		{dialect.Fish, "\"a\\`b\"", "a\\`b"},
		{dialect.Fish, `(touch x)`, `(touch x)`},
	}
	for _, tc := range cases {
		if got := dequote(tc.sh, tc.in); got != tc.want {
			t.Errorf("dequote(%s, %q) = %q, want %q", tc.sh, tc.in, got, tc.want)
		}
	}
}
