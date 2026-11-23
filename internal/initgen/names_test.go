package initgen

import (
	"reflect"
	"strings"
	"testing"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/pkg/protocol"
)

func exampleAddon() loadedAddon {
	return loadedAddon{
		Name: "example",
		Manifest: protocol.Manifest{
			Protocol: 1,
			Name:     "example",
			Commands: []protocol.Command{{ID: "go", DefaultName: "bm"}},
		},
	}
}

// cfgWith returns the default config with example enabled and the given command
// overrides.
func cfgWith(cmds map[string]string) config.Config {
	cfg := config.Default()
	cfg.Addons = map[string]config.Addon{"example": {Enabled: true, Commands: cmds}}
	return cfg
}

func TestResolveNamesDefault(t *testing.T) {
	specs, entry, warns := resolveNames(cfgWith(nil), []loadedAddon{exampleAddon()}, dialect.Bash)
	if entry != "mw" {
		t.Errorf("entry = %q, want mw", entry)
	}
	want := dialect.FunctionSpec{Name: "bm", Addon: "example", CommandID: "go"}
	if len(specs) != 1 || specs[0] != want {
		t.Errorf("specs = %+v, want [%+v]", specs, want)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v, want none", warns)
	}
}

func TestResolveNamesOverride(t *testing.T) {
	specs, entry, warns := resolveNames(cfgWith(map[string]string{"go": "jump"}), []loadedAddon{exampleAddon()}, dialect.Bash)
	if entry != "mw" {
		t.Errorf("entry = %q, want mw", entry)
	}
	want := dialect.FunctionSpec{Name: "jump", Addon: "example", CommandID: "go"}
	if len(specs) != 1 || specs[0] != want {
		t.Errorf("specs = %+v, want only [%+v] (no bm)", specs, want)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v, want none", warns)
	}
}

func TestResolveNamesCharset(t *testing.T) {
	const wantPath = "addons.example.commands.go"
	for _, bad := range []string{"1x", "a.b", strings.Repeat("a", 33)} {
		t.Run(bad, func(t *testing.T) {
			specs, _, warns := resolveNames(cfgWith(map[string]string{"go": bad}), []loadedAddon{exampleAddon()}, dialect.Bash)
			if len(specs) != 0 {
				t.Errorf("specs = %+v, want none", specs)
			}
			if len(warns) != 1 || warns[0].Path != wantPath {
				t.Errorf("warnings = %+v, want one with Path %q", warns, wantPath)
			}
		})
	}

	ok32 := strings.Repeat("a", 32)
	specs, _, warns := resolveNames(cfgWith(map[string]string{"go": ok32}), []loadedAddon{exampleAddon()}, dialect.Bash)
	if len(specs) != 1 || specs[0].Name != ok32 || len(warns) != 0 {
		t.Errorf("32-character name: specs %+v warnings %+v, want accepted without warning", specs, warns)
	}

	cfg := cfgWith(nil)
	cfg.Core.EntryName = "1ws"
	specs, entry, warns := resolveNames(cfg, []loadedAddon{exampleAddon()}, dialect.Bash)
	if entry != "" {
		t.Errorf("entry = %q, want empty for an invalid entry_name", entry)
	}
	var entryWarns []diag.Warning
	for _, w := range warns {
		if w.Path == "core.entry_name" {
			entryWarns = append(entryWarns, w)
		}
	}
	if len(entryWarns) != 1 {
		t.Errorf("warnings = %+v, want exactly one with Path core.entry_name", warns)
	}
	if len(specs) != 1 || specs[0].Name != "bm" {
		t.Errorf("a bad entry name must not drop add-on functions: specs = %+v", specs)
	}
}

func TestResolveNamesSortedByName(t *testing.T) {
	a := exampleAddon()
	a.Manifest.Commands = []protocol.Command{{ID: "z", DefaultName: "zed"}, {ID: "a", DefaultName: "alpha"}}
	specs, _, _ := resolveNames(cfgWith(nil), []loadedAddon{a}, dialect.Bash)
	if len(specs) != 2 || specs[0].Name != "alpha" || specs[1].Name != "zed" {
		t.Errorf("specs = %+v, want alpha then zed", specs)
	}
}

// addonNamed returns an enabled-style loaded add-on with the given name and one
// command per (id, default name) pair.
func addonNamed(name string, cmds ...protocol.Command) loadedAddon {
	return loadedAddon{
		Name:     name,
		Manifest: protocol.Manifest{Protocol: 1, Name: name, Commands: cmds},
	}
}

// cfgAddons returns the default config with every named add-on enabled and the
// given command overrides (add-on name -> command id -> function name).
func cfgAddons(overrides map[string]map[string]string) config.Config {
	cfg := config.Default()
	cfg.Addons = map[string]config.Addon{}
	for name, cmds := range overrides {
		cfg.Addons[name] = config.Addon{Enabled: true, Commands: cmds}
	}
	return cfg
}

