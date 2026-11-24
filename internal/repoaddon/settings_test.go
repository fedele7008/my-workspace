package repoaddon

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

func settingsOf(raw string) addonsdk.Context {
	return addonsdk.Context{Settings: json.RawMessage(raw)}
}

func TestLoadSettings(t *testing.T) {
	const home = "/home/u"

	t.Run("defaults", func(t *testing.T) {
		for _, raw := range []string{"", "{}"} {
			s, warns := LoadSettings(settingsOf(raw), home)
			if len(warns) != 0 {
				t.Errorf("%q: warnings = %v", raw, warns)
			}
			if s.WorkRoot != "/home/u/work" || s.DirTemplate != "{project}-{version}" || s.VersionRegex.String() != DefaultVersionExpr {
				t.Errorf("%q: defaults = %+v", raw, s)
			}
		}
	})

	t.Run("valid values", func(t *testing.T) {
		s, warns := LoadSettings(settingsOf(`{"work_root":"~/src","dir_template":"{project}_{ref}","version_regex":"rel-(\\d+)"}`), home)
		if len(warns) != 0 {
			t.Fatalf("warnings = %v", warns)
		}
		if s.WorkRoot != "/home/u/src" || s.DirTemplate != "{project}_{ref}" || s.VersionRegex.String() != `rel-(\d+)` {
			t.Errorf("settings = %+v", s)
		}
		if s, _ = LoadSettings(settingsOf(`{"work_root":"/srv/w/"}`), home); s.WorkRoot != "/srv/w" {
			t.Errorf("absolute work_root = %q, want /srv/w", s.WorkRoot)
		}
	})

	t.Run("quiet_jump", func(t *testing.T) {
		if s, warns := LoadSettings(settingsOf(`{"quiet_jump":true}`), home); !s.QuietJump || len(warns) != 0 {
			t.Errorf("true: %+v, warnings %v", s, warns)
		}
		if s, warns := LoadSettings(settingsOf(`{}`), home); s.QuietJump || len(warns) != 0 {
			t.Errorf("absent: %+v, warnings %v", s, warns)
		}
		s, warns := LoadSettings(settingsOf(`{"quiet_jump":"yes"}`), home)
		if s.QuietJump || len(warns) != 1 || !strings.Contains(warns[0], "addons.repo.settings.quiet_jump") {
			t.Errorf("wrong type: %+v, warnings %v", s, warns)
		}
	})

	t.Run("columns", func(t *testing.T) {
		all := []Column{"alias", "project", "version", "ref", "path"}
		if s, warns := LoadSettings(settingsOf(`{}`), home); !reflect.DeepEqual(s.Columns, all) || len(warns) != 0 {
			t.Errorf("absent: %v, warnings %v", s.Columns, warns)
		}
		if s, warns := LoadSettings(settingsOf(`{"columns":["Path","alias"]}`), home); !reflect.DeepEqual(s.Columns, []Column{"path", "alias"}) || len(warns) != 0 {
			t.Errorf("valid: %v, warnings %v", s.Columns, warns)
		}
		for _, raw := range []string{`{"columns":["nope"]}`, `{"columns":[]}`} {
			s, warns := LoadSettings(settingsOf(raw), home)
			if !reflect.DeepEqual(s.Columns, all) || len(warns) != 1 || !strings.Contains(warns[0], "addons.repo.settings.columns") {
				t.Errorf("%s: %v, warnings %v", raw, s.Columns, warns)
			}
		}
		s, warns := LoadSettings(settingsOf(`{"columns":"alias"}`), home)
		if !reflect.DeepEqual(s.Columns, all) || len(warns) != 1 || !strings.Contains(warns[0], "addons.repo.settings.columns") {
			t.Errorf("wrong type: %v, warnings %v", s.Columns, warns)
		}
	})

	t.Run("single_branch", func(t *testing.T) {
		if s, warns := LoadSettings(settingsOf(`{"single_branch":true}`), home); !s.SingleBranch || len(warns) != 0 {
			t.Errorf("true: %+v, warnings %v", s, warns)
		}
		if s, warns := LoadSettings(settingsOf(`{}`), home); s.SingleBranch || len(warns) != 0 {
			t.Errorf("absent: %+v, warnings %v", s, warns)
		}
		s, warns := LoadSettings(settingsOf(`{"single_branch":"yes"}`), home)
		if s.SingleBranch || len(warns) != 1 || !strings.Contains(warns[0], "addons.repo.settings.single_branch") {
			t.Errorf("wrong type: %+v, warnings %v", s, warns)
		}
		s, warns = LoadSettings(settingsOf(`{"quiet_jump":true,"single_branch":true}`), home)
		if !s.QuietJump || !s.SingleBranch || len(warns) != 0 {
			t.Errorf("both keys: %+v, warnings %v", s, warns)
		}
		s, warns = LoadSettings(settingsOf(`{"quiet_jump":true,"single_branch":"yes"}`), home)
		if !s.QuietJump || s.SingleBranch || len(warns) != 1 {
			t.Errorf("quiet_jump kept while single_branch is wrong: %+v, warnings %v", s, warns)
		}
	})

	t.Run("unknown keys warn in sorted order", func(t *testing.T) {
		_, warns := LoadSettings(settingsOf(`{"zeta":1,"alpha":2,"work_root":"~/w"}`), home)
		want := []string{
			"addons.repo.settings.alpha: unknown key, ignored",
			"addons.repo.settings.zeta: unknown key, ignored",
		}
		if !reflect.DeepEqual(warns, want) {
			t.Errorf("warnings = %q, want %q", warns, want)
		}
	})

	fallbacks := []struct {
		name, raw, warn string
		check           func(Settings) bool
	}{
		{"bad regex", `{"version_regex":"("}`, "addons.repo.settings.version_regex: invalid regular expression, using the default",
			func(s Settings) bool { return s.VersionRegex.String() == DefaultVersionExpr }},
		{"relative work_root", `{"work_root":"work"}`, "addons.repo.settings.work_root: must be an absolute path or start with ~, using ~/work",
			func(s Settings) bool { return s.WorkRoot == "/home/u/work" }},
		{"unknown placeholder", `{"dir_template":"{project}-{bogus}"}`, "addons.repo.settings.dir_template: unknown placeholder {bogus} (use {project}, {version} or {ref}), using {project}-{version}",
			func(s Settings) bool { return s.DirTemplate == "{project}-{version}" }},
		{"wrong type keeps the others", `{"work_root":5,"dir_template":"{project}"}`, "addons.repo.settings.work_root: wrong type, using the default",
			func(s Settings) bool { return s.WorkRoot == "/home/u/work" && s.DirTemplate == "{project}" }},
		{"not a mapping", `[1]`, "addons.repo.settings: must be a mapping, using the default",
			func(s Settings) bool { return s.DirTemplate == "{project}-{version}" }},
	}
	for _, c := range fallbacks {
		t.Run(c.name, func(t *testing.T) {
			s, warns := LoadSettings(settingsOf(c.raw), home)
			if len(warns) != 1 || warns[0] != c.warn {
				t.Errorf("warnings = %q, want [%q]", warns, c.warn)
			}
			if !c.check(s) {
				t.Errorf("fallback not applied: %+v", s)
			}
		})
	}
}
