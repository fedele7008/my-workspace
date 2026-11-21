package addonsdk

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type testSettings struct {
	Label string `json:"label"`
	Count int    `json:"count"`
	Skip  string `json:"-"`
}

func TestDecodeSettings(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		want     testSettings
		warnings []string
		errPart  string // substring of the error; empty means no error
	}{
		{name: "known field filled", raw: `{"label":"hi","count":3}`, want: testSettings{Label: "hi", Count: 3}},
		{
			name: "two unknown keys, sorted",
			raw:  `{"zeta":1,"label":"hi","alpha":{"a":1}}`,
			want: testSettings{Label: "hi"},
			warnings: []string{
				"addons.example.settings.alpha: unknown key, ignored",
				"addons.example.settings.zeta: unknown key, ignored",
			},
		},
		{name: "key case follows encoding/json", raw: `{"Label":"hi"}`, want: testSettings{Label: "hi"}},
		{name: "json:- field is not a key", raw: `{"Skip":"x"}`, warnings: []string{"addons.example.settings.Skip: unknown key, ignored"}},
		{name: "empty raw", raw: ``},
		{name: "empty object", raw: `{}`},
		{name: "null", raw: `null`, errPart: "addons.example.settings: must be a mapping"},
		{name: "wrong type names the key", raw: `{"label":7}`, errPart: "addons.example.settings.label"},
		{name: "not an object", raw: `["a"]`, errPart: "addons.example.settings: must be a mapping"},
		{name: "scalar", raw: `"x"`, errPart: "addons.example.settings: must be a mapping"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got testSettings
			warns, err := DecodeSettings(json.RawMessage(tc.raw), "example", &got)
			if tc.errPart == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got != tc.want {
					t.Errorf("decoded %+v, want %+v", got, tc.want)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.errPart) {
					t.Fatalf("error = %v, want one containing %q", err, tc.errPart)
				}
				if strings.Contains(err.Error(), "7") {
					t.Errorf("error repeats a setting value: %v", err)
				}
			}
			if !reflect.DeepEqual(warns, tc.warnings) {
				t.Errorf("warnings = %q, want %q", warns, tc.warnings)
			}
		})
	}
}

func TestDecodeSettingsBadTarget(t *testing.T) {
	for _, v := range []any{nil, testSettings{}, new(string), (*testSettings)(nil)} {
		if _, err := DecodeSettings(json.RawMessage(`{}`), "example", v); err == nil {
			t.Errorf("target %T: want an error", v)
		}
	}
}

func TestFromEnvSettings(t *testing.T) {
	t.Setenv("MW_ADDON_SETTINGS", "")
	if got := string(FromEnv().Settings); got != "{}" {
		t.Errorf("unset settings = %q, want {}", got)
	}
	t.Setenv("MW_ADDON_SETTINGS", `{"label":"hi"}`)
	if got := string(FromEnv().Settings); got != `{"label":"hi"}` {
		t.Errorf("settings = %q", got)
	}
}
