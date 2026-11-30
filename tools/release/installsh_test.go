package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	testDefaultSource = "https://github.com/o/r/releases/download/v{version}"
	testLatestSource  = "https://github.com/o/r/releases/latest/download"
)

func stampOrFail(t *testing.T, def, latest string) []byte {
	t.Helper()
	out, err := stampInstallSh(installShTemplate, def, latest)
	if err != nil {
		t.Fatalf("stampInstallSh(%q, %q): %v", def, latest, err)
	}
	return out
}

func TestInstallShStamped(t *testing.T) {
	if !bytes.Contains(installShTemplate, []byte("__MW_DEFAULT_SOURCE__")) ||
		!bytes.Contains(installShTemplate, []byte("__MW_LATEST_SOURCE__")) {
		t.Fatal("template lacks the __MW_ tokens")
	}
	out := stampOrFail(t, testDefaultSource, testLatestSource)
	if bytes.Contains(out, []byte("__MW_")) {
		t.Errorf("stamped output still holds a __MW_ token")
	}
	for _, v := range []string{testDefaultSource, testLatestSource} {
		if !bytes.Contains(out, []byte("'"+v+"'")) {
			t.Errorf("stamped output lacks '%s' in single quotes", v)
		}
	}

	// The subcommand writes the same bytes with mode 0755.
	dst := filepath.Join(t.TempDir(), "install.sh")
	args := []string{"--out", dst, "--default-source", testDefaultSource, "--latest-source", testLatestSource}
	if code := runInstallSh(args); code != 0 {
		t.Fatalf("installsh %q: exit %d", args, code)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, out) {
		t.Error("installsh output differs from stampInstallSh")
	}
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("install.sh mode = %v, want 0755", fi.Mode().Perm())
	}
}

func TestInstallShEmptySources(t *testing.T) {
	out := stampOrFail(t, "", "")
	if bytes.Contains(out, []byte("__MW_")) {
		t.Error("stamped output still holds a __MW_ token")
	}
	if !bytes.Contains(out, []byte("default_source=''")) || !bytes.Contains(out, []byte("latest_source=''")) {
		t.Error("empty sources are not stamped as ''")
	}
	if !bytes.Contains(out, []byte("set MW_INSTALL_SOURCE")) {
		t.Error("the script does not tell an unstamped copy's user to set MW_INSTALL_SOURCE")
	}
}

func TestInstallShRefusesBadSource(t *testing.T) {
	bad := []string{
		"https://example.com/o'r",
		"https://example.com/$(id)",
		"https://example.com/$HOME",
		"https://example.com/`id`",
		"https://example.com/a b",
		"https://example.com/a\tb",
		"https://example.com/a\nb",
		"https://example.com/a\\b",
		`https://example.com/a"b`,
		"ftp://example.com/r",
		"/srv/mirror",
		"example.com/r",
		"https://",
		"https://fake-user:fake-pass-for-tests@example.com/r",
	}
	for _, v := range bad {
		if _, err := stampInstallSh(installShTemplate, v, testLatestSource); err == nil {
			t.Errorf("default source %q accepted", v)
		}
		if _, err := stampInstallSh(installShTemplate, testDefaultSource, v); err == nil {
			t.Errorf("latest source %q accepted", v)
		}
	}
	if code := runInstallSh([]string{"--out", filepath.Join(t.TempDir(), "x"), "--default-source", bad[0]}); code == 0 {
		t.Error("installsh accepted a quote in --default-source")
	}
}

// funcOpenRE and funcEndRE are the only function opener and closer forms the
// shape scanner accepts at the start of a line.
var (
	funcOpenRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*\(\) \{$`)
	funcEndRE  = regexp.MustCompile(`^\}$`)
)

func TestInstallShShape(t *testing.T) {
	for name, body := range map[string][]byte{
		"template": installShTemplate,
		"stamped":  stampOrFail(t, testDefaultSource, testLatestSource),
	} {
		t.Run(name, func(t *testing.T) {
			lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
			if !strings.HasPrefix(lines[0], "#!/bin/sh") {
				t.Errorf("first line %q is not #!/bin/sh", lines[0])
			}
			last := len(lines) - 1
			for last >= 0 && strings.TrimSpace(lines[last]) == "" {
				last--
			}
			if last < 0 || lines[last] != `main "$@"` {
				t.Fatalf(`last non-blank line is not main "$@"`)
			}
			inFunc, funcs := false, 0
			for i, l := range lines[:last] {
				switch {
				case inFunc && funcEndRE.MatchString(l):
					inFunc = false
				case inFunc:
					if funcOpenRE.MatchString(l) {
						t.Errorf("line %d: function opened inside a function: %q", i+1, l)
					}
				case funcOpenRE.MatchString(l):
					inFunc = true
					funcs++
				case strings.TrimSpace(l) == "", strings.HasPrefix(l, "#"), l == "set -eu":
				default:
					t.Errorf("line %d: top-level command outside a function: %q", i+1, l)
				}
			}
			if inFunc {
				t.Error("a function is not closed before the final call")
			}
			if funcs == 0 {
				t.Error("no functions found")
			}
		})
	}
}

func TestInstallShSyntax(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string][]byte{
		"stamped": stampOrFail(t, testDefaultSource, testLatestSource),
		"empty":   stampOrFail(t, "", ""),
	} {
		p := filepath.Join(dir, name+".sh")
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, shell := range []string{"sh", "dash", "bash"} {
			exe, err := exec.LookPath(shell)
			if err != nil {
				if shell == "sh" {
					t.Fatal("no sh on PATH")
				}
				continue
			}
			argv := []string{exe, "-n", p}
			if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
				t.Errorf("%q: %v\n%s", argv, err, out)
			}
		}
	}
}
