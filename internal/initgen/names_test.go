package initgen

import (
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
