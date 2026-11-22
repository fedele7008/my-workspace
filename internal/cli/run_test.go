package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
)

// mwVars parses `env` output into the MW_* variables it holds.
func mwVars(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && strings.HasPrefix(k, "MW_") {
			out[k] = v
		}
	}
	return out
}

// TestRunAndHandshakeShareProtocolEnv: the handshake (via `addons`) and `run`
// hand an add-on the same MW_* contract: MW_ADDON_DIR and MW_CORE_VERSION
// included, with the same values (WR-04). `run` adds only MW_COMMAND_ID and
// MW_DIRECTIVES.
func TestRunAndHandshakeShareProtocolEnv(t *testing.T) {
	isolateEnv(t)
	home := os.Getenv("HOME")
	addons := os.Getenv("MW_ADDON_DIR")
	logDir := filepath.Join(home, "envlogs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\n/usr/bin/env > '" + logDir + "/'\"$1\".env\n" +
		"if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"probe\",\"version\":\"1\",\"commands\":[{\"id\":\"go\",\"default_name\":\"probe-go\"}]}'\n" +
		"fi\n"
	writeExe(t, addons, "my-workspace-probe", body)
	cfgDir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("schema: 1\naddons:\n  probe:\n    enabled: true\n    settings: {label: hi, n: 2}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MW_SHELL", "bash")
	t.Setenv("PATH", "/usr/bin:/bin")
	oldVersion := Version
	Version = "v9.9.9-test"
	t.Cleanup(func() { Version = oldVersion })

	var out, errb bytes.Buffer
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("addons rc = %d, stderr = %q", rc, errb.String())
	}
	if rc := Run([]string{"run", "probe", "go", "--"}, &out, &errb); rc != 0 {
		t.Fatalf("run rc = %d, stderr = %q", rc, errb.String())
	}
	hs := mwVars(t, filepath.Join(logDir, "__manifest.env"))
	run := mwVars(t, filepath.Join(logDir, "run.env"))

	for _, k := range []string{"MW_ADDON_DIR", "MW_CORE_VERSION", "MW_PROTOCOL", "MW_CORE", "MW_ADDON", "MW_SHELL", "MW_CONFIG_DIR", "MW_STATE_DIR", "MW_CACHE_DIR", "MW_ADDON_CONFIG", "MW_ADDON_SETTINGS"} {
		if hs[k] == "" {
			t.Errorf("handshake lacks %s", k)
		}
		if run[k] == "" {
			t.Errorf("run lacks %s", k)
		}
		if hs[k] != run[k] {
			t.Errorf("%s differs: handshake %q, run %q", k, hs[k], run[k])
		}
	}
	if run["MW_CORE_VERSION"] != "v9.9.9-test" {
		t.Errorf("MW_CORE_VERSION = %q, want v9.9.9-test", run["MW_CORE_VERSION"])
	}
	if want := `{"label":"hi","n":2}`; run["MW_ADDON_SETTINGS"] != want {
		t.Errorf("MW_ADDON_SETTINGS = %q, want %q", run["MW_ADDON_SETTINGS"], want)
	}
	if run["MW_ADDON_DIR"] != addons {
		t.Errorf("MW_ADDON_DIR = %q, want %q", run["MW_ADDON_DIR"], addons)
	}
	var extra []string
	for k := range run {
		if _, ok := hs[k]; !ok {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	if strings.Join(extra, ",") != "MW_COMMAND_ID,MW_DIRECTIVES" {
		t.Errorf("run-only variables = %v, want MW_COMMAND_ID and MW_DIRECTIVES", extra)
	}
}

// TestCatchSignalsKeepsInheritedIgnore: a signal the run was started with
// ignored is left out of the caught set, so its ignore reaches the add-on.
func TestCatchSignalsKeepsInheritedIgnore(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ignored func(os.Signal) bool
		want    []os.Signal
	}{
		{"none ignored", func(os.Signal) bool { return false },
			[]os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}},
		{"hup ignored", func(s os.Signal) bool { return s == syscall.SIGHUP },
			[]os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM}},
		{"int ignored", func(s os.Signal) bool { return s == syscall.SIGINT },
			[]os.Signal{syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := catchSignals(tc.ignored)
			if len(got) != len(tc.want) {
				t.Fatalf("catchSignals = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("catchSignals = %v, want %v", got, tc.want)
				}
			}
		})
	}
}
