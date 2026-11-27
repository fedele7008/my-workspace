package repoaddon

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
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
		// An empty list is every column and no warning (the tool writes it).
		if s, warns := LoadSettings(settingsOf(`{"columns":[]}`), home); !reflect.DeepEqual(s.Columns, all) || len(warns) != 0 {
			t.Errorf("empty list: %v, warnings %v", s.Columns, warns)
		}
		{
			s, warns := LoadSettings(settingsOf(`{"columns":["nope"]}`), home)
			if !reflect.DeepEqual(s.Columns, all) || len(warns) != 1 || !strings.Contains(warns[0], "addons.repo.settings.columns") {
				t.Errorf("unknown column: %v, warnings %v", s.Columns, warns)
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

// TestSettingKeys: the manifest declares exactly the keys LoadSettings reads, in
// rawSettings field order, each with the type that decides its empty value.
func TestSettingKeys(t *testing.T) {
	want := []protocol.Setting{
		{Key: "work_root", Type: protocol.SettingString, Summary: "folder clones go to and scan searches; default ~/work"},
		{Key: "dir_template", Type: protocol.SettingString, Summary: "checkout folder name from {project}, {version}, {ref}"},
		{Key: "version_regex", Type: protocol.SettingString, Summary: "regex that finds the version in the ref"},
		{Key: "quiet_jump", Type: protocol.SettingBool, Summary: "no line naming where a jump went: true/false"},
		{Key: "single_branch", Type: protocol.SettingBool, Summary: "clones fetch only their ref: true/false"},
		{Key: "columns", Type: protocol.SettingList, Summary: "columns shown: alias, project, version, ref, path"},
	}
	if !reflect.DeepEqual(SettingKeys, want) {
		t.Errorf("SettingKeys = %+v, want %+v", SettingKeys, want)
	}
	// Every field of rawSettings is declared: a new one cannot be left out.
	if n := reflect.TypeOf(rawSettings{}).NumField(); n != len(SettingKeys) {
		t.Errorf("rawSettings has %d fields, SettingKeys %d", n, len(SettingKeys))
	}
	// And every declared key is one DecodeSettings knows (no unknown-key warning).
	obj := map[string]any{}
	for _, k := range SettingKeys {
		obj[k.Key] = map[string]any{protocol.SettingString: "", protocol.SettingBool: false, protocol.SettingList: []string{}}[k.Type]
	}
	raw, _ := json.Marshal(obj)
	if _, warns := LoadSettings(settingsOf(string(raw)), "/home/u"); len(warns) != 0 {
		t.Errorf("declared keys warn: %v", warns)
	}
}

// TestSettingSummaries: every setting carries a summary, the comment the core
// writes on the key's line when it adds the key blank (addons enable, config
// edit). Each is one plain line the core keeps (at most SettingSummaryMax runes,
// nothing matcher.Sanitize would strip, no control character), and the filled
// line under addons.repo.settings fits 80 columns.
func TestSettingSummaries(t *testing.T) {
	empty := map[string]string{protocol.SettingString: `""`, protocol.SettingBool: "false", protocol.SettingList: "[]"}
	for _, k := range SettingKeys {
		s := k.Summary
		if strings.TrimSpace(s) == "" {
			t.Errorf("%s has no summary", k.Key)
			continue
		}
		if n := utf8.RuneCountInString(s); n > protocol.SettingSummaryMax {
			t.Errorf("%s summary is %d runes, more than %d", k.Key, n, protocol.SettingSummaryMax)
		}
		if matcher.Sanitize(s) != s || strings.TrimSpace(s) != s {
			t.Errorf("%s summary %q is not plain text", k.Key, s)
		}
		for _, r := range s {
			if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\ufeff' {
				t.Errorf("%s summary holds %U", k.Key, r)
			}
		}
		line := "      " + k.Key + ": " + empty[k.Type] + " # " + s
		if n := utf8.RuneCountInString(line); n > 80 {
			t.Errorf("filled line is %d columns, more than 80: %q", n, line)
		}
	}
}

func TestSettingKeysPanicsOnAnUnmodelledType(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a field of an unmodelled type did not panic")
		}
	}()
	settingKeysOf(reflect.TypeOf(struct {
		N int `json:"n"`
	}{}))
}

// TestLoadSettingsEmptyIsAbsent: the values the core writes for an unset key
// (empty string, false, empty list) load exactly like an absent key.
func TestLoadSettingsEmptyIsAbsent(t *testing.T) {
	const home = "/home/u"
	want, wantWarns := LoadSettings(settingsOf("{}"), home)
	got, warns := LoadSettings(settingsOf(`{"work_root":"","dir_template":"","version_regex":"","quiet_jump":false,"single_branch":false,"columns":[]}`), home)
	if len(warns) != 0 || len(wantWarns) != 0 {
		t.Fatalf("warnings: empty %v, absent %v", warns, wantWarns)
	}
	if got.WorkRoot != want.WorkRoot || got.DirTemplate != want.DirTemplate || got.VersionRegex.String() != want.VersionRegex.String() ||
		got.QuietJump != want.QuietJump || got.SingleBranch != want.SingleBranch || !reflect.DeepEqual(got.Columns, want.Columns) {
		t.Errorf("empty = %+v, absent = %+v", got, want)
	}
}
