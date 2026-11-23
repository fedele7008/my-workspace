package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loggedAddonScript answers __manifest for name and appends one line to log on
// every invocation, so an empty log proves the add-on never ran.
func loggedAddonScript(name, log string) string {
	return "#!/bin/sh\necho \"$@\" >> '" + log + "'\n" +
		"if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"" + name + "\",\"version\":\"2.5\",\"commands\":[{\"id\":\"main\",\"default_name\":\"" + name + "-cmd\"}]}'\n" +
		"fi\n"
}

func writeExe(t *testing.T, dir, file, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, file)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAddonsListing(t *testing.T) {
	isolateEnv(t)
	home := os.Getenv("HOME")
	addons, pathDir, cwd := os.Getenv("MW_ADDON_DIR"), filepath.Join(home, "pathbin"), filepath.Join(home, "cwd")
	logs := filepath.Join(home, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	logOf := func(name string) string { return filepath.Join(logs, name) }

	writeExe(t, addons, "my-workspace-on", loggedAddonScript("on", logOf("on")))
	writeExe(t, addons, "my-workspace-off", loggedAddonScript("off", logOf("off")))
	writeExe(t, addons, "my-workspace-stray", loggedAddonScript("stray", logOf("stray")))
	writeExe(t, pathDir, "my-workspace-pathy", loggedAddonScript("pathy", logOf("pathy")))
	writeExe(t, cwd, "my-workspace-dotty", loggedAddonScript("dotty", logOf("dotty")))
	t.Chdir(cwd)
	t.Setenv("PATH", strings.Join([]string{".", "", pathDir, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	cfgDir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgFile := filepath.Join(cfgDir, "config.yaml")
	cfg := "schema: 1\naddons:\n  on:\n    enabled: true\n  off:\n    enabled: false\n  gone:\n    enabled: true\n"
	if err := os.WriteFile(cfgFile, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(cfgFile)

	var out, errb bytes.Buffer
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb.String())
	}
	got := out.String()

	row := func(name string) string {
		for _, line := range strings.Split(got, "\n") {
			if f := strings.Fields(line); len(f) > 0 && f[0] == name {
				return line
			}
		}
		t.Fatalf("no row for %s in:\n%s", name, got)
		return ""
	}
	for _, tc := range []struct{ name, state, status string }{
		{"on", "enabled", "ok 2.5 (protocol 1)"},
		{"off", "disabled", "-"},
		{"stray", "not configured", "-"},
		{"pathy", "not configured", "-"},
		{"gone", "enabled", "executable not found"},
	} {
		line := row(tc.name)
		if !strings.Contains(line, tc.state) || !strings.HasSuffix(strings.TrimSpace(line), tc.status) {
			t.Errorf("row for %s = %q, want state %q and status %q", tc.name, line, tc.state, tc.status)
		}
	}
	if !strings.Contains(row("on"), filepath.Join(addons, "my-workspace-on")) {
		t.Errorf("row for on does not show its resolved path: %q", row("on"))
	}
	if !strings.Contains(row("gone"), "not found") {
		t.Errorf("row for gone does not say not found: %q", row("gone"))
	}
	if strings.Contains(got, "dotty") {
		t.Errorf("an add-on reachable only through a relative PATH element was listed:\n%s", got)
	}
	for _, name := range []string{"off", "stray", "pathy"} {
		if !strings.Contains(got, "enable with: my-workspace addons enable "+name+"\n") {
			t.Errorf("no enable hint for %s in:\n%s", name, got)
		}
	}
	for _, name := range []string{"on", "gone"} {
		if strings.Contains(got, "enable with: my-workspace addons enable "+name+"\n") {
			t.Errorf("enabled add-on %s got an enable hint:\n%s", name, got)
		}
	}

	// Only the enabled add-on ever ran, and only for its manifest.
	if b, err := os.ReadFile(logOf("on")); err != nil || string(b) != "__manifest\n" {
		t.Errorf("enabled add-on invocations = %q (err %v), want one __manifest call", b, err)
	}
	for _, name := range []string{"off", "stray", "pathy", "dotty"} {
		if _, err := os.Stat(logOf(name)); err == nil {
			t.Errorf("add-on %s was executed", name)
		}
	}

	// A second listing is answered from the manifest cache.
	out.Reset()
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("second rc = %d", rc)
	}
	if b, _ := os.ReadFile(logOf("on")); string(b) != "__manifest\n" {
		t.Errorf("a cached listing executed the add-on again: %q", b)
	}

	if after, _ := os.ReadFile(cfgFile); !bytes.Equal(before, after) {
		t.Errorf("addons rewrote config.yaml")
	}
}

func TestAddonsEmpty(t *testing.T) {
	isolateEnv(t)
	t.Setenv("PATH", "/usr/bin:/bin")
	var out, errb bytes.Buffer
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb.String())
	}
	if !strings.Contains(out.String(), "no add-ons configured or discovered") || !strings.Contains(out.String(), "enable with: my-workspace addons enable <name>") {
		t.Errorf("output = %q", out.String())
	}
}

