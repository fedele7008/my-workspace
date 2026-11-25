package initgen

import (
	"reflect"
	"sort"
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

// rbtLike is an add-on shaped like rbt: a command "rbt" that wraps the real rbt
// and a plain command "review".
func rbtLike() loadedAddon {
	a := addonNamed("rbt",
		protocol.Command{ID: "rbt", DefaultName: "rbt-x"},
		protocol.Command{ID: "review", DefaultName: "review"})
	a.Manifest.Wraps = []protocol.Wrap{{Command: "rbt"}}
	return a
}

func strp(s string) *string { return &s }

// cfgWrap returns the default config with the rbt add-on enabled, the given
// command overrides and the wrap config of the wrapped command rbt.
func cfgWrap(cmds map[string]string, w *config.Wrap) config.Config {
	cfg := config.Default()
	a := config.Addon{Enabled: true, Commands: cmds}
	if w != nil {
		a.Wraps = map[string]config.Wrap{"rbt": *w}
	}
	cfg.Addons = map[string]config.Addon{"rbt": a}
	return cfg
}

// specKinds maps each resolved function name to its kind.
func specKinds(specs []dialect.FunctionSpec) map[string]dialect.FuncKind {
	out := map[string]dialect.FuncKind{}
	for _, s := range specs {
		out[s.Name] = s.Kind
	}
	return out
}

func warnPaths(warns []diag.Warning) []string {
	var out []string
	for _, w := range warns {
		out = append(out, w.Path)
	}
	return out
}

// TestWrapModeDefaults (D-28): no wraps key is override mode; side-by-side
// claims <cmd>-enhanced only, so neither rbt nor an escape hatch is defined.
func TestWrapModeDefaults(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.Config
		want map[string]dialect.FuncKind
	}{
		{"no wraps key", cfgWrap(nil, nil), map[string]dialect.FuncKind{"rbt": dialect.KindWrap, "rbt-ordinary": dialect.KindOriginal, "review": dialect.KindFunction}},
		{"mode override", cfgWrap(nil, &config.Wrap{Mode: strp("override")}), map[string]dialect.FuncKind{"rbt": dialect.KindWrap, "rbt-ordinary": dialect.KindOriginal, "review": dialect.KindFunction}},
		{"mode absent, original set", cfgWrap(nil, &config.Wrap{Original: strp("rbt-plain")}), map[string]dialect.FuncKind{"rbt": dialect.KindWrap, "rbt-plain": dialect.KindOriginal, "review": dialect.KindFunction}},
		{"side by side", cfgWrap(nil, &config.Wrap{Mode: strp("side-by-side")}), map[string]dialect.FuncKind{"rbt-enhanced": dialect.KindWrap, "review": dialect.KindFunction}},
		{"side by side ignores original", cfgWrap(nil, &config.Wrap{Mode: strp("side-by-side"), Original: strp("rbt-plain")}), map[string]dialect.FuncKind{"rbt-enhanced": dialect.KindWrap, "review": dialect.KindFunction}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
				specs, _, warns := resolveNames(tc.cfg, []loadedAddon{rbtLike()}, sh)
				if got := specKinds(specs); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("%s: functions = %v, want %v", sh, got, tc.want)
				}
				if len(warns) != 0 {
					t.Errorf("%s: warnings = %+v, want none", sh, warns)
				}
			}
		})
	}
}

// TestWrapNamesConfigured: commands.rbt renames the wrapper, wraps.rbt.original
// renames the escape hatch; ResolvedNames and WrapNames agree (the invariant of
// the assumption-delta decision).
func TestWrapNamesConfigured(t *testing.T) {
	cfg := cfgWrap(map[string]string{"rbt": "rr"}, &config.Wrap{Original: strp("rbt-plain")})
	specs, _, warns := resolveNames(cfg, []loadedAddon{rbtLike()}, dialect.Bash)
	want := map[string]dialect.FuncKind{"rr": dialect.KindWrap, "rbt-plain": dialect.KindOriginal, "review": dialect.KindFunction}
	if got := specKinds(specs); !reflect.DeepEqual(got, want) || len(warns) != 0 {
		t.Fatalf("functions = %v warnings = %+v, want %v", got, warns, want)
	}
	m := rbtLike().Manifest
	if got := ResolvedNames(cfg, "rbt", m, dialect.Bash)["rbt"]; got != "rr" {
		t.Errorf("ResolvedNames[rbt] = %q, want rr", got)
	}
	wn := WrapNames(cfg, "rbt", m)
	if len(wn) != 1 || wn[0].Command != "rbt" || wn[0].Mode != "override" || wn[0].Wrapper != "rr" || wn[0].Original != "rbt-plain" ||
		wn[0].WrapperPath != "addons.rbt.commands.rbt" || wn[0].OriginalPath != "addons.rbt.wraps.rbt.original" {
		t.Errorf("WrapNames = %+v", wn)
	}
	for _, c := range claimants(cfg, []loadedAddon{rbtLike()}) {
		if c.name == "rbt-plain" && (c.source != "config.yaml" || c.path != "addons.rbt.wraps.rbt.original" || c.isDefault) {
			t.Errorf("escape-hatch claimant = %+v, want a config.yaml override", c)
		}
	}

	sbs := cfgWrap(nil, &config.Wrap{Mode: strp("side-by-side")})
	wn = WrapNames(sbs, "rbt", m)
	if len(wn) != 1 || wn[0].Mode != "side-by-side" || wn[0].Wrapper != "rbt-enhanced" || wn[0].Original != "" {
		t.Errorf("side-by-side WrapNames = %+v, want rbt-enhanced and no escape hatch", wn)
	}
	if got := ResolvedNames(sbs, "rbt", m, dialect.Bash)["rbt"]; got != "rbt-enhanced" {
		t.Errorf("side-by-side ResolvedNames[rbt] = %q, want rbt-enhanced", got)
	}
}

