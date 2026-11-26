package yamlio

import (
	"errors"
	"strings"
	"testing"
)

// diffLines returns the lines that were removed from a and added in b, assuming
// the two share a common prefix and suffix of lines (true for a one-spot patch).
func diffLines(a, b string) (removed, added []string) {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	p := 0
	for p < len(al) && p < len(bl) && al[p] == bl[p] {
		p++
	}
	s := 0
	for s < len(al)-p && s < len(bl)-p && al[len(al)-1-s] == bl[len(bl)-1-s] {
		s++
	}
	return al[p : len(al)-s], bl[p : len(bl)-s]
}

func TestSetScalar(t *testing.T) {
	starter := "# top comment\nschema: 1\n\ncore:\n  # entry\n  entry_name: mw\n\n# Add-ons are opt-in.\naddons: {}\n#  example:\n#    enabled: true\n"
	enabledPath := []string{"addons", "repo", "enabled"}
	tests := []struct {
		name    string
		src     string
		path    []string
		value   string
		want    string // the whole expected output
		changed bool   // false: the output must equal the input byte for byte
	}{
		{
			name: "starter addons {} becomes a block mapping, comments and blanks kept",
			src:  starter, path: enabledPath, value: "true", changed: true,
			want: "# top comment\nschema: 1\n\ncore:\n  # entry\n  entry_name: mw\n\n# Add-ons are opt-in.\naddons:\n  repo:\n    enabled: true\n#  example:\n#    enabled: true\n",
		},
		{
			name: "addons {} with a trailing comment keeps the comment on the key line",
			src:  "schema: 1\naddons: {}  # none yet\n\nother: 1\n", path: enabledPath, value: "true", changed: true,
			want: "schema: 1\naddons:  # none yet\n  repo:\n    enabled: true\n\nother: 1\n",
		},
		{
			name: "enabled: false with an inline comment changes only the word",
			src:  "schema: 1\n\naddons:\n  repo:\n    enabled: false   # off for now\n\n    commands: {go: x}\n", path: enabledPath, value: "true", changed: true,
			want: "schema: 1\n\naddons:\n  repo:\n    enabled: true   # off for now\n\n    commands: {go: x}\n",
		},
		{
			name: "an equal plain value is left byte-identical",
			src:  "addons:\n  repo:\n    enabled: true   # on\n", path: enabledPath, value: "true",
		},
		{
			name: "single-quoted false becomes a plain boolean",
			src:  "addons:\n  repo:\n    enabled: 'false'  # q\n", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    enabled: true  # q\n",
		},
		{
			name: "double-quoted false becomes a plain boolean",
			src:  "addons:\n  repo:\n    enabled: \"false\"\n", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    enabled: true\n",
		},
		{
			name: "a quoted value equal to the new one is still rewritten as plain",
			src:  "addons:\n  repo:\n    enabled: \"true\"\n", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    enabled: true\n",
		},
		{
			name: "add-on mapping without enabled gets the key after its last line",
			src:  "addons:\n  repo:\n    commands:\n      go: x\n    settings:\n      a: 1\n  other:\n    enabled: true\n", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    commands:\n      go: x\n    settings:\n      a: 1\n    enabled: true\n  other:\n    enabled: true\n",
		},
		{
			name: "the new key goes before a trailing comment of the next section",
			src:  "addons:\n  repo:\n    commands:\n      go: x\n# note about core\ncore:\n  entry_name: mw\n", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    commands:\n      go: x\n    enabled: true\n# note about core\ncore:\n  entry_name: mw\n",
		},
		{
			name: "a block scalar as the last child is not split",
			src:  "addons:\n  repo:\n    settings:\n      note: |\n        line one\n        # not a comment\n  next:\n    enabled: true\n", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    settings:\n      note: |\n        line one\n        # not a comment\n    enabled: true\n  next:\n    enabled: true\n",
		},
		{
			name: "an absent add-on is added under addons at the indentation of its siblings",
			src:  "addons:\n   other:\n      enabled: true\n", path: enabledPath, value: "true", changed: true,
			want: "addons:\n   other:\n      enabled: true\n   repo:\n     enabled: true\n",
		},
		{
			name: "addons key with nothing after it",
			src:  "schema: 1\naddons:   # fill me\nother: 1\n", path: enabledPath, value: "true", changed: true,
			want: "schema: 1\naddons:   # fill me\n  repo:\n    enabled: true\nother: 1\n",
		},
		{
			name: "no addons key at all: appended with a newline added first",
			src:  "schema: 1", path: enabledPath, value: "true", changed: true,
			want: "schema: 1\naddons:\n  repo:\n    enabled: true\n",
		},
		{
			name: "no addons key, comment after the last key",
			src:  "schema: 1\n# the end\n", path: enabledPath, value: "true", changed: true,
			want: "schema: 1\n# the end\naddons:\n  repo:\n    enabled: true\n",
		},
		{
			name: "empty file",
			src:  "", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    enabled: true\n",
		},
		{
			name: "comment-only file keeps its comments",
			src:  "# nothing yet\n", path: enabledPath, value: "true", changed: true,
			want: "# nothing yet\naddons:\n  repo:\n    enabled: true\n",
		},
		{
			name: "a command name goes into an existing commands mapping",
			src:  "addons:\n  repo:\n    enabled: true\n    commands:\n      go: bm\n", path: []string{"addons", "repo", "commands", "jump"}, value: "jj", changed: true,
			want: "addons:\n  repo:\n    enabled: true\n    commands:\n      go: bm\n      jump: jj\n",
		},
		{
			name: "an existing command name is replaced in place",
			src:  "addons:\n  repo:\n    commands:\n      jump: old # mine\n", path: []string{"addons", "repo", "commands", "jump"}, value: "jj", changed: true,
			want: "addons:\n  repo:\n    commands:\n      jump: jj # mine\n",
		},
		{
			name: "the last line of the file has no newline",
			src:  "addons:\n  repo:\n    enabled: false", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    enabled: true",
		},
		{
			name: "a new key after a last line without a newline",
			src:  "addons:\n  repo:\n    commands: {go: x}", path: enabledPath, value: "true", changed: true,
			want: "addons:\n  repo:\n    commands: {go: x}\n    enabled: true\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SetScalar([]byte(tc.src), tc.path, tc.value)
			if err != nil {
				t.Fatalf("SetScalar: %v", err)
			}
			if !tc.changed {
				if string(got) != tc.src {
					t.Fatalf("output differs from input:\n%q", got)
				}
				return
			}
			if string(got) != tc.want {
				t.Fatalf("output:\n%q\nwant:\n%q", got, tc.want)
			}
			if _, err := UnmarshalNode(got); err != nil {
				t.Fatalf("output does not parse: %v", err)
			}
			// Only the intended line(s) changed: every input line outside the diff window is intact.
			removed, added := diffLines(tc.src, string(got))
			if len(removed) > 1 {
				t.Errorf("more than one input line changed: %q", removed)
			}
			if len(added) > 4 {
				t.Errorf("more than the intended lines added: %q", added)
			}
		})
	}
}