// resolveOverride resolves the example add-on with commands.go set to name.
func resolveOverride(sh dialect.Shell, name string) ([]dialect.FunctionSpec, []diag.Warning) {
	specs, _, warns := resolveNames(cfgWith(map[string]string{"go": name}), []loadedAddon{exampleAddon()}, sh)
	return specs, warns
}

func TestTiersPerShell(t *testing.T) {
	for _, tc := range []struct {
		sh       dialect.Shell
		name     string
		rejected bool
		wantMsg  string
	}{
		{dialect.Zsh, "r", true, `"r" is a zsh builtin`},
		{dialect.Bash, "r", false, ""},
		{dialect.Fish, "r", false, ""},
		{dialect.Fish, "string", true, `"string" is a fish reserved word`},
		{dialect.Bash, "string", false, ""},
		{dialect.Bash, "if", true, `"if" is a bash reserved word`},
		{dialect.Zsh, "if", true, `"if" is a zsh reserved word`},
		{dialect.Fish, "if", true, "reserved word"},
	} {
		t.Run(string(tc.sh)+"/"+tc.name, func(t *testing.T) {
			specs, warns := resolveOverride(tc.sh, tc.name)
			if tc.rejected {
				if len(specs) != 0 {
					t.Fatalf("specs = %+v, want none", specs)
				}
				if len(warns) != 1 || warns[0].Path != "addons.example.commands.go" || !strings.Contains(warns[0].Msg, tc.wantMsg) {
					t.Fatalf("warnings = %+v, want one at addons.example.commands.go containing %q", warns, tc.wantMsg)
				}
				return
			}
			if len(specs) != 1 || specs[0].Name != tc.name || len(warns) != 0 {
				t.Fatalf("specs %+v warnings %+v, want %q accepted without warning", specs, warns, tc.name)
			}
		})
	}
}

// TestTiersPerShellDefault: a manifest default that is a builtin is skipped with a
// warning under the add-on, marked as the manifest default.
func TestTiersPerShellDefault(t *testing.T) {
	a := exampleAddon()
	a.Manifest.Commands = []protocol.Command{{ID: "go", DefaultName: "r"}}
	specs, _, warns := resolveNames(cfgWith(nil), []loadedAddon{a}, dialect.Zsh)
	if len(specs) != 0 {
		t.Fatalf("specs = %+v, want none", specs)
	}
	if len(warns) != 1 || warns[0].Source != "addons.example" || warns[0].Path != "commands.go (manifest default)" {
		t.Fatalf("warnings = %+v, want one at addons.example commands.go (manifest default)", warns)
	}
}

func TestCharset(t *testing.T) {
	for _, bad := range []string{"[", "9lives", "a.b", strings.Repeat("a", 33), "répo", "a b", "-x"} {
		t.Run(bad, func(t *testing.T) {
			specs, warns := resolveOverride(dialect.Bash, bad)
			if len(specs) != 0 || len(warns) != 1 || warns[0].Path != "addons.example.commands.go" {
				t.Fatalf("specs %+v warnings %+v, want rejected with one warning at addons.example.commands.go", specs, warns)
			}
		})
	}
	ok32 := strings.Repeat("a", 32)
	specs, warns := resolveOverride(dialect.Bash, ok32)
	if len(specs) != 1 || specs[0].Name != ok32 || len(warns) != 0 {
		t.Fatalf("32-character name: specs %+v warnings %+v, want accepted", specs, warns)
	}
}

func TestEmptyOverride(t *testing.T) {
	specs, warns := resolveOverride(dialect.Bash, "")
	if len(specs) != 0 {
		t.Fatalf("specs = %+v: the manifest default bm must NOT replace an empty override", specs)
	}
	if len(warns) != 1 || warns[0].Path != "addons.example.commands.go" {
		t.Fatalf("warnings = %+v, want one at addons.example.commands.go", warns)
	}
}

func TestInternalNames(t *testing.T) {
	for _, name := range []string{"my-workspace", "my-workspace-x", "__mw_x"} {
		t.Run(name, func(t *testing.T) {
			specs, warns := resolveOverride(dialect.Bash, name)
			if len(specs) != 0 || len(warns) != 1 || warns[0].Path != "addons.example.commands.go" {
				t.Fatalf("specs %+v warnings %+v, want rejected with one warning at addons.example.commands.go", specs, warns)
			}
		})
	}
	if _, warns := resolveOverride(dialect.Bash, "my-workspace-x"); len(warns) == 1 && !strings.Contains(warns[0].Msg, "internal") {
		t.Errorf("warning %q should say the name is reserved for internals", warns[0].Msg)
	}
	// A name that merely contains the prefix is fine.
	if specs, warns := resolveOverride(dialect.Bash, "x-my-workspace"); len(specs) != 1 || len(warns) != 0 {
		t.Errorf("x-my-workspace: specs %+v warnings %+v, want accepted", specs, warns)
	}
}

