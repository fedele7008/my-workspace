package config

// KnownKey is one key of config.yaml (D-30, D-31): its path, the blank literal
// a fill writes when the key is absent, and the one-line comment written on
// that line (`key: "" # comment`).
type KnownKey struct {
	// Path is the key's mapping path, for example ui, picker, max_rows.
	Path []string
	// Literal is the blank value, one of yamlio.EnsureKey's literals ("" in
	// double quotes, false, [], {}).
	Literal string
	// Comment is the short one-line description written after the value.
	Comment string
	// Fill is true when the blank literal loads exactly like an absent key, so
	// adding it never changes what the file means. A key whose blank Load refuses
	// or reads differently (schema, core.addon_timeout) is never filled: the
	// starter shows it with its default value instead (research Open Question 7).
	Fill bool
}

// KnownKeys lists every key of the core's config.yaml outside addons, in the
// order StarterYAML writes them. It is the one table behind the starter and the
// fill done by `config edit` and core writes; TestKnownKeysMatchStarter fails
// when it and StarterYAML drift, and TestKnownKeysFillKeepsMeaning checks every
// Fill flag against Load. The add-on entries under addons are not listed: their
// keys come from each add-on's manifest.
var KnownKeys = []KnownKey{
	{Path: []string{"schema"}, Literal: `""`, Comment: "config schema version; do not change it"},
	{Path: []string{"core", "entry_name"}, Literal: `""`, Comment: "name of the entry function: mw <command>", Fill: true},
	{Path: []string{"core", "addon_timeout"}, Literal: `""`, Comment: "how long add-on calls may take at shell start, e.g. 2s"},
	{Path: []string{"core", "install_source"}, Literal: `""`, Comment: "where add-ons download from: https URL or absolute path", Fill: true},
	{Path: []string{"ui", "theme"}, Literal: `""`, Comment: "colour theme: default, mono or high-contrast", Fill: true},
	{Path: []string{"ui", "symbols"}, Literal: `""`, Comment: "message symbols: auto, unicode or ascii", Fill: true},
	{Path: []string{"ui", "colors", "accent"}, Literal: `""`, Comment: `accent colour: ANSI 0-255 or "#rrggbb"`, Fill: true},
	{Path: []string{"ui", "colors", "match"}, Literal: `""`, Comment: `matched letters: ANSI 0-255 or "#rrggbb"`, Fill: true},
	{Path: []string{"ui", "colors", "selected"}, Literal: `""`, Comment: `current row: ANSI 0-255 or "#rrggbb"`, Fill: true},
	{Path: []string{"ui", "picker", "max_rows"}, Literal: `""`, Comment: "rows shown at once, 1 to 50", Fill: true},
	{Path: []string{"ui", "picker", "layout"}, Literal: `""`, Comment: "inline (below the prompt) or fullscreen", Fill: true},
	{Path: []string{"ui", "picker", "prompt"}, Literal: `""`, Comment: "where the query line sits: top or bottom", Fill: true},
	{Path: []string{"ui", "picker", "cursor"}, Literal: `""`, Comment: "one character for the current row", Fill: true},
	{Path: []string{"ui", "picker", "marker"}, Literal: `""`, Comment: "one character for the marked rows", Fill: true},
}
