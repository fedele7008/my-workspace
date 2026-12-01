package initgen

import (
	"strings"
	"testing"

	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/pkg/protocol"
)

// cfgKube is the default config with kube (and the given other add-ons)
// enabled, kube's command overrides and its kubectl wrap block.
func cfgKube(cmds map[string]string, w *config.Wrap, others ...string) config.Config {
	cfg := config.Default()
	a := config.Addon{Enabled: true, Commands: cmds}
	if w != nil {
		a.Wraps = map[string]config.Wrap{"kubectl": *w}
	}
	cfg.Addons = map[string]config.Addon{"kube": a}
	for _, o := range others {
		cfg.Addons[o] = config.Addon{Enabled: true}
	}
	return cfg
}

// specNamed is the spec of the function name, and whether there is one.
func specNamed(specs []dialect.FunctionSpec, name string) (dialect.FunctionSpec, bool) {
	for _, s := range specs {
		if s.Name == name {
			return s, true
		}
	}
	return dialect.FunctionSpec{}, false
}

// TestFailClosedWrapKeepsItsName (C-CR-01): a fail-closed wrapper never
// vanishes over a config-level problem. An unknown mode reads as override,
// and in a name collision the fail-closed wrapper keeps the name while every
// other claimant is dropped. A stub keeps it as the refusing function. A
// wrap that does not fail closed keeps the old rules (TestWrapClaimsCollide).
func TestFailClosedWrapKeepsItsName(t *testing.T) {
	other := func(c protocol.Command) loadedAddon { return addonNamed("other", c) }
	stub := kubeLike()
	stub.Stub = true
	for _, tc := range []struct {
		name     string
		cfg      config.Config
		addons   []loadedAddon
		want     dialect.FuncKind // the kind kubectl must have
		hatch    bool             // kubectl-ordinary must be defined
		entry    string           // the entry name that must survive ("" = dropped)
		warnPath string           // a warning must name this claimant ("" = no warning)
	}{
		{"unknown mode", cfgKube(nil, &config.Wrap{Mode: strp("overide")}), []loadedAddon{kubeLike()}, dialect.KindWrap, true, "mw", ""},
		{"empty mode", cfgKube(nil, &config.Wrap{Mode: strp("")}), []loadedAddon{kubeLike()}, dialect.KindWrap, true, "mw", ""},
		{"unknown mode, stub", cfgKube(nil, &config.Wrap{Mode: strp("x")}), []loadedAddon{stub}, dialect.KindRefuse, true, "mw", ""},
		{"entry name", func() config.Config { c := cfgKube(nil, nil); c.Core.EntryName = "kubectl"; return c }(), []loadedAddon{kubeLike()}, dialect.KindWrap, true, "", "core.entry_name"},
		{"entry name, stub", func() config.Config { c := cfgKube(nil, nil); c.Core.EntryName = "kubectl"; return c }(), []loadedAddon{stub}, dialect.KindRefuse, true, "", "core.entry_name"},
		{"another add-on's default", cfgKube(nil, nil, "other"), []loadedAddon{kubeLike(), other(protocol.Command{ID: "x", DefaultName: "kubectl"})}, dialect.KindWrap, true, "mw", "commands.x (manifest default)"},
		{"another add-on's override", func() config.Config {
			c := cfgKube(nil, nil, "other")
			c.Addons["other"] = config.Addon{Enabled: true, Commands: map[string]string{"x": "kubectl"}}
			return c
		}(), []loadedAddon{kubeLike(), other(protocol.Command{ID: "x", DefaultName: "ox"})}, dialect.KindWrap, true, "mw", "addons.other.commands.x"},
		{"escape hatch named kubectl", cfgKube(nil, &config.Wrap{Original: strp("kubectl")}), []loadedAddon{kubeLike()}, dialect.KindWrap, false, "mw", "addons.kube.wraps.kubectl.original"},
		{"stub and another add-on", cfgKube(nil, nil, "other"), []loadedAddon{stub, other(protocol.Command{ID: "x", DefaultName: "kubectl"})}, dialect.KindRefuse, true, "mw", "commands.x (manifest default)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
				specs, entry, warns := resolveNames(tc.cfg, tc.addons, sh)
				s, ok := specNamed(specs, "kubectl")
				if !ok || s.Kind != tc.want || !s.FailClosed || s.Addon != "kube" {
					t.Errorf("%s: kubectl = %+v (defined %v), want kind %v of kube, fail-closed", sh, s, ok, tc.want)
				}
				if h, ok := specNamed(specs, "kubectl-ordinary"); ok != tc.hatch || (ok && h.Kind != dialect.KindOriginal) {
					t.Errorf("%s: kubectl-ordinary = %+v (defined %v), want defined %v", sh, h, ok, tc.hatch)
				}
				if entry != tc.entry {
					t.Errorf("%s: entry = %q, want %q", sh, entry, tc.entry)
				}
				var named bool
				for _, w := range warns {
					if w.Path == tc.warnPath {
						named = true
						if !strings.Contains(w.Msg, "stays with add-on kube (it fails closed)") {
							t.Errorf("%s: warning %q does not say the fail-closed wrapper keeps the name", sh, w.Msg)
						}
					}
					if w.Path == "commands.kubectl (manifest default)" || w.Path == "addons.kube.commands.kubectl" {
						t.Errorf("%s: the fail-closed wrapper was warned as dropped: %+v", sh, w)
					}
				}
				if tc.warnPath != "" && !named {
					t.Errorf("%s: no warning at %s: %+v", sh, tc.warnPath, warns)
				}
			}
		})
	}
}

// TestFailClosedModeNames (C-CR-01): WrapNames and ResolvedNames, which doctor,
// the enable flow and run read, agree with init that a fail-closed wrap with
// an unknown mode is in override mode.
func TestFailClosedModeNames(t *testing.T) {
	cfg := cfgKube(nil, &config.Wrap{Mode: strp("sideways")})
	m := kubeLike().Manifest
	wn := WrapNames(cfg, "kube", m)
	if len(wn) != 1 || wn[0].Mode != WrapModeOverride || wn[0].Wrapper != "kubectl" || wn[0].Original != "kubectl-ordinary" {
		t.Errorf("WrapNames = %+v, want kubectl in override mode with kubectl-ordinary", wn)
	}
	got := ResolvedNames(cfg, "kube", m, dialect.Bash)
	if got["kubectl"] != "kubectl" || got["kubectl.original"] != "kubectl-ordinary" {
		t.Errorf("ResolvedNames = %v, want kubectl and kubectl.original", got)
	}
}

// TestFailClosedTwoClaims (C-CR-01): two fail-closed wrappers that claim one
// name cannot both have it; the first by config path keeps it, so the name
// is always one of the guards.
func TestFailClosedTwoClaims(t *testing.T) {
	second := kubeLike()
	second.Name, second.Manifest.Name = "kube2", "kube2"
	cfg := cfgKube(nil, nil, "kube2")
	specs, _, warns := resolveNames(cfg, []loadedAddon{second, kubeLike()}, dialect.Bash)
	s, ok := specNamed(specs, "kubectl")
	if !ok || s.Addon != "kube" || s.Kind != dialect.KindWrap {
		t.Fatalf("kubectl = %+v (defined %v), want kube's wrapper", s, ok)
	}
	var dropped bool
	for _, w := range warns {
		if w.Source == "addons.kube2" && strings.Contains(w.Msg, "stays with add-on kube (it fails closed)") {
			dropped = true
		}
	}
	if !dropped {
		t.Errorf("no warning for kube2's dropped wrapper: %+v", warns)
	}
}