func TestDuplicates(t *testing.T) {
	cfg := cfgAddons(map[string]map[string]string{
		"a": {"go": "bm"}, "b": {"go": "bm"}, "c": {"go": "solo"},
	})
	cmd := protocol.Command{ID: "go", DefaultName: "zz"}
	specs, entry, warns := resolveNames(cfg, []loadedAddon{addonNamed("a", cmd), addonNamed("b", cmd), addonNamed("c", cmd)}, dialect.Bash)
	if entry != "mw" {
		t.Errorf("entry = %q, want mw: a duplicate between add-ons must not touch the entry", entry)
	}
	if len(specs) != 1 || specs[0].Name != "solo" {
		t.Fatalf("specs = %+v, want only solo (neither claimant of bm)", specs)
	}
	if len(warns) != 2 {
		t.Fatalf("warnings = %+v, want exactly two (one per claimant)", warns)
	}
	for i, wantPath := range []string{"addons.a.commands.go", "addons.b.commands.go"} {
		w := warns[i]
		if w.Path != wantPath {
			t.Errorf("warning %d Path = %q, want %q", i, w.Path, wantPath)
		}
		for _, p := range []string{"addons.a.commands.go", "addons.b.commands.go"} {
			if !strings.Contains(w.Msg, p) {
				t.Errorf("warning %d %q does not name %s", i, w.Msg, p)
			}
		}
	}
}

func TestEntryCollision(t *testing.T) {
	cfg := cfgWith(nil)
	cfg.Core.EntryName = "bm"
	specs, entry, warns := resolveNames(cfg, []loadedAddon{exampleAddon()}, dialect.Bash)
	if entry != "" || len(specs) != 0 {
		t.Fatalf("entry %q specs %+v, want neither registered", entry, specs)
	}
	if len(warns) != 2 {
		t.Fatalf("warnings = %+v, want two", warns)
	}
	for i, w := range warns {
		for _, p := range []string{"core.entry_name", "addons.example.commands.go"} {
			if !strings.Contains(w.Msg, p) {
				t.Errorf("warning %d %q does not name %s", i, w.Msg, p)
			}
		}
	}
}

// TestOrderIndependence: results never depend on add-on order or map order.
func TestOrderIndependence(t *testing.T) {
	cmd := protocol.Command{ID: "go", DefaultName: "zz"}
	cfg := cfgAddons(map[string]map[string]string{
		"a": {"go": "bm"}, "b": {"go": "bm"}, "c": {"go": "solo"}, "d": {"go": "r"}, "e": {"go": "my-workspace-x"},
	})
	base := []loadedAddon{addonNamed("a", cmd), addonNamed("b", cmd), addonNamed("c", cmd), addonNamed("d", cmd), addonNamed("e", cmd)}
	wantSpecs, wantEntry, wantWarns := resolveNames(cfg, base, dialect.Zsh)
	if len(wantSpecs) != 1 || wantSpecs[0].Name != "solo" {
		t.Fatalf("specs = %+v, want only solo", wantSpecs)
	}
	for _, perm := range [][]int{{4, 3, 2, 1, 0}, {1, 0, 3, 2, 4}, {2, 4, 0, 3, 1}, {3, 1, 4, 0, 2}, {0, 2, 4, 1, 3}} {
		shuffled := make([]loadedAddon, len(base))
		for i, j := range perm {
			shuffled[i] = base[j]
		}
		specs, entry, warns := resolveNames(cfg, shuffled, dialect.Zsh)
		if !reflect.DeepEqual(specs, wantSpecs) || entry != wantEntry || !reflect.DeepEqual(warns, wantWarns) {
			t.Errorf("permutation %v changed the result:\nspecs  %+v vs %+v\nwarns  %+v vs %+v", perm, specs, wantSpecs, warns, wantWarns)
		}
	}
}

// TestResolveNamesPathBinary (D-07): a name equal to a PATH binary registers with
// no warning; resolveNames does no PATH scanning.
func TestResolveNamesPathBinary(t *testing.T) {
	for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
		specs, warns := resolveOverride(sh, "kubectl")
		if len(specs) != 1 || specs[0].Name != "kubectl" || len(warns) != 0 {
			t.Errorf("%s: specs %+v warnings %+v, want kubectl accepted without warning", sh, specs, warns)
		}
	}
}

