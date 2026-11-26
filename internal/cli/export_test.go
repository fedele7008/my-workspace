package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

// isolate points every directory the core reads at a fresh temp home and clears
// the variables that could steer it.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{"MW_CONFIG_DIR", "MW_STATE_DIR", "MW_CACHE_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"} {
		t.Setenv(k, "")
	}
	t.Setenv("MW_ADDON_DIR", filepath.Join(home, "addons"))
	return home
}

// TestBundlePasswordFromEnv (D-10 environment part): the password is taken from
// MW_BUNDLE_PASSWORD and the variable is gone from the process environment right
// after it is read.
func TestBundlePasswordFromEnv(t *testing.T) {
	t.Setenv("MW_BUNDLE_PASSWORD", "correct-horse-battery")
	pw, err := bundlePassword(&bytes.Buffer{}, true)
	if err != nil || pw != "correct-horse-battery" {
		t.Fatalf("bundlePassword = %q, %v", pw, err)
	}
	if v, ok := os.LookupEnv("MW_BUNDLE_PASSWORD"); ok {
		t.Errorf("MW_BUNDLE_PASSWORD is still set to %q after it was read", v)
	}
}

// TestBundlePasswordMissing: unset or empty is never a password; the refusal is
// exit 75 with the documented message.
func TestBundlePasswordMissing(t *testing.T) {
	for name, set := range map[string]bool{"unset": false, "empty": true} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MW_BUNDLE_PASSWORD", "")
			if !set {
				os.Unsetenv("MW_BUNDLE_PASSWORD")
			}
			pw, err := bundlePassword(&bytes.Buffer{}, false)
			var xe *exitError
			if pw != "" || !errors.As(err, &xe) || xe.code != 75 {
				t.Fatalf("bundlePassword = %q, %v; want exit 75", pw, err)
			}
			if want := "no bundle password: set MW_BUNDLE_PASSWORD, or run on a terminal"; xe.msg != want {
				t.Errorf("message = %q, want %q", xe.msg, want)
			}
		})
	}
}

// TestExportCommandRefusals runs the command through Run: without a password it
// exits 75 and writes no file; without a config.yaml it exits 1 naming the file.
func TestExportCommandRefusals(t *testing.T) {
	home := isolate(t)
	out := filepath.Join(home, "out.mwbundle")

	t.Setenv("MW_BUNDLE_PASSWORD", "")
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"export", out}, &stdout, &stderr); rc != 75 {
		t.Errorf("no password: rc = %d, want 75\n%s", rc, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no bundle password") || stdout.Len() != 0 {
		t.Errorf("no password: stdout %q stderr %q", stdout.String(), stderr.String())
	}

	t.Setenv("MW_BUNDLE_PASSWORD", "correct-horse-battery")
	stdout.Reset()
	stderr.Reset()
	if rc := Run([]string{"export", out}, &stdout, &stderr); rc != 1 {
		t.Errorf("no config.yaml: rc = %d, want 1\n%s", rc, stderr.String())
	}
	if !strings.Contains(stderr.String(), "config.yaml") || stdout.Len() != 0 {
		t.Errorf("no config.yaml: stdout %q stderr %q", stdout.String(), stderr.String())
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("a bundle was written without a config.yaml")
	}

	t.Setenv("MW_BUNDLE_PASSWORD", "correct-horse-battery")
	stdout.Reset()
	stderr.Reset()
	if rc := Run([]string{"export", "a", "b"}, &stdout, &stderr); rc != 2 {
		t.Errorf("two files: rc = %d, want 2 (usage)", rc)
	}
}

// TestExportFlags: each --with-rbt-* flag adds its protocol extra and nothing
// else does; the help names --with-rbt-tokens and says where the token goes.
func TestExportFlags(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want []string
	}{
		"no flag":          {nil, nil},
		"cookies":          {[]string{"--with-rbt-cookies"}, []string{protocol.ExportExtraRbtCookies}},
		"tokens":           {[]string{"--with-rbt-tokens"}, []string{protocol.ExportExtraRbtTokens}},
		"tokens and more":  {[]string{"--with-rbt-tokens", "--with-rbt-cookies", "--force"}, []string{protocol.ExportExtraRbtCookies, protocol.ExportExtraRbtTokens}},
		"other flags only": {[]string{"--force", "--with-binaries"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := newExportCmd()
			if err := cmd.ParseFlags(tc.args); err != nil {
				t.Fatalf("parse %q: %v", tc.args, err)
			}
			if got := exportExtras(cmd); !slices.Equal(got, tc.want) {
				t.Errorf("extras for %q = %q, want %q", tc.args, got, tc.want)
			}
		})
	}

	cmd := newExportCmd()
	if !strings.Contains(cmd.Use, "--with-rbt-tokens") {
		t.Errorf("usage %q does not name --with-rbt-tokens", cmd.Use)
	}
	if !strings.Contains(cmd.Long, "--with-rbt-tokens") || !strings.Contains(cmd.Long, "api_token") {
		t.Errorf("help does not explain --with-rbt-tokens:\n%s", cmd.Long)
	}
	f := cmd.Flags().Lookup("with-rbt-tokens")
	if f == nil || !strings.Contains(f.Usage, "encrypted bundle") {
		t.Fatalf("flag --with-rbt-tokens = %+v, want one saying the token travels inside the encrypted bundle", f)
	}
}