func TestAddonsRejectsArguments(t *testing.T) {
	isolateEnv(t)
	var out, errb bytes.Buffer
	if rc := Run([]string{"addons", "extra"}, &out, &errb); rc != 2 {
		t.Fatalf("rc = %d, want 2", rc)
	}
}

// IN-01: text an add-on supplies (its version in the manifest) reaches the
// terminal through `addons`; escape sequences in it must not.
func TestAddonsListingHasNoControlBytes(t *testing.T) {
	isolateEnv(t)
	addons := os.Getenv("MW_ADDON_DIR")
	body := "#!/bin/sh\nif [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"esc\",\"version\":\"2.5\\u001b]0;PWNED\\u0007\\u001b[31m\",\"commands\":[{\"id\":\"main\",\"default_name\":\"esc-cmd\"}]}'\nfi\n"
	writeExe(t, addons, "my-workspace-esc", body)
	cfgDir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("schema: 1\naddons:\n  esc:\n    enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb.String())
	}
	if !strings.Contains(out.String(), "ok 2.5") {
		t.Fatalf("the listing lost the version:\n%q", out.String())
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Errorf("the listing carries a raw control byte: %q", out.String())
	}
}

// D-04: the listing shows the names the user types: the override when one is
// set, the manifest default otherwise, "-" for anything not enabled.
func TestListAddonsFunctionsColumn(t *testing.T) {
	isolateEnv(t)
	t.Setenv("MW_SHELL", "bash")
	manifestExe(t, "repo", `{"protocol":1,"name":"repo","version":"1","commands":[`+
		`{"id":"repo","default_name":"repo","summary":"a"},{"id":"jump","default_name":"rj","summary":"b"}]}`)
	manifestExe(t, "off", `{"protocol":1,"name":"off","version":"1","commands":[{"id":"x","default_name":"offcmd"}]}`)
	manifestExe(t, "stray", `{"protocol":1,"name":"stray","version":"1","commands":[{"id":"x","default_name":"straycmd"}]}`)
	writeConfigYAML(t, "schema: 1\naddons:\n  repo:\n    enabled: true\n    commands:\n      repo: rp\n      jump: go2\n  off:\n    enabled: false\n")

	var out, errb bytes.Buffer
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb.String())
	}
	lines := strings.Split(out.String(), "\n")
	if h := strings.Fields(lines[0]); len(h) < 5 || h[0] != "NAME" || h[1] != "STATE" || h[2] != "FUNCTIONS" || h[3] != "PATH" {
		t.Fatalf("header = %q, want NAME STATE FUNCTIONS PATH STATUS", lines[0])
	}
	row := func(name string) string {
		for _, l := range lines {
			if f := strings.Fields(l); len(f) > 0 && f[0] == name {
				return l
			}
		}
		t.Fatalf("no row for %s in:\n%s", name, out.String())
		return ""
	}
	if r := row("repo"); !strings.Contains(r, "rp, go2") {
		t.Errorf("repo row = %q, want the functions rp, go2", r)
	}
	for _, name := range []string{"off", "stray"} {
		if strings.Contains(row(name), "offcmd") || strings.Contains(row(name), "straycmd") {
			t.Errorf("%s row lists functions of an add-on that is not enabled: %q", name, row(name))
		}
	}
}

// IN-01: a function name or summary the add-on supplies never reaches the
// terminal with a control byte, even through the FUNCTIONS column.
func TestListAddonsFunctionsNoControlBytes(t *testing.T) {
	isolateEnv(t)
	t.Setenv("MW_SHELL", "bash")
	manifestExe(t, "esc", `{"protocol":1,"name":"esc","version":"1","commands":[{"id":"main","default_name":"esccmd","summary":"x\u001b[31m"}]}`)
	writeConfigYAML(t, "schema: 1\naddons:\n  esc:\n    enabled: true\n")
	var out, errb bytes.Buffer
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("rc = %d", rc)
	}
	if !strings.Contains(out.String(), "esccmd") || strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Errorf("listing = %q", out.String())
	}
}
