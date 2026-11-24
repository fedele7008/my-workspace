package repoaddon

import (
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// The addons.repo.settings defaults (D-15, D-16, D-22).
const (
	DefaultWorkRoot    = "~/work"
	DefaultDirTemplate = "{project}-{version}"
	// The group is non-capturing: with a capture group, A8 would take only the
	// group (".10" of "7.10"), not the whole match.
	DefaultVersionExpr = `\d+(?:\.\d+)+`
)

var defaultVersionRE = regexp.MustCompile(DefaultVersionExpr)

// Settings are the validated addons.repo.settings values clone reads.
// WorkRoot is absolute (a leading ~ is already expanded).
type Settings struct {
	WorkRoot     string
	DirTemplate  string
	VersionRegex *regexp.Regexp
	// QuietJump turns the "→ name (path)" destination line off (D-12). The
	// sub-folder fallback warning is not affected.
	QuietJump bool
	// SingleBranch makes every clone (and import re-clone) fetch only its ref
	// instead of all branches (D-07's opt-out).
	SingleBranch bool
	// Columns are the columns the picker and `repo ls` show, in order (D-22,
	// D-23); every column when the setting is absent or invalid.
	Columns []Column
}

// rawSettings is the shape of addons.repo.settings; its json names are the
// known keys DecodeSettings checks the mapping against.
type rawSettings struct {
	WorkRoot     string   `json:"work_root"`
	DirTemplate  string   `json:"dir_template"`
	VersionRegex string   `json:"version_regex"`
	QuietJump    bool     `json:"quiet_jump"`
	SingleBranch bool     `json:"single_branch"`
	Columns      []string `json:"columns"`
}

// SettingKeys is the settings declaration of the manifest: every key of
// addons.repo.settings with its type, in rawSettings field order. The core writes
// them into config.yaml, empty, when it enables the add-on. It is derived from
// rawSettings' json tags, so the manifest cannot drift from what LoadSettings
// reads.
var SettingKeys = settingKeysOf(reflect.TypeOf(rawSettings{}))

// settingKeysOf lists the json-named fields of t. A field type other than string,
// bool or a string slice panics at start-up: a new kind of setting must be given a
// manifest type on purpose.
func settingKeysOf(t reflect.Type) []protocol.Setting {
	out := make([]protocol.Setting, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			panic("repoaddon: rawSettings." + f.Name + " has no json name")
		}
		var typ string
		switch {
		case f.Type.Kind() == reflect.String:
			typ = protocol.SettingString
		case f.Type.Kind() == reflect.Bool:
			typ = protocol.SettingBool
		case f.Type.Kind() == reflect.Slice && f.Type.Elem().Kind() == reflect.String:
			typ = protocol.SettingList
		default:
			panic("repoaddon: rawSettings." + f.Name + " has a type with no manifest setting type")
		}
		out = append(out, protocol.Setting{Key: name, Type: typ})
	}
	return out
}

var placeholderRE = regexp.MustCompile(`\{([^{}]*)\}`)

// dirPlaceholders are the names a dir_template may use.
var dirPlaceholders = map[string]bool{"project": true, "version": true, "ref": true}

// LoadSettings decodes ctx.Settings. Every problem is a warning (the text,
// without the "repo: " prefix) and the affected key falls back to its default,
// so a typo in config.yaml never blocks a clone. An unknown key is a warning
// from the SDK; a key of the wrong type is a warning naming the key and keeps
// the keys that did decode.
func LoadSettings(ctx addonsdk.Context, home string) (Settings, []string) {
	var raw rawSettings
	warns, err := addonsdk.DecodeSettings(ctx.Settings, "repo", &raw)
	if err != nil {
		warns = append(warns, err.Error()+", using the default")
	}
	s := Settings{
		WorkRoot:     ExpandHome(DefaultWorkRoot, home),
		DirTemplate:  DefaultDirTemplate,
		VersionRegex: defaultVersionRE,
		QuietJump:    raw.QuietJump,
		SingleBranch: raw.SingleBranch,
	}
	const path = "addons.repo.settings."

	cols, colWarns := ParseColumns(raw.Columns)
	s.Columns = cols
	warns = append(warns, colWarns...)

	if raw.WorkRoot != "" {
		root := ExpandHome(raw.WorkRoot, home)
		if filepath.IsAbs(root) {
			s.WorkRoot = filepath.Clean(root)
		} else {
			warns = append(warns, path+"work_root: must be an absolute path or start with ~, using "+DefaultWorkRoot)
		}
	}

	if raw.DirTemplate != "" {
		if bad := badPlaceholder(raw.DirTemplate); bad != "" {
			warns = append(warns, fmt.Sprintf("%sdir_template: unknown placeholder {%s} (use {project}, {version} or {ref}), using %s", path, bad, DefaultDirTemplate))
		} else {
			s.DirTemplate = raw.DirTemplate
		}
	}

	if raw.VersionRegex != "" {
		if re, err := regexp.Compile(raw.VersionRegex); err != nil {
			warns = append(warns, path+"version_regex: invalid regular expression, using the default")
		} else {
			s.VersionRegex = re
		}
	}
	// Warnings quote config.yaml text (unknown keys, placeholders); they are
	// printed to a terminal, so no control character may survive (T-02-13).
	for i, w := range warns {
		warns[i] = matcher.Sanitize(w)
	}
	return s, warns
}

// badPlaceholder returns the first {name} of a template that is not allowed, or
// "" when every placeholder is known.
func badPlaceholder(tmpl string) string {
	for _, m := range placeholderRE.FindAllStringSubmatch(tmpl, -1) {
		if !dirPlaceholders[m[1]] {
			return strings.ReplaceAll(m[1], "\n", " ")
		}
	}
	return ""
}