// TestWrapOriginalEmpty (edge WRAP-01/empty): a written empty original is
// invalid, defines no escape hatch and is not read as the default; the wrapper is
// still defined.
func TestWrapOriginalEmpty(t *testing.T) {
	specs, _, warns := resolveNames(cfgWrap(nil, &config.Wrap{Original: strp("")}), []loadedAddon{rbtLike()}, dialect.Bash)
	want := map[string]dialect.FuncKind{"rbt": dialect.KindWrap, "review": dialect.KindFunction}
	if got := specKinds(specs); !reflect.DeepEqual(got, want) {
		t.Fatalf("functions = %v, want %v (no rbt-ordinary)", got, want)
	}
	if len(warns) != 1 || warns[0].Source != "config.yaml" || warns[0].Path != "addons.rbt.wraps.rbt.original" || !strings.Contains(warns[0].Msg, "empty name; function skipped") {
		t.Fatalf("warnings = %+v, want one empty-name warning at addons.rbt.wraps.rbt.original", warns)
	}
}

// TestWrapModeUnknown (edge WRAP-02/empty): an unknown or empty mode skips the
// whole wrap and nothing else; config.yaml already warned, so init stays quiet.
func TestWrapModeUnknown(t *testing.T) {
	for _, mode := range []string{"sideways", ""} {
		t.Run("mode "+mode, func(t *testing.T) {
			cfg := cfgWrap(map[string]string{"rbt": "rr"}, &config.Wrap{Mode: strp(mode), Original: strp("rbt-plain")})
			for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
				specs, _, warns := resolveNames(cfg, []loadedAddon{rbtLike()}, sh)
				want := map[string]dialect.FuncKind{"review": dialect.KindFunction}
				if got := specKinds(specs); !reflect.DeepEqual(got, want) {
					t.Errorf("%s: functions = %v, want only review", sh, got)
				}
				if len(warns) != 0 {
					t.Errorf("%s: warnings = %+v, want none", sh, warns)
				}
			}
			m := rbtLike().Manifest
			if got := WrapNames(cfg, "rbt", m); len(got) != 0 {
				t.Errorf("WrapNames = %+v, want none for a skipped wrap", got)
			}
			if got := ResolvedNames(cfg, "rbt", m, dialect.Bash); !reflect.DeepEqual(got, map[string]string{"review": "review"}) {
				t.Errorf("ResolvedNames = %v, want only review", got)
			}
		})
	}
}