// TestResolvedNames: the names run hands an add-on are the ones init defines.
func TestResolvedNames(t *testing.T) {
	m := exampleAddon().Manifest
	t.Run("default when the key is absent", func(t *testing.T) {
		got := ResolvedNames(cfgWith(nil), "example", m, dialect.Bash)
		if !reflect.DeepEqual(got, map[string]string{"go": "bm"}) {
			t.Errorf("got %v", got)
		}
	})
	t.Run("override wins", func(t *testing.T) {
		got := ResolvedNames(cfgWith(map[string]string{"go": "go2"}), "example", m, dialect.Fish)
		if !reflect.DeepEqual(got, map[string]string{"go": "go2"}) {
			t.Errorf("got %v", got)
		}
	})
	t.Run("a builtin of one shell only", func(t *testing.T) {
		cfg := cfgWith(map[string]string{"go": "r"})
		if got := ResolvedNames(cfg, "example", m, dialect.Bash); got["go"] != "r" {
			t.Errorf("bash: got %v, want r", got)
		}
		if got := ResolvedNames(cfg, "example", m, dialect.Zsh); len(got) != 0 {
			t.Errorf("zsh: got %v, want the zsh builtin r left out", got)
		}
	})
	t.Run("invalid charset is left out in every shell", func(t *testing.T) {
		for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
			if got := ResolvedNames(cfgWith(map[string]string{"go": "a b"}), "example", m, sh); len(got) != 0 {
				t.Errorf("%s: got %v, want none", sh, got)
			}
		}
	})
}

// TestCheckName (D-12): a proposed name is refused for the reason a shell, the
// entry function, another add-on or the add-on itself would give, and the message
// names the shell where one applies.
func TestCheckName(t *testing.T) {
	other := LoadedAddon{Name: "example", Manifest: protocol.Manifest{
		Protocol: 1, Name: "example", Commands: []protocol.Command{{ID: "go", DefaultName: "bm"}},
	}}
	cfg := cfgAddons(map[string]map[string]string{"repo": {"repo": "rp", "jump": "rj"}, "example": nil})

	for _, tc := range []struct {
		name  string
		sh    dialect.Shell
		id    string
		other []LoadedAddon
		want  string // substring of the message, "" for usable
	}{
		{"rp", dialect.Bash, "repo", []LoadedAddon{other}, ""},
		{"rp", dialect.Zsh, "repo", []LoadedAddon{other}, ""},
		{"rp", dialect.Fish, "repo", []LoadedAddon{other}, ""},
		{"mw", dialect.Bash, "repo", nil, `"mw" is the entry function name`},
		{"bm", dialect.Fish, "repo", []LoadedAddon{other}, `"bm" is already a function of add-on example (command go)`},
		{"rj", dialect.Bash, "jump", nil, ""},
		{"rj", dialect.Bash, "other", nil, `"rj" is already the name of command jump of add-on repo`},
		{"if", dialect.Bash, "repo", nil, `"if" is a bash reserved word`},
		{"r", dialect.Zsh, "repo", nil, `"r" is a zsh builtin`},
		{"r", dialect.Bash, "repo", nil, ""},
		{"__mw_x", dialect.Bash, "repo", nil, "not a valid function name"}, // refused by the charset before the internals tier
		{"my-workspace-x", dialect.Fish, "repo", nil, "reserved for my-workspace internals"},
		{"9lives", dialect.Bash, "repo", nil, "not a valid function name"},
		{"", dialect.Bash, "repo", nil, "not a valid function name"},
	} {
		got := CheckName(cfg, tc.other, "repo", tc.id, tc.name, tc.sh)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("CheckName(%q, %s, id %s) = %q, want %q", tc.name, tc.sh, tc.id, got, tc.want)
		}
	}
}

// TestCheckNameSkipsOwnAddon: the add-on being changed is not "another add-on",
// so keeping its own name is not a clash even if it is in others.
func TestCheckNameSkipsOwnAddon(t *testing.T) {
	cfg := cfgAddons(map[string]map[string]string{"example": nil})
	if got := CheckName(cfg, []LoadedAddon{{Name: "example", Manifest: exampleAddon().Manifest}}, "example", "go", "bm", dialect.Bash); got != "" {
		t.Errorf("own add-on name refused: %q", got)
	}
}

// TestCheckNameAgreesWithInit: a name CheckName accepts for the charset, internal
// and shell tiers is a name init defines, and the other way round.
func TestCheckNameAgreesWithInit(t *testing.T) {
	for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
		for _, name := range []string{"r", "if", "function", "alias", "rp", "go", "end", "status", "__mw_x", "mw"} {
			cfg := cfgWith(map[string]string{"go": name})
			cfg.Core.EntryName = "other-entry"
			inInit := ResolvedNames(cfg, "example", exampleAddon().Manifest, sh)["go"] == name
			ok := CheckName(cfg, nil, "example", "go", name, sh) == ""
			if inInit != ok {
				t.Errorf("%s %q: init defines it = %v, CheckName accepts it = %v", sh, name, inInit, ok)
			}
		}
	}
}
