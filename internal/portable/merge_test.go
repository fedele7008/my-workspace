package portable

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// TestMergeConfig pins the rules a user relies on when importing onto a machine
// that already has a config.yaml (D-13, CONF-04): leaves the target lacks are
// added, equal leaves stay, a different value keeps the target's and is named by
// key path only, and nothing the target has is rewritten.
func TestMergeConfig(t *testing.T) {
	const bundle = "schema: 1\ncore:\n  addon_timeout: 3s\naddons:\n  repo:\n    enabled: true\n    commands: [a, b]\n    settings:\n      x: \"1\"\n"
	cases := []struct {
		name, existing, incoming string
		added, kept              []string
		same                     int
		written                  bool
		contains, lacks          []string
		same_bytes               bool
	}{
		{
			name: "empty target takes the bundle as it is", existing: "", incoming: bundle, written: true,
			contains: []string{bundle},
		},
		{
			name: "whitespace-only target counts as empty", existing: "\n  \n", incoming: bundle, written: true,
			contains: []string{bundle},
		},
		{
			name:     "nested leaf is appended under the existing mapping",
			existing: "schema: 1\naddons:\n  repo:\n    enabled: true\n    commands: [a, b]\n    settings:\n      y: \"2\"\ncore:\n  addon_timeout: 3s\n",
			incoming: bundle, added: []string{"addons.repo.settings.x"}, same: 4, written: true,
			contains: []string{"y: \"2\"", "x: \"1\""},
		},
		{
			name:     "a whole absent section is added by its top path",
			existing: "schema: 1\ncore:\n  addon_timeout: 3s\naddons:\n  repo:\n    enabled: true\n    commands: [a, b]\n",
			incoming: bundle, added: []string{"addons.repo.settings"}, same: 4, written: true,
			contains: []string{"settings:", "x: \"1\""},
		},
		{
			name:     "empty flow mapping gains children as a block",
			existing: "schema: 1\naddons: {}\n",
			incoming: "schema: 1\naddons:\n  repo:\n    enabled: true\n", added: []string{"addons.repo"}, same: 1, written: true,
			contains: []string{"addons:\n  repo:\n    enabled: true"}, lacks: []string{"{"},
		},
		{
			name:     "a null value is filled",
			existing: "schema: 1\naddons:\n  repo:\n    enabled: true\n    settings:\n",
			incoming: bundle, added: []string{"core", "addons.repo.commands", "addons.repo.settings"}, same: 2, written: true,
			contains: []string{"addon_timeout: 3s", "x: \"1\""},
		},
		{
			name:     "equal scalars are the same and change nothing",
			existing: "# mine\nschema: 1\ncore:\n  addon_timeout: 3s\naddons:\n  repo:\n    enabled: true\n    commands: [a, b]\n    settings:\n      x: \"1\"\n",
			incoming: bundle, same: 5, same_bytes: true,
		},
		{
			name:     "a different scalar keeps the target's value",
			existing: "schema: 1\ncore:\n  addon_timeout: 5s\naddons:\n  repo:\n    enabled: false\n    commands: [a, b]\n    settings:\n      x: \"1\"\n",
			incoming: bundle, kept: []string{"core.addon_timeout", "addons.repo.enabled"}, same: 3, same_bytes: true,
		},
		{
			name:     "a different list is kept as a whole",
			existing: "schema: 1\ncore:\n  addon_timeout: 3s\naddons:\n  repo:\n    enabled: true\n    commands: [a]\n    settings:\n      x: \"1\"\n",
			incoming: bundle, kept: []string{"addons.repo.commands"}, same: 4, same_bytes: true,
		},
		{
			name:     "a plain value against a section is kept",
			existing: "schema: 1\ncore: off\naddons:\n  repo:\n    enabled: true\n    commands: [a, b]\n    settings:\n      x: \"1\"\n",
			incoming: bundle, kept: []string{"core"}, same: 4, same_bytes: true,
		},
		{
			name:     "comments and scalar spelling survive an add",
			existing: "# head of mine\nschema: 1 # the schema\ncore:\n  # my timeout\n  addon_timeout: 5s\naddons:\n  repo:\n    enabled: true\n    settings:\n      version: 7.10\n",
			incoming: "schema: 1\naddons:\n  repo:\n    settings:\n      extra: yes-please\n",
			added:    []string{"addons.repo.settings.extra"}, same: 1, written: true,
			contains: []string{"# head of mine", "# the schema", "# my timeout", "addon_timeout: 5s", "version: 7.10\n", "extra: yes-please"},
		},
		{
			name:     "the bundle's comment on an added section comes along",
			existing: "schema: 1\n",
			incoming: "schema: 1\n# the repo add-on\naddons:\n  repo:\n    enabled: true\n", added: []string{"addons"}, same: 1, written: true,
			contains: []string{"# the repo add-on", "enabled: true"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			existing := []byte(tc.existing)
			got, rep, err := MergeConfig(existing, []byte(tc.incoming))
			if err != nil {
				t.Fatalf("MergeConfig: %v", err)
			}
			if rep.Written != tc.written {
				t.Errorf("Written = %v, want %v", rep.Written, tc.written)
			}
			if !reflect.DeepEqual(rep.Added, tc.added) && (len(rep.Added) != 0 || len(tc.added) != 0) {
				t.Errorf("Added = %v, want %v", rep.Added, tc.added)
			}
			if !reflect.DeepEqual(rep.Kept, tc.kept) && (len(rep.Kept) != 0 || len(tc.kept) != 0) {
				t.Errorf("Kept = %v, want %v", rep.Kept, tc.kept)
			}
			if tc.existing != "" && strings.TrimSpace(tc.existing) != "" && rep.Same != tc.same {
				t.Errorf("Same = %d, want %d", rep.Same, tc.same)
			}
			for _, w := range tc.contains {
				if !strings.Contains(string(got), w) {
					t.Errorf("result lacks %q:\n%s", w, got)
				}
			}
			for _, w := range tc.lacks {
				if strings.Contains(string(got), w) {
					t.Errorf("result holds %q:\n%s", w, got)
				}
			}
			if tc.same_bytes && !bytes.Equal(got, existing) {
				t.Errorf("a merge that adds nothing changed the bytes:\n%s", got)
			}
		})
	}
}