// TestWrapClaimsCollide (edge WRAP-01/adjacency): a wrapper or escape-hatch name
// that another claim also uses is dropped for every claimant with one warning that
// lists both config paths.
func TestWrapClaimsCollide(t *testing.T) {
	other := func(cmdDefault string) loadedAddon {
		return addonNamed("other", protocol.Command{ID: "x", DefaultName: cmdDefault})
	}
	for _, tc := range []struct {
		name       string
		cfg        config.Config
		addons     []loadedAddon
		wantFuncs  map[string]dialect.FuncKind
		wantPaths  []string
		wantInMsgs []string
	}{
		{
			name:       "escape hatch equals another add-on's function",
			cfg:        cfgWrap(nil, nil),
			addons:     []loadedAddon{rbtLike(), other("rbt-ordinary")},
			wantFuncs:  map[string]dialect.FuncKind{"rbt": dialect.KindWrap, "review": dialect.KindFunction},
			wantPaths:  []string{"wraps.rbt.original (default)", "commands.x (manifest default)"},
			wantInMsgs: []string{"addons.rbt.wraps.rbt.original", "addons.other.commands.x"},
		},
		{
			name:       "wrapper equals the entry name",
			cfg:        func() config.Config { c := cfgWrap(nil, nil); c.Core.EntryName = "rbt"; return c }(),
			addons:     []loadedAddon{rbtLike()},
			wantFuncs:  map[string]dialect.FuncKind{"rbt-ordinary": dialect.KindOriginal, "review": dialect.KindFunction},
			wantPaths:  []string{"core.entry_name", "commands.rbt (manifest default)"},
			wantInMsgs: []string{"core.entry_name", "addons.rbt.commands.rbt"},
		},
		{
			name:       "escape hatch equals the wrapper of the same wrap",
			cfg:        cfgWrap(map[string]string{"rbt": "same"}, &config.Wrap{Original: strp("same")}),
			addons:     []loadedAddon{rbtLike()},
			wantFuncs:  map[string]dialect.FuncKind{"review": dialect.KindFunction},
			wantPaths:  []string{"addons.rbt.commands.rbt", "addons.rbt.wraps.rbt.original"},
			wantInMsgs: []string{"addons.rbt.commands.rbt", "addons.rbt.wraps.rbt.original"},
		},
		{
			name:       "side-by-side wrapper equals another add-on's function",
			cfg:        cfgWrap(nil, &config.Wrap{Mode: strp("side-by-side")}),
			addons:     []loadedAddon{rbtLike(), other("rbt-enhanced")},
			wantFuncs:  map[string]dialect.FuncKind{"review": dialect.KindFunction},
			wantPaths:  []string{"commands.rbt (manifest default)", "commands.x (manifest default)"},
			wantInMsgs: []string{"addons.rbt.commands.rbt", "addons.other.commands.x"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specs, _, warns := resolveNames(tc.cfg, tc.addons, dialect.Bash)
			if got := specKinds(specs); !reflect.DeepEqual(got, tc.wantFuncs) {
				t.Errorf("functions = %v, want %v", got, tc.wantFuncs)
			}
			if len(warns) != 2 {
				t.Fatalf("warnings = %+v, want exactly two (one per claimant)", warns)
			}
			gotPaths := warnPaths(warns)
			sort.Strings(gotPaths)
			wantPaths := append([]string(nil), tc.wantPaths...)
			sort.Strings(wantPaths)
			if !reflect.DeepEqual(gotPaths, wantPaths) {
				t.Errorf("warning paths = %v, want %v", gotPaths, wantPaths)
			}
			for _, w := range warns {
				for _, p := range tc.wantInMsgs {
					if !strings.Contains(w.Msg, p) {
						t.Errorf("warning %q does not list %s", w.Msg, p)
					}
				}
			}
			if _, shadowed := specKinds(specs)["rbt"]; shadowed && tc.name == "side-by-side wrapper equals another add-on's function" {
				t.Errorf("rbt itself must stay unshadowed in side-by-side mode")
			}
		})
	}
}

// TestWrapNameCharset (edge WRAP-01/encoding): the escape-hatch and wrapper names
// are matched byte for byte against the charset; the side-by-side default is the
// wrapped command plus -enhanced and passes the same rule.
func TestWrapNameCharset(t *testing.T) {
	for _, name := range []string{"rbt-ördinary", strings.Repeat("a", 33), "rbt ordinary", "rbt\n"} {
		t.Run("original "+name, func(t *testing.T) {
			specs, _, warns := resolveNames(cfgWrap(nil, &config.Wrap{Original: strp(name)}), []loadedAddon{rbtLike()}, dialect.Bash)
			if got := specKinds(specs); got["rbt"] != dialect.KindWrap || len(got) != 2 {
				t.Errorf("functions = %v, want the wrapper and review only", got)
			}
			if len(warns) != 1 || warns[0].Path != "addons.rbt.wraps.rbt.original" || !strings.Contains(warns[0].Msg, "invalid name") {
				t.Errorf("warnings = %+v, want one invalid-name warning at addons.rbt.wraps.rbt.original", warns)
			}
		})
	}
	t.Run("wrapper", func(t *testing.T) {
		specs, _, warns := resolveNames(cfgWrap(map[string]string{"rbt": "rbt-ördinary"}, nil), []loadedAddon{rbtLike()}, dialect.Bash)
		if got := specKinds(specs); got["rbt-ördinary"] != 0 || len(got) != 2 {
			t.Errorf("functions = %v", got)
		}
		if len(warns) != 1 || warns[0].Path != "addons.rbt.commands.rbt" {
			t.Errorf("warnings = %+v", warns)
		}
	})
	t.Run("side-by-side default name too long", func(t *testing.T) {
		long := strings.Repeat("a", 30) // 30 + "-enhanced" = 39 > 32
		a := addonNamed("tool", protocol.Command{ID: long, DefaultName: long})
		a.Manifest.Wraps = []protocol.Wrap{{Command: long}}
		cfg := config.Default()
		cfg.Addons = map[string]config.Addon{"tool": {Enabled: true, Wraps: map[string]config.Wrap{long: {Mode: strp("side-by-side")}}}}
		specs, _, warns := resolveNames(cfg, []loadedAddon{a}, dialect.Bash)
		if len(specs) != 0 {
			t.Errorf("specs = %+v, want the wrapper skipped", specs)
		}
		if len(warns) != 1 || warns[0].Path != "commands."+long+" (manifest default)" || !strings.Contains(warns[0].Msg, "invalid default name") {
			t.Errorf("warnings = %+v, want one invalid default name warning", warns)
		}
	})
}

