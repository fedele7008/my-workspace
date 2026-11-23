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