func TestSetScalarUnsupported(t *testing.T) {
	path := []string{"addons", "repo", "enabled"}
	tests := []struct{ name, src string }{
		{"flow mapping with content", "addons:\n  repo: {enabled: false}\n"},
		{"flow mapping at addons", "addons: {repo: {enabled: false}}\n"},
		{"anchor on a path node", "addons:\n  repo: &r\n    enabled: false\n"},
		{"alias on a path node", "base: &b\n  enabled: false\naddons:\n  repo: *b\n"},
		{"block scalar at the target", "addons:\n  repo:\n    enabled: |\n      false\n"},
		{"two documents", "addons:\n  repo:\n    enabled: false\n---\nother: 1\n"},
		{"CRLF line ends", "addons:\r\n  repo:\r\n    enabled: false\r\n"},
		{"tab indentation", "addons:\n\trepo: 1\n"},
		{"multi-line plain scalar at the target", "addons:\n  repo:\n    enabled: fal\n      se\n"},
		{"merge key in the parent", "x: &x\n  a: 1\naddons:\n  repo:\n    <<: *x\n    enabled: false\n"},
		{"a scalar where a mapping is needed", "addons: 5\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SetScalar([]byte(tc.src), path, "true")
			if !errors.Is(err, ErrUnsupportedLayout) {
				t.Fatalf("err = %v, want ErrUnsupportedLayout", err)
			}
		})
	}
}