// TestResolvedNamesWrap (Plan 04-04 decision item 4): in override mode the names
// the add-on receives carry "<cmd>.original", the escape-hatch function, but only
// when that function is really defined: side-by-side has none, and a hatch init
// would drop for its charset, its tier, a duplicate inside the add-on or an
// unknown mode has no key. An add-on that read a key for a function that does not
// exist would tell the user to type a command that is not there.
func TestResolvedNamesWrap(t *testing.T) {
	m := rbtLike().Manifest
	for _, tc := range []struct {
		name string
		cfg  config.Config
		sh   dialect.Shell
		want map[string]string
	}{
		{"override default", cfgWrap(nil, nil), dialect.Bash,
			map[string]string{"rbt": "rbt", "review": "review", "rbt.original": "rbt-ordinary"}},
		{"explicit override mode", cfgWrap(nil, &config.Wrap{Mode: strp("override")}), dialect.Fish,
			map[string]string{"rbt": "rbt", "review": "review", "rbt.original": "rbt-ordinary"}},
		{"side by side has no escape hatch", cfgWrap(nil, &config.Wrap{Mode: strp("side-by-side")}), dialect.Bash,
			map[string]string{"rbt": "rbt-enhanced", "review": "review"}},
		{"side by side ignores original", cfgWrap(nil, &config.Wrap{Mode: strp("side-by-side"), Original: strp("rbt-plain")}), dialect.Bash,
			map[string]string{"rbt": "rbt-enhanced", "review": "review"}},
		{"original override", cfgWrap(nil, &config.Wrap{Original: strp("rbt-plain")}), dialect.Zsh,
			map[string]string{"rbt": "rbt", "review": "review", "rbt.original": "rbt-plain"}},
		{"renamed wrapper keeps its hatch", cfgWrap(map[string]string{"rbt": "rr"}, nil), dialect.Bash,
			map[string]string{"rbt": "rr", "review": "review", "rbt.original": "rbt-ordinary"}},
		{"hatch dropped by charset", cfgWrap(nil, &config.Wrap{Original: strp("rbt plain")}), dialect.Bash,
			map[string]string{"rbt": "rbt", "review": "review"}},
		{"hatch dropped by the empty override", cfgWrap(nil, &config.Wrap{Original: strp("")}), dialect.Bash,
			map[string]string{"rbt": "rbt", "review": "review"}},
		{"hatch dropped by a builtin", cfgWrap(nil, &config.Wrap{Original: strp("cd")}), dialect.Bash,
			map[string]string{"rbt": "rbt", "review": "review"}},
		{"hatch dropped by an internal name", cfgWrap(nil, &config.Wrap{Original: strp("my-workspace-x")}), dialect.Bash,
			map[string]string{"rbt": "rbt", "review": "review"}},
		{"hatch dropped by a duplicate in the add-on", cfgWrap(nil, &config.Wrap{Original: strp("review")}), dialect.Bash,
			map[string]string{"rbt": "rbt", "review": "review"}},
		{"hatch dropped when it equals the wrapper", cfgWrap(nil, &config.Wrap{Original: strp("rbt")}), dialect.Bash,
			map[string]string{"rbt": "rbt", "review": "review"}},
		{"unknown mode skips the whole wrap", cfgWrap(nil, &config.Wrap{Mode: strp("sideways")}), dialect.Bash,
			map[string]string{"review": "review"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolvedNames(tc.cfg, "rbt", m, tc.sh); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ResolvedNames = %v, want %v", got, tc.want)
			}
		})
	}
}