// TestMergeConfigNeverRewritesExisting: whatever the bundle says, every key and
// value the target had is still there, in its order, after a merge that adds.
func TestMergeConfigNeverRewritesExisting(t *testing.T) {
	existing := "schema: 1\ncore:\n  entry_name: go\n  addon_timeout: 9s\naddons:\n  repo:\n    enabled: false\n"
	incoming := "schema: 1\ncore:\n  entry_name: mw\n  addon_timeout: 1s\nextra: 1\naddons:\n  repo:\n    enabled: true\n    commands: {a: b}\n"
	got, rep, err := MergeConfig([]byte(existing), []byte(incoming))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Kept, []string{"core.entry_name", "core.addon_timeout", "addons.repo.enabled"}) {
		t.Errorf("Kept = %v", rep.Kept)
	}
	if !reflect.DeepEqual(rep.Added, []string{"extra", "addons.repo.commands"}) {
		t.Errorf("Added = %v", rep.Added)
	}
	out := string(got)
	for _, own := range []string{"entry_name: go", "addon_timeout: 9s", "enabled: false"} {
		if !strings.Contains(out, own) {
			t.Errorf("the target's %q is gone:\n%s", own, out)
		}
	}
	for _, theirs := range []string{"entry_name: mw", "addon_timeout: 1s", "enabled: true"} {
		if strings.Contains(out, theirs) {
			t.Errorf("the bundle's %q overwrote the target:\n%s", theirs, out)
		}
	}
	if strings.Index(out, "entry_name") > strings.Index(out, "addon_timeout") || strings.Index(out, "core:") > strings.Index(out, "addons:") {
		t.Errorf("the target's order changed:\n%s", out)
	}
	// Merging the result again is a no-op: this is what makes a second import quiet.
	again, rep2, err := MergeConfig(got, []byte(incoming))
	if err != nil || rep2.Written || !bytes.Equal(again, got) {
		t.Errorf("second merge: written %v, err %v, changed %v", rep2.Written, err, !bytes.Equal(again, got))
	}
}

func TestMergeConfigErrors(t *testing.T) {
	for _, tc := range []struct{ name, existing, incoming, want string }{
		{"newer incoming schema", "schema: 1\n", "schema: 2\n", "schema 2, newer than this my-workspace"},
		{"incoming top level is a list", "schema: 1\n", "- a\n- b\n", "bundle config.yaml: the top level must be a mapping"},
		{"existing top level is a list", "- a\n", "schema: 1\n", "config.yaml: the top level must be a mapping"},
		{"incoming does not parse", "schema: 1\n", "a: [unclosed\n", "bundle config.yaml:"},
		{"existing does not parse", "a: [unclosed\n", "schema: 1\n", "config.yaml:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, rep, err := MergeConfig([]byte(tc.existing), []byte(tc.incoming))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
			if got != nil || rep.Written {
				t.Errorf("an error came with a result: %q %+v", got, rep)
			}
		})
	}
}