func TestSetScalarRefusesUnsafeValues(t *testing.T) {
	for _, v := range []string{"", "a b", "x: y", "# c", "true\nfalse", "null", "NULL", "1x", "'q'"} {
		if _, err := SetScalar([]byte("a: 1\n"), []string{"b"}, v); err == nil {
			t.Errorf("value %q accepted", v)
		}
	}
}

func TestMapSetTagged(t *testing.T) {
	doc, err := UnmarshalNode([]byte("# c\nenabled: \"false\"   # keep\nname: old\n"))
	if err != nil {
		t.Fatal(err)
	}
	m := doc.Content[0]
	if !MapSetTagged(m, "enabled", "true", "!!bool") {
		t.Fatal("a quoted false was not replaced")
	}
	if MapSetTagged(m, "enabled", "true", "!!bool") {
		t.Error("an equal boolean reported a change")
	}
	if !MapSetTagged(m, "name", "new", "!!str") || !MapSetTagged(m, "extra", "x", "!!str") {
		t.Fatal("string edits not applied")
	}
	if MapSetTagged(nil, "k", "v", "!!str") {
		t.Error("nil mapping changed")
	}
	out, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"enabled: true", "# keep", "name: new", "extra: x"} {
		if !strings.Contains(got, want) {
			t.Errorf("encoded output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"true"`) || strings.Contains(got, `'true'`) {
		t.Errorf("true was written as a string:\n%s", got)
	}
}

func TestSetPathTagged(t *testing.T) {
	root, err := UnmarshalNode([]byte("# head\nschema: 1\naddons: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	root, err = SetPathTagged(root, []string{"addons", "repo", "enabled"}, "true", "!!bool")
	if err != nil {
		t.Fatal(err)
	}
	out, err := Encode(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# head\nschema: 1\naddons:\n  repo:\n    enabled: true\n"; string(out) != want {
		t.Errorf("output %q, want %q", out, want)
	}
	// An empty file builds the whole chain.
	root, err = SetPathTagged(nil, []string{"addons", "repo", "enabled"}, "false", "!!bool")
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := Encode(root); string(out) != "addons:\n  repo:\n    enabled: false\n" {
		t.Errorf("empty-file output %q", out)
	}
	// A flow mapping with content becomes block and keeps its entries.
	root, _ = UnmarshalNode([]byte("addons:\n  repo: {commands: {go: x}}\n"))
	root, err = SetPathTagged(root, []string{"addons", "repo", "enabled"}, "true", "!!bool")
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := Encode(root); !strings.Contains(string(out), "enabled: true") || !strings.Contains(string(out), "go: x") {
		t.Errorf("flow mapping output %q", out)
	}
	// A scalar in the way is an error.
	root, _ = UnmarshalNode([]byte("addons: 5\n"))
	if _, err := SetPathTagged(root, []string{"addons", "repo", "enabled"}, "true", "!!bool"); err == nil {
		t.Error("a scalar parent was accepted")
	}
}

func TestEnsureKey(t *testing.T) {
	starter := "# top comment\nschema: 1\n\ncore:\n  # entry\n  entry_name: mw\n\n# Add-ons are opt-in.\naddons: {}\n#  example:\n#    enabled: true\n"
	tests := []struct {
		name    string
		src     string
		path    []string
		literal string
		want    string
	}{
		{
			name: "starter: parents created, comments and blanks kept",
			src:  starter, path: []string{"addons", "repo", "settings", "work_root"}, literal: `""`,
			want: "# top comment\nschema: 1\n\ncore:\n  # entry\n  entry_name: mw\n\n# Add-ons are opt-in.\naddons:\n  repo:\n    settings:\n      work_root: \"\"\n#  example:\n#    enabled: true\n",
		},
		{
			name: "an existing key is left alone whatever its value",
			src:  "addons:\n  repo:\n    settings:\n      work_root: ~/code  # mine\n", path: []string{"addons", "repo", "settings", "work_root"}, literal: `""`,
			want: "addons:\n  repo:\n    settings:\n      work_root: ~/code  # mine\n",
		},
		{
			name: "an existing empty key stays as spelled",
			src:  "addons:\n  repo:\n    commands:\n", path: []string{"addons", "repo", "commands"}, literal: "{}",
			want: "addons:\n  repo:\n    commands:\n",
		},
		{
			name: "an existing flow mapping with content stays untouched",
			src:  "addons:\n  repo:\n    commands: {go: bm}\n", path: []string{"addons", "repo", "commands"}, literal: "{}",
			want: "addons:\n  repo:\n    commands: {go: bm}\n",
		},
		{
			name: "settings {} parent is expanded",
			src:  "addons:\n  repo:\n    enabled: true\n    settings: {}  # none\n", path: []string{"addons", "repo", "settings", "columns"}, literal: "[]",
			want: "addons:\n  repo:\n    enabled: true\n    settings:  # none\n      columns: []\n",
		},
		{
			name: "null parent is filled",
			src:  "addons:\n  repo:\n    enabled: true\n    settings:\n", path: []string{"addons", "repo", "settings", "quiet_jump"}, literal: "false",
			want: "addons:\n  repo:\n    enabled: true\n    settings:\n      quiet_jump: false\n",
		},
		{
			name: "a key is added after the last line of its parent, indent kept",
			src:  "addons:\n  repo:\n    enabled: true\n    settings:\n      work_root: x\n  other:\n    enabled: false\n", path: []string{"addons", "repo", "settings", "single_branch"}, literal: "false",
			want: "addons:\n  repo:\n    enabled: true\n    settings:\n      work_root: x\n      single_branch: false\n  other:\n    enabled: false\n",
		},
		{
			name: "commands {} next to enabled",
			src:  "addons:\n  repo:\n    enabled: true\n", path: []string{"addons", "repo", "commands"}, literal: "{}",
			want: "addons:\n  repo:\n    enabled: true\n    commands: {}\n",
		},
		{
			name: "empty file",
			src:  "", path: []string{"addons", "repo", "commands"}, literal: "{}",
			want: "addons:\n  repo:\n    commands: {}\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EnsureKey([]byte(tc.src), tc.path, tc.literal)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("output:\n%q\nwant:\n%q", got, tc.want)
			}
			// Ensuring the same key again changes nothing.
			again, err := EnsureKey(got, tc.path, tc.literal)
			if err != nil || string(again) != string(got) {
				t.Errorf("second run: %q, %v", again, err)
			}
		})
	}
}

func TestEnsureKeyPathPresentIsByteIdentical(t *testing.T) {
	src := "# c\naddons:\n  repo:\n    settings: {work_root: x}\n    commands: {go: bm}\n"
	for _, tc := range []struct {
		path    []string
		literal string
	}{
		{[]string{"addons", "repo", "settings"}, "{}"},
		{[]string{"addons", "repo", "settings", "work_root"}, `""`},
		{[]string{"addons", "repo", "commands"}, "{}"},
	} {
		got, err := EnsureKey([]byte(src), tc.path, tc.literal)
		if err != nil || string(got) != src {
			t.Errorf("%v: %q, %v", tc.path, got, err)
		}
	}
}

func TestEnsureKeyRefusals(t *testing.T) {
	src := []byte("addons: {}\n")
	for _, lit := range []string{"", "true", "x", "'q'", `"a"`, "null", "~", "1", "[a]", "{a: b}", "[]\n# c", "\"\"\nevil: 1"} {
		if _, err := EnsureKey(src, []string{"addons", "repo", "commands"}, lit); err == nil {
			t.Errorf("literal %q accepted", lit)
		}
		if _, err := EnsurePath(nil, []string{"addons", "repo", "commands"}, lit); err == nil {
			t.Errorf("EnsurePath literal %q accepted", lit)
		}
	}
	for _, key := range []string{"", "a b", "a: b", "a\nb", "1a", "-a", "a.b", "#c", "<<", strings.Repeat("a", 65)} {
		if _, err := EnsureKey(src, []string{"addons", key}, "{}"); err == nil {
			t.Errorf("key %q accepted", key)
		}
		if _, err := EnsurePath(nil, []string{"addons", key}, "{}"); err == nil {
			t.Errorf("EnsurePath key %q accepted", key)
		}
	}
	if _, err := EnsureKey(src, nil, "{}"); err == nil {
		t.Error("empty path accepted")
	}
}

func TestEnsureKeyUnsupported(t *testing.T) {
	path := []string{"addons", "repo", "settings", "work_root"}
	for _, tc := range []struct{ name, src string }{
		{"flow mapping with content on the path", "addons:\n  repo:\n    settings: {columns: []}\n"},
		{"two documents", "addons: {}\n---\nother: 1\n"},
		{"CRLF", "addons: {}\r\n"},
		{"a scalar where a mapping is needed", "addons: 5\n"},
		{"anchor on a path node", "addons:\n  repo: &r\n    enabled: true\n"},
	} {
		if _, err := EnsureKey([]byte(tc.src), path, `""`); !errors.Is(err, ErrUnsupportedLayout) {
			t.Errorf("%s: err = %v, want ErrUnsupportedLayout", tc.name, err)
		}
	}
}

func TestEnsurePath(t *testing.T) {
	root, err := UnmarshalNode([]byte("# head\nschema: 1\naddons: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		path    []string
		literal string
	}{
		{[]string{"addons", "repo", "enabled"}, "false"},
		{[]string{"addons", "repo", "commands"}, "{}"},
		{[]string{"addons", "repo", "settings", "work_root"}, `""`},
		{[]string{"addons", "repo", "settings", "quiet_jump"}, "false"},
		{[]string{"addons", "repo", "settings", "columns"}, "[]"},
	} {
		if root, err = EnsurePath(root, e.path, e.literal); err != nil {
			t.Fatal(err)
		}
	}
	out, err := Encode(root)
	if err != nil {
		t.Fatal(err)
	}
	want := "# head\nschema: 1\naddons:\n  repo:\n    enabled: false\n    commands: {}\n    settings:\n      work_root: \"\"\n      quiet_jump: false\n      columns: []\n"
	if string(out) != want {
		t.Errorf("output %q, want %q", out, want)
	}

	// A present path is left alone, flow style and values included.
	root, _ = UnmarshalNode([]byte("addons:\n  repo:\n    settings: {work_root: x}\n    commands:\n"))
	for _, e := range [][]string{{"addons", "repo", "settings"}, {"addons", "repo", "settings", "work_root"}, {"addons", "repo", "commands"}} {
		lit := `""`
		if len(e) == 3 {
			lit = "{}"
		}
		if root, err = EnsurePath(root, e, lit); err != nil {
			t.Fatal(err)
		}
	}
	out, _ = Encode(root)
	if want := "addons:\n  repo:\n    settings: {work_root: x}\n    commands:\n"; string(out) != want {
		t.Errorf("present paths changed: %q", out)
	}

	// A flow parent with content becomes block when a key is added below it.
	root, _ = UnmarshalNode([]byte("addons:\n  repo: {commands: {go: x}}\n"))
	root, err = EnsurePath(root, []string{"addons", "repo", "settings"}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	out, _ = Encode(root)
	if got := string(out); !strings.Contains(got, "commands:") || !strings.Contains(got, "go: x") || !strings.Contains(got, "settings: {}") {
		t.Errorf("flow parent: %q", got)
	}

	// A null parent is filled; a scalar parent is refused.
	root, _ = UnmarshalNode([]byte("addons:\n  repo:\n    settings:\n"))
	if root, err = EnsurePath(root, []string{"addons", "repo", "settings", "columns"}, "[]"); err != nil {
		t.Fatal(err)
	}
	out, _ = Encode(root)
	if want := "addons:\n  repo:\n    settings:\n      columns: []\n"; string(out) != want {
		t.Errorf("null parent: %q", out)
	}
	root, _ = UnmarshalNode([]byte("addons: 5\n"))
	if _, err := EnsurePath(root, []string{"addons", "repo", "commands"}, "{}"); err == nil {
		t.Error("a scalar parent was accepted")
	}
}

// TestEnsureKeyComment: a key can be added with a one-line comment on its own
// line (`key: "" # text`, D-30) and nothing else moves; a present key is never
// touched, whatever comment is asked for.
func TestEnsureKeyComment(t *testing.T) {
	tests := []struct {
		name, src string
		path      []string
		literal   string
		comment   string
		want      string
	}{
		{
			name: "a key under an existing mapping gets the comment on its line",
			src:  "# mine\nschema: 1\n\nui:\n  # symbols\n  symbols: ascii\n", path: []string{"ui", "theme"}, literal: `""`, comment: "colour theme",
			want: "# mine\nschema: 1\n\nui:\n  # symbols\n  symbols: ascii\n  theme: \"\" # colour theme\n",
		},
		{
			name: "absent parents: only the inserted key's line carries the comment",
			src:  "schema: 1\n", path: []string{"ui", "colors", "accent"}, literal: `""`, comment: "accent colour",
			want: "schema: 1\nui:\n  colors:\n    accent: \"\" # accent colour\n",
		},
		{
			name: "an empty flow parent is expanded, its own comment kept",
			src:  "addons:\n  repo:\n    settings: {}  # none\n", path: []string{"addons", "repo", "settings", "columns"}, literal: "[]", comment: "columns of ls",
			want: "addons:\n  repo:\n    settings:  # none\n      columns: [] # columns of ls\n",
		},
		{
			name: "false and {} take a comment too",
			src:  "addons:\n  repo:\n    enabled: true\n", path: []string{"addons", "repo", "commands"}, literal: "{}", comment: "rename commands",
			want: "addons:\n  repo:\n    enabled: true\n    commands: {} # rename commands\n",
		},
		{
			name: "a present key stays byte-identical",
			src:  "ui:\n  theme: mono  # mine\n", path: []string{"ui", "theme"}, literal: `""`, comment: "colour theme",
			want: "ui:\n  theme: mono  # mine\n",
		},
		{
			name: "a present blank key keeps having no comment",
			src:  "ui:\n  theme: \"\"\n", path: []string{"ui", "theme"}, literal: `""`, comment: "colour theme",
			want: "ui:\n  theme: \"\"\n",
		},
		{
			name: "an empty comment adds no #",
			src:  "ui:\n  symbols: ascii\n", path: []string{"ui", "theme"}, literal: `""`, comment: "",
			want: "ui:\n  symbols: ascii\n  theme: \"\"\n",
		},
		{
			name: "a comment with a # and quotes is kept as written",
			src:  "ui: {}\n", path: []string{"ui", "colors", "accent"}, literal: `""`, comment: `ANSI 0-255 or "#rrggbb"`,
			want: "ui:\n  colors:\n    accent: \"\" # ANSI 0-255 or \"#rrggbb\"\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EnsureKeyComment([]byte(tc.src), tc.path, tc.literal, tc.comment)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("output:\n%q\nwant:\n%q", got, tc.want)
			}
			// Ensuring the same key again, with any comment, changes nothing.
			again, err := EnsureKeyComment(got, tc.path, tc.literal, "another comment")
			if err != nil || string(again) != string(got) {
				t.Errorf("second run: %q, %v", again, err)
			}
			// The file still means what the plain EnsureKey would have written.
			plain, err := EnsureKey([]byte(tc.src), tc.path, tc.literal)
			if err != nil {
				t.Fatal(err)
			}
			var a, b Node
			if Unmarshal(plain, &a) != nil || Unmarshal(got, &b) != nil || !sameTree(&a, &b) {
				t.Errorf("the comment changed the tree:\n%s\nvs\n%s", got, plain)
			}
		})
	}

	t.Run("EnsureKey is EnsureKeyComment with no comment", func(t *testing.T) {
		for _, tc := range []struct {
			src     string
			path    []string
			literal string
		}{
			{"", []string{"addons", "repo", "commands"}, "{}"},
			{"schema: 1\naddons: {}\n", []string{"addons", "repo", "settings", "work_root"}, `""`},
			{"addons:\n  repo:\n    settings:\n", []string{"addons", "repo", "settings", "quiet"}, "false"},
		} {
			a, errA := EnsureKey([]byte(tc.src), tc.path, tc.literal)
			b, errB := EnsureKeyComment([]byte(tc.src), tc.path, tc.literal, "")
			if errA != nil || errB != nil || string(a) != string(b) {
				t.Errorf("%v: %q (%v) vs %q (%v)", tc.path, a, errA, b, errB)
			}
		}
	})

	t.Run("a comment that could break the line is refused", func(t *testing.T) {
		src := []byte("ui: {}\n")
		for _, c := range []string{"a\nb", "a\rb", "tab\there", "nul\x00", "esc \x1b[31m", "nel\u0085", "ls\u2028", "ps\u2029", "bom\ufeff", "bad \xff utf8"} {
			if out, err := EnsureKeyComment(src, []string{"ui", "theme"}, `""`, c); err == nil {
				t.Errorf("comment %q accepted: %q", c, out)
			}
			if _, err := EnsurePathComment(nil, []string{"ui", "theme"}, `""`, c); err == nil {
				t.Errorf("EnsurePathComment comment %q accepted", c)
			}
		}
		// The literal and key rules still apply.
		if _, err := EnsureKeyComment(src, []string{"ui", "theme"}, "x", "ok"); err == nil {
			t.Error("a literal outside the allowed set was accepted")
		}
		if _, err := EnsureKeyComment(src, []string{"ui", "a b"}, `""`, "ok"); err == nil {
			t.Error("an unsafe key was accepted")
		}
	})

	t.Run("EnsurePathComment sets the line comment of the inserted key", func(t *testing.T) {
		root, err := UnmarshalNode([]byte("# head\nschema: 1\nui:\n  symbols: ascii\n"))
		if err != nil {
			t.Fatal(err)
		}
		if root, err = EnsurePathComment(root, []string{"ui", "theme"}, `""`, "colour theme"); err != nil {
			t.Fatal(err)
		}
		if root, err = EnsurePathComment(root, []string{"ui", "picker", "max_rows"}, `""`, "rows shown at once"); err != nil {
			t.Fatal(err)
		}
		// A present key keeps its (absent) comment.
		if root, err = EnsurePathComment(root, []string{"ui", "symbols"}, `""`, "ignored"); err != nil {
			t.Fatal(err)
		}
		_, ui, _ := MapLookup(root.Content[0], "ui")
		_, theme, _ := MapLookup(ui, "theme")
		if theme == nil || theme.LineComment != "# colour theme" {
			t.Fatalf("theme node = %+v", theme)
		}
		out, err := Encode(root)
		if err != nil {
			t.Fatal(err)
		}
		want := "# head\nschema: 1\nui:\n  symbols: ascii\n  theme: \"\" # colour theme\n  picker:\n    max_rows: \"\" # rows shown at once\n"
		if string(out) != want {
			t.Errorf("output %q, want %q", out, want)
		}
		// EnsurePath is EnsurePathComment with no comment.
		r1, _ := UnmarshalNode([]byte("ui: {}\n"))
		r2, _ := UnmarshalNode([]byte("ui: {}\n"))
		r1, _ = EnsurePath(r1, []string{"ui", "theme"}, `""`)
		r2, _ = EnsurePathComment(r2, []string{"ui", "theme"}, `""`, "")
		o1, _ := Encode(r1)
		o2, _ := Encode(r2)
		if string(o1) != string(o2) || strings.Contains(string(o2), "#") {
			t.Errorf("EnsurePath %q vs EnsurePathComment %q", o1, o2)
		}
	})
}
