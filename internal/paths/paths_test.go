package paths

import (
	"slices"
	"strings"
	"testing"
)

// env builds an injected getenv from a map; the tests never read the process
// environment.
func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

const home = "/home/u"

func TestResolvePrecedence(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want Dirs
	}{
		{
			name: "MW_* wins over XDG_*",
			env: map[string]string{
				"HOME":            home,
				"MW_CONFIG_DIR":   "/a",
				"XDG_CONFIG_HOME": "/x",
				"MW_STATE_DIR":    "/s",
				"XDG_STATE_HOME":  "/xs",
				"MW_CACHE_DIR":    "/c",
				"XDG_CACHE_HOME":  "/xc",
			},
			want: Dirs{
				Config: "/a", State: "/s", Cache: "/c",
				Addon: "/home/u/.local/lib/my-workspace/addons",
			},
		},
		{
			name: "XDG_* used when no MW_*",
			env: map[string]string{
				"HOME":            home,
				"XDG_CONFIG_HOME": "/x",
				"XDG_STATE_HOME":  "/xs",
				"XDG_CACHE_HOME":  "/xc",
			},
			want: Dirs{
				Config: "/x/my-workspace", State: "/xs/my-workspace", Cache: "/xc/my-workspace",
				Addon: "/home/u/.local/lib/my-workspace/addons",
			},
		},
		{
			name: "HOME defaults when nothing is set",
			env:  map[string]string{"HOME": home},
			want: Dirs{
				Config: "/home/u/.config/my-workspace",
				State:  "/home/u/.local/state/my-workspace",
				Cache:  "/home/u/.cache/my-workspace",
				Addon:  "/home/u/.local/lib/my-workspace/addons",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, warns, err := Resolve(env(tc.env))
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got != tc.want {
				t.Errorf("Dirs = %+v, want %+v", got, tc.want)
			}
			if len(warns) != 0 {
				t.Errorf("unexpected warnings: %q", warns)
			}
		})
	}
}

func TestResolveEmptyAndRelative(t *testing.T) {
	t.Run("empty MW_CONFIG_DIR is unset", func(t *testing.T) {
		got, warns, err := Resolve(env(map[string]string{
			"HOME": home, "MW_CONFIG_DIR": "", "XDG_CONFIG_HOME": "/x",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got.Config != "/x/my-workspace" {
			t.Errorf("Config = %q, want /x/my-workspace", got.Config)
		}
		if len(warns) != 0 {
			t.Errorf("empty value must not warn, got %q", warns)
		}
	})
	t.Run("relative XDG_CONFIG_HOME is ignored", func(t *testing.T) {
		got, _, err := Resolve(env(map[string]string{"HOME": home, "XDG_CONFIG_HOME": "rel"}))
		if err != nil {
			t.Fatal(err)
		}
		if got.Config != "/home/u/.config/my-workspace" {
			t.Errorf("Config = %q, want the HOME default", got.Config)
		}
	})
	t.Run("relative MW_CACHE_DIR is ignored with one warning", func(t *testing.T) {
		got, warns, err := Resolve(env(map[string]string{
			"HOME": home, "MW_CACHE_DIR": "rel", "XDG_CACHE_HOME": "/xc",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got.Cache != "/xc/my-workspace" {
			t.Errorf("Cache = %q, want /xc/my-workspace", got.Cache)
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "MW_CACHE_DIR") {
			t.Errorf("warnings = %q, want exactly one naming MW_CACHE_DIR", warns)
		}
	})
	t.Run("each relative MW_* var warns once and names itself", func(t *testing.T) {
		_, warns, err := Resolve(env(map[string]string{
			"HOME": home, "MW_CONFIG_DIR": "a", "MW_STATE_DIR": "b", "MW_CACHE_DIR": "c", "MW_ADDON_DIR": "d",
		}))
		if err != nil {
			t.Fatal(err)
		}
		var named []string
		for _, w := range warns {
			name, _, _ := strings.Cut(w, ":")
			named = append(named, name)
		}
		want := []string{"MW_CONFIG_DIR", "MW_STATE_DIR", "MW_CACHE_DIR", "MW_ADDON_DIR"}
		if !slices.Equal(named, want) {
			t.Errorf("warnings name %v, want %v", named, want)
		}
	})
}

func TestResolveAddonDir(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		got, _, err := Resolve(env(map[string]string{"HOME": home}))
		if err != nil {
			t.Fatal(err)
		}
		if want := "/home/u/.local/lib/my-workspace/addons"; got.Addon != want {
			t.Errorf("Addon = %q, want %q", got.Addon, want)
		}
	})
	t.Run("MW_ADDON_DIR override", func(t *testing.T) {
		got, warns, err := Resolve(env(map[string]string{"HOME": home, "MW_ADDON_DIR": "/opt/x"}))
		if err != nil {
			t.Fatal(err)
		}
		if got.Addon != "/opt/x" {
			t.Errorf("Addon = %q, want /opt/x", got.Addon)
		}
		if len(warns) != 0 {
			t.Errorf("unexpected warnings: %q", warns)
		}
	})
}

func TestResolveNoHome(t *testing.T) {
	for name, e := range map[string]map[string]string{
		"empty HOME":                 {"HOME": ""},
		"unset HOME":                 {},
		"empty HOME with MW_* given": {"HOME": "", "MW_CONFIG_DIR": "/a", "MW_STATE_DIR": "/s", "MW_CACHE_DIR": "/c"},
		"relative HOME":              {"HOME": "rel"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Resolve(env(e)); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestCoreAddonDir(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/local/bin/my-workspace":     "/usr/local/lib/my-workspace/addons",
		"/home/u/.local/bin/my-workspace": "/home/u/.local/lib/my-workspace/addons",
		"bin/my-workspace":                "",
		"my-workspace":                    "",
		"":                                "",
		// Only the documented <P>/bin/my-workspace shape has an add-on dir
		// (A-WR-04): a core run from /tmp or $HOME derives nothing.
		"/tmp/x/my-workspace":    "",
		"/tmp/my-workspace":      "",
		"/home/u/my-workspace":   "",
		"/my-workspace":          "",
		"/opt/sbin/my-workspace": "",
		"/bin/my-workspace":      "/lib/my-workspace/addons",
	} {
		if got := CoreAddonDir(in); got != want {
			t.Errorf("CoreAddonDir(%q) = %q, want %q", in, got, want)
		}
	}
}