// TestMergeConfigNilExisting: no file at all is the bundle's bytes, with nothing
// listed as added (the caller says "written from the bundle").
func TestMergeConfigNilExisting(t *testing.T) {
	in := []byte("schema: 1\n# note\ncore: {}\n")
	got, rep, err := MergeConfig(nil, in)
	if err != nil || !bytes.Equal(got, in) || !rep.Written || len(rep.Added) != 0 {
		t.Errorf("MergeConfig(nil) = %q, %+v, %v", got, rep, err)
	}
}

// TestMergeConfigBlankIsUnset: after D-30 config files carry every known key,
// blank when unset. A blank means unset on both sides of an import: an existing
// blank is filled by the bundle's value (reported Added, the key's comment
// kept), and an incoming blank never overwrites a value nor shows up as a kept
// difference (T-04.4-20).
func TestMergeConfigBlankIsUnset(t *testing.T) {
	cases := []struct {
		name, existing, incoming string
		added, kept              []string
		same                     int
		contains, lacks          []string
		sameBytes                bool
	}{
		{
			name:     "an existing blank scalar takes the incoming value",
			existing: "schema: 1\nui:\n  theme: \"\" # colour theme\n",
			incoming: "schema: 1\nui:\n  theme: dark\n",
			added:    []string{"ui.theme"}, same: 1,
			contains: []string{"theme: dark # colour theme"}, lacks: []string{`theme: ""`},
		},
		{
			name:     "an incoming blank never overwrites and is not kept",
			existing: "schema: 1\nui:\n  theme: dark\n",
			incoming: "schema: 1\nui:\n  theme: \"\"\n",
			same:     2, sameBytes: true,
		},
		{
			name:     "single-quoted blanks count too",
			existing: "schema: 1\nui:\n  theme: ''\n  symbols: ascii\n",
			incoming: "schema: 1\nui:\n  theme: mono\n  symbols: ''\n",
			added:    []string{"ui.theme"}, same: 2,
			contains: []string{"theme: mono", "symbols: ascii"},
		},
		{
			name:     "a blank add-on setting is filled",
			existing: "schema: 1\naddons:\n  example:\n    enabled: true\n    settings:\n      label: \"\"\n",
			incoming: "schema: 1\naddons:\n  example:\n    enabled: true\n    settings:\n      label: hi\n",
			added:    []string{"addons.example.settings.label"}, same: 2,
			contains: []string{"label: hi"},
		},
		{
			name:     "an existing empty flow list is filled by an incoming list",
			existing: "schema: 1\naddons:\n  repo:\n    settings:\n      columns: [] # columns of ls\n",
			incoming: "schema: 1\naddons:\n  repo:\n    settings:\n      columns: [alias, path]\n",
			added:    []string{"addons.repo.settings.columns"}, same: 1,
			contains: []string{"alias", "path", "# columns of ls"}, lacks: []string{"columns: []"},
		},
		// B-WR-04: a blank filled with a block list or mapping keeps the key's
		// comment on the key's own line (yaml.v3 writes a block value's line
		// comment nowhere, so it moves to the key).
		{
			name:     "an existing empty flow list filled by an incoming block list keeps its comment",
			existing: "schema: 1\naddons:\n  repo:\n    settings:\n      columns: [] # which columns\n",
			incoming: "schema: 1\naddons:\n  repo:\n    settings:\n      columns:\n        - a\n        - b\n",
			added:    []string{"addons.repo.settings.columns"}, same: 1,
			contains: []string{"columns: # which columns\n", "- a", "- b"},
		},
		{
			name:     "an existing empty mapping filled by an incoming block mapping keeps its comment",
			existing: "schema: 1\naddons:\n  repo:\n    commands: {} # command names\n",
			incoming: "schema: 1\naddons:\n  repo:\n    commands:\n      go: bm\n",
			added:    []string{"addons.repo.commands.go"}, same: 1,
			contains: []string{"commands: # command names\n", "go: bm"},
		},
		{
			name:     "a null with a comment filled by a scalar keeps the comment on its line",
			existing: "schema: 1\nui:\n  theme: # colour theme\n",
			incoming: "schema: 1\nui:\n  theme: dark\n",
			added:    []string{"ui.theme"}, same: 1,
			contains: []string{"theme: dark # colour theme\n"},
		},
		{
			name:     "an existing empty flow mapping is filled by an incoming scalar",
			existing: "schema: 1\naddons:\n  repo:\n    commands: {}\n",
			incoming: "schema: 1\naddons:\n  repo:\n    commands: none\n",
			added:    []string{"addons.repo.commands"}, same: 1,
			contains: []string{"commands: none"},
		},
		{
			name:     "incoming empty list, mapping and null never overwrite",
			existing: "schema: 1\naddons:\n  repo:\n    commands: {go: bm}\n    settings:\n      columns: [alias]\n      root: ~/code\n",
			incoming: "schema: 1\naddons:\n  repo:\n    commands: {}\n    settings:\n      columns: []\n      root:\n",
			// An empty incoming mapping against a mapping is walked like any other
			// and has no leaves to count: schema, columns and root are the three.
			same: 3, sameBytes: true,
		},
		{
			name:     "blank on both sides changes nothing",
			existing: "schema: 1\nui:\n  theme: \"\"\n  colors:\n    accent: \"\"\n",
			incoming: "schema: 1\nui:\n  theme: \"\"\n  colors:\n    accent: []\n",
			same:     3, sameBytes: true,
		},
		{
			name:     "a filled starter imported onto values: nothing kept, nothing written",
			existing: "schema: 1\nui:\n  theme: mono\n  symbols: ascii\n  picker:\n    max_rows: 20\n",
			incoming: "schema: 1\nui:\n  theme: \"\" # colour theme\n  symbols: \"\" # message symbols\n" +
				"  picker:\n    max_rows: \"\" # rows shown at once\n    layout: \"\" # inline or fullscreen\n",
			added: []string{"ui.picker.layout"}, same: 4,
			contains: []string{"theme: mono", "symbols: ascii", "max_rows: 20", "layout: \"\""},
		},
		{
			name:     "a different non-blank value is still kept",
			existing: "schema: 1\nui:\n  theme: mono\n",
			incoming: "schema: 1\nui:\n  theme: dark\n",
			kept:     []string{"ui.theme"}, same: 1, sameBytes: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			existing := []byte(tc.existing)
			got, rep, err := MergeConfig(existing, []byte(tc.incoming))
			if err != nil {
				t.Fatalf("MergeConfig: %v", err)
			}
			if !reflect.DeepEqual(rep.Added, tc.added) && (len(rep.Added) != 0 || len(tc.added) != 0) {
				t.Errorf("Added = %v, want %v", rep.Added, tc.added)
			}
			if !reflect.DeepEqual(rep.Kept, tc.kept) && (len(rep.Kept) != 0 || len(tc.kept) != 0) {
				t.Errorf("Kept = %v, want %v", rep.Kept, tc.kept)
			}
			if rep.Same != tc.same {
				t.Errorf("Same = %d, want %d", rep.Same, tc.same)
			}
			if rep.Written != (len(tc.added) > 0) {
				t.Errorf("Written = %v with Added %v", rep.Written, rep.Added)
			}
			for _, w := range tc.contains {
				if !strings.Contains(string(got), w) {
					t.Errorf("result lacks %q:\n%s", w, got)
				}
			}
			for _, w := range tc.lacks {
				if strings.Contains(string(got), w) {
					t.Errorf("result holds %q:\n%s", w, got)
				}
			}
			if tc.sameBytes && !bytes.Equal(got, existing) {
				t.Errorf("a merge that adds nothing changed the bytes:\n%s", got)
			}
			// Importing the same bundle again is quiet.
			again, rep2, err := MergeConfig(got, []byte(tc.incoming))
			if err != nil || rep2.Written || len(rep2.Added) != 0 || !bytes.Equal(again, got) {
				t.Errorf("second merge: %+v, %v", rep2, err)
			}
		})
	}
}

// TestMergeConfigFailClosedTravels (C-CR-03): the fail_closed mark addons
// enable writes into config.yaml reaches the new machine with the bundle,
// also into a config.yaml that already enables the add-on, so its first
// shell start refuses kubectl before kube has ever loaded there.
func TestMergeConfigFailClosedTravels(t *testing.T) {
	const bundle = "schema: 1\naddons:\n  kube:\n    enabled: true\n    wraps:\n      kubectl:\n        mode: override\n        original: kubectl-ordinary\n        fail_closed: true\n"
	for _, existing := range []string{
		"",
		"schema: 1\naddons:\n  kube:\n    enabled: true\n",
		"schema: 1\naddons:\n  kube:\n    enabled: true\n    wraps:\n      kubectl:\n        mode: override\n",
	} {
		out, _, err := MergeConfig([]byte(existing), []byte(bundle))
		if err != nil {
			t.Fatalf("merge onto %q: %v", existing, err)
		}
		if !strings.Contains(string(out), "fail_closed: true") {
			t.Errorf("merge onto %q lost the mark:\n%s", existing, out)
		}
	}
}
