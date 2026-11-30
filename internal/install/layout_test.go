package install

import (
	"strings"
	"testing"

	"my-workspace/internal/dialect"
)

// envMap is a getenv over a fixed map.
func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// TestResolveLayout (D-06): the default prefix is $HOME/.local; a given prefix
// must be absolute and not /; the core goes to <prefix>/bin/my-workspace and
// add-ons to <prefix>/lib/my-workspace/addons unless MW_ADDON_DIR is set.
func TestResolveLayout(t *testing.T) {
	home := "/home/u"
	cases := []struct {
		name, prefix string
		env          map[string]string
		want         Layout
	}{
		{"default", "", nil, Layout{
			Prefix:   "/home/u/.local",
			BinDir:   "/home/u/.local/bin",
			CorePath: "/home/u/.local/bin/my-workspace",
			AddonDir: "/home/u/.local/lib/my-workspace/addons",
		}},
		{"usr-local", "/usr/local", nil, Layout{
			Prefix:   "/usr/local",
			BinDir:   "/usr/local/bin",
			CorePath: "/usr/local/bin/my-workspace",
			AddonDir: "/usr/local/lib/my-workspace/addons",
		}},
		{"cleaned", "/usr/local/", nil, Layout{
			Prefix:   "/usr/local",
			BinDir:   "/usr/local/bin",
			CorePath: "/usr/local/bin/my-workspace",
			AddonDir: "/usr/local/lib/my-workspace/addons",
		}},
		{"addon-dir-env", "/usr/local", map[string]string{"MW_ADDON_DIR": "/x"}, Layout{
			Prefix:   "/usr/local",
			BinDir:   "/usr/local/bin",
			CorePath: "/usr/local/bin/my-workspace",
			AddonDir: "/x",
		}},
		{"addon-dir-env-default", "", map[string]string{"MW_ADDON_DIR": "/x/"}, Layout{
			Prefix:   "/home/u/.local",
			BinDir:   "/home/u/.local/bin",
			CorePath: "/home/u/.local/bin/my-workspace",
			AddonDir: "/x",
		}},
		{"relative-addon-dir-ignored", "/opt/mw", map[string]string{"MW_ADDON_DIR": "rel"}, Layout{
			Prefix:   "/opt/mw",
			BinDir:   "/opt/mw/bin",
			CorePath: "/opt/mw/bin/my-workspace",
			AddonDir: "/opt/mw/lib/my-workspace/addons",
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]string{"HOME": home}
			for k, v := range c.env {
				env[k] = v
			}
			got, err := ResolveLayout(c.prefix, envMap(env))
			if err != nil {
				t.Fatalf("ResolveLayout(%q): %v", c.prefix, err)
			}
			if got != c.want {
				t.Errorf("ResolveLayout(%q) = %+v, want %+v", c.prefix, got, c.want)
			}
		})
	}

	for _, bad := range []string{"rel/dir", ".", "/", "//", "/opt/a\x00b", "/opt/a:b"} {
		_, err := ResolveLayout(bad, envMap(map[string]string{"HOME": home}))
		if err == nil {
			t.Errorf("ResolveLayout(%q) = nil error, want a refusal", bad)
			continue
		}
		if !strings.Contains(err.Error(), "--prefix") {
			t.Errorf("ResolveLayout(%q) error %q does not name --prefix", bad, err)
		}
	}

	if _, err := ResolveLayout("", envMap(nil)); err == nil {
		t.Error("ResolveLayout with no HOME = nil error, want one")
	}

	// DefaultLayout is ResolveLayout("").
	env := envMap(map[string]string{"HOME": home})
	d, err := DefaultLayout(env)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := ResolveLayout("", env)
	if d != r {
		t.Errorf("DefaultLayout = %+v, ResolveLayout(\"\") = %+v", d, r)
	}
}

// TestOnPath: only an exact absolute PATH entry (after cleaning) counts.
func TestOnPath(t *testing.T) {
	cases := []struct {
		dir, path string
		want      bool
	}{
		{"/home/u/.local/bin", "/usr/bin:/home/u/.local/bin", true},
		{"/home/u/.local/bin", "/usr/bin:/home/u/.local/bin/", true},
		{"/home/u/.local/bin/", "/home/u/.local//bin:/bin", true},
		{"/home/u/.local/bin", "/usr/bin:/home/u/.local", false},
		{"/home/u/.local/bin", "/usr/bin:/home/u/.local/bin2", false},
		{"/home/u/.local/bin", "", false},
		{"/home/u/.local/bin", "::", false},
		{"/home/u/.local/bin", ".local/bin:bin", false},
		{"bin", "bin:/bin", false},
		{"", "/bin::", false},
	}
	for _, c := range cases {
		if got := OnPath(c.dir, c.path); got != c.want {
			t.Errorf("OnPath(%q, %q) = %v, want %v", c.dir, c.path, got, c.want)
		}
	}
}

// TestPathLine: the line a user adds to put the bin dir on PATH. A dir under
// HOME is written with $HOME; any other dir is quoted with the shell's rules.
// fish uses the plain set -gx form (the fish 3.1 floor has no fish_add_path).
func TestPathLine(t *testing.T) {
	home := "/home/u"
	cases := []struct {
		sh   dialect.Shell
		dir  string
		want string
	}{
		{dialect.Bash, "/home/u/.local/bin", `export PATH="$HOME/.local/bin:$PATH"`},
		{dialect.Zsh, "/home/u/.local/bin", `export PATH="$HOME/.local/bin:$PATH"`},
		{dialect.Fish, "/home/u/.local/bin", `set -gx PATH $HOME/.local/bin $PATH`},
		{dialect.Bash, "/usr/local/bin", `export PATH='/usr/local/bin':"$PATH"`},
		{dialect.Zsh, "/opt/it's/bin", `export PATH='/opt/it'\''s/bin':"$PATH"`},
		{dialect.Fish, "/usr/local/bin", `set -gx PATH '/usr/local/bin' $PATH`},
		{dialect.Fish, "/opt/it's/bin", `set -gx PATH '/opt/it\'s/bin' $PATH`},
		// A sibling of HOME that shares its prefix is not under HOME.
		{dialect.Bash, "/home/u2/bin", `export PATH='/home/u2/bin':"$PATH"`},
		// A HOME-relative part with shell-special characters is quoted whole.
		{dialect.Bash, "/home/u/$x/bin", `export PATH='/home/u/$x/bin':"$PATH"`},
		{dialect.Fish, "/home/u/a b/bin", `set -gx PATH '/home/u/a b/bin' $PATH`},
	}
	for _, c := range cases {
		if got := PathLine(c.sh, c.dir, home); got != c.want {
			t.Errorf("PathLine(%s, %q) = %s, want %s", c.sh, c.dir, got, c.want)
		}
	}
	// No HOME: always the quoted absolute form.
	if got, want := PathLine(dialect.Bash, "/home/u/.local/bin", ""), `export PATH='/home/u/.local/bin':"$PATH"`; got != want {
		t.Errorf("PathLine without HOME = %s, want %s", got, want)
	}
	if got := PathLine(dialect.Shell("tcsh"), "/usr/local/bin", home); got != "" {
		t.Errorf("PathLine(tcsh) = %q, want empty", got)
	}
}
