package initgen

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/pkg/protocol"
)

// nameCharset is the D-05 charset tier. dialect re-checks the same pattern
// right before a name is spliced bare into generated code, so this tier is
// about reporting the offending config path, not about safety. Go's $ matches
// only at the very end of the text, and the classes are ASCII only, so a trailing
// newline or a name such as "répo" fails.
var nameCharset = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

// claimant is one claim on a function name: the entry function (core.entry_name)
// or one manifest command of an enabled add-on.
type claimant struct {
	name string
	// cfgPath is the config.yaml key that decides the name. It is the same for an
	// override and a manifest default (the key the user would set), and it is what
	// duplicate warnings list.
	cfgPath string
	// source and path locate the warning when this claimant alone is at fault: an
	// override is at fault in config.yaml, a manifest default in the add-on.
	source, path string
	entry        bool
	isDefault    bool
	spec         dialect.FunctionSpec
}

// claimants lists every claim on a function name. The entry claim comes first and
// the add-on claims follow in the order given; nothing below depends on that order.
func claimants(cfg config.Config, addons []loadedAddon) []claimant {
	out := []claimant{{
		name: cfg.Core.EntryName, cfgPath: "core.entry_name",
		source: "config.yaml", path: "core.entry_name", entry: true,
	}}
	for _, a := range addons {
		for _, c := range a.Manifest.Commands {
			out = append(out, commandClaimant(cfg, a.Name, c, a.Manifest.Wraps))
			if w, ok := wrapOf(a.Manifest.Wraps, c.ID); ok {
				out = append(out, originalClaimant(cfg, a.Name, c.ID, w.Command))
			}
		}
	}
	return out
}

// wrapOf finds the manifest wrap whose command is id: a manifest command whose
// id equals a wrapped command's name is that command's wrapper.
func wrapOf(wraps []protocol.Wrap, id string) (protocol.Wrap, bool) {
	for _, w := range wraps {
		if w.Command == id {
			return w, true
		}
	}
	return protocol.Wrap{}, false
}

// originalSuffix turns a wrapped command's name into the default name of its
// escape hatch in override mode (D-28): rbt becomes rbt-ordinary.
const originalSuffix = "-ordinary"

// originalClaimant builds the claim of the escape-hatch function of the wrap of
// command cmd, whose wrapper is command id of addon. This plan has only override
// mode, so the name is always the default (the wraps config is Plan 04-23).
func originalClaimant(cfg config.Config, addon, id, cmd string) claimant {
	return claimant{
		name:      cmd + originalSuffix,
		cfgPath:   fmt.Sprintf("addons.%s.wraps.%s.original", addon, cmd),
		source:    "addons." + addon,
		path:      fmt.Sprintf("wraps.%s.original (default)", cmd),
		isDefault: true,
		spec: dialect.FunctionSpec{
			Name: cmd + originalSuffix, Addon: addon, CommandID: id,
			Wrap: cmd, Kind: dialect.KindOriginal,
		},
	}
}

// commandClaimant builds the claim of one manifest command: the override when
// the addons.<addon>.commands.<id> key is present, the manifest default otherwise.
// A command whose id equals a manifest wrap's command is that command's wrapper:
// its default name is the wrapped command (override mode) and it renders as a
// wrapper function.
func commandClaimant(cfg config.Config, addon string, c protocol.Command, wraps []protocol.Wrap) claimant {
	cfgPath := fmt.Sprintf("addons.%s.commands.%s", addon, c.ID)
	cl := claimant{cfgPath: cfgPath, spec: dialect.FunctionSpec{Addon: addon, CommandID: c.ID}}
	defName := c.DefaultName
	if w, ok := wrapOf(wraps, c.ID); ok {
		cl.spec.Wrap, cl.spec.Kind = w.Command, dialect.KindWrap
		defName = w.Command
	}
	// D-03: the key being present is an override, even with an empty value.
	// An empty override is invalid; it is not read as "use the default".
	if name, ok := cfg.Addons[addon].Commands[c.ID]; ok {
		cl.name, cl.source, cl.path = name, "config.yaml", cfgPath
	} else {
		cl.name, cl.isDefault = defName, true
		cl.source, cl.path = "addons."+addon, fmt.Sprintf("commands.%s (manifest default)", c.ID)
	}
	cl.spec.Name = cl.name
	return cl
}

// ResolvedNames returns, for the add-on's own commands, the command id to the
// name of the shell function init defines for it in sh: the user's override when
// addons.<addon>.commands.<id> is present, the manifest default otherwise. A
// command whose name init would skip for this shell (invalid charset, an internal
// name, a builtin or reserved word, a word the generated code uses) is left out,
// so the add-on falls back to its own default text rather than naming a function
// that does not exist. It reads neither PATH nor any other add-on: a name two
// add-ons both claim stays doctor's report, and resolveNames drops it; here it is
// still returned. It is a pure function of its inputs.
func ResolvedNames(cfg config.Config, addon string, m protocol.Manifest, sh dialect.Shell) map[string]string {
	out := make(map[string]string, len(m.Commands))
	for _, c := range m.Commands {
		cl := commandClaimant(cfg, addon, c, m.Wraps)
		if cl.check(sh) == "" {
			out[c.ID] = cl.name
		}
	}
	return out
}

// WrapName is the resolved names of one wrap of an add-on: the wrapped Command,
// its Mode, the function Wrapper that replaces it and the escape-hatch function
// Original that still reaches the real command, each with the config.yaml key
// that decides it. Plans for doctor, the enable flow and the wraps config read
// it; it is the one place that says what a wrap is called.
type WrapName struct {
	Command, Mode, Wrapper, Original string
	WrapperPath, OriginalPath        string
}

// WrapModeOverride is the only mode so far: the wrapper takes the wrapped
// command's own name and the real command stays reachable through Original.
const WrapModeOverride = "override"

// WrapNames returns, for each of the add-on's manifest wraps that has a wrapper
// command (a command whose id equals the wrapped command), the names of the
// wrapper and of the escape hatch. The wrapper is the user's override when
// addons.<addon>.commands.<id> is present, else the wrapped command's name; the
// escape hatch is the wrapped command plus "-ordinary". A wrap with no command of
// that id is left out (resolveNames warns about it). Mode is always override in
// this plan. It reads neither PATH nor any other add-on and is pure.
func WrapNames(cfg config.Config, addon string, m protocol.Manifest) []WrapName {
	var out []WrapName
	for _, c := range m.Commands {
		w, ok := wrapOf(m.Wraps, c.ID)
		if !ok {
			continue
		}
		wr := commandClaimant(cfg, addon, c, m.Wraps)
		or := originalClaimant(cfg, addon, c.ID, w.Command)
		out = append(out, WrapName{
			Command: w.Command, Mode: WrapModeOverride,
			Wrapper: wr.name, Original: or.name,
			WrapperPath: wr.cfgPath, OriginalPath: or.cfgPath,
		})
	}
	return out
}

func hasCommand(cmds []protocol.Command, id string) bool {
	for _, c := range cmds {
		if c.ID == id {
			return true
		}
	}
	return false
}

// isInternalName reports a name reserved for my-workspace itself: the binary's
// name, its add-on prefix and the generated functions' private prefix.
func isInternalName(name string) bool {
	return name == "my-workspace" || strings.HasPrefix(name, "my-workspace-") || strings.HasPrefix(name, "__mw_")
}

// check applies the per-claimant tiers in their fixed order and returns the
// warning text of the first one the name fails, or "" when it passes.
func (c claimant) check(sh dialect.Shell) string {
	skipped := "function skipped"
	if c.entry {
		skipped = "entry function not defined"
	}
	switch {
	case c.name == "" && !c.isDefault && !c.entry:
		return "empty name; " + skipped + " (an empty override does not select the manifest default)"
	case !nameCharset.MatchString(c.name):
		if c.isDefault {
			return fmt.Sprintf("invalid default name %q; %s (set %s in config.yaml)", c.name, skipped, c.cfgPath)
		}
		return fmt.Sprintf("invalid name %q; %s", c.name, skipped)
	case isInternalName(c.name):
		return fmt.Sprintf("%q is reserved for my-workspace internals; %s", c.name, skipped)
	}
	if what := shellTier(c.name, sh); what != "" {
		return fmt.Sprintf("%q is %s; function not defined in %s", c.name, what, sh)
	}
	return ""
}

// shellTier says what a name is to sh when the shell or the generated code owns
// it, in words that follow "is": "a zsh builtin", "a bash reserved word", "used
// by the generated fish code". It is "" when the name is free of both. check and
// CheckName share it, so init and the enable command agree on what is refused.
func shellTier(name string, sh dialect.Shell) string {
	if kind, ok := dialect.ReservedOrBuiltin(sh, name); ok {
		what := "builtin"
		if kind == dialect.KindReserved {
			what = "reserved word"
		}
		return fmt.Sprintf("a %s %s", sh, what)
	}
	for _, w := range dialect.TemplateWords(sh) {
		if name == w {
			return fmt.Sprintf("used by the generated %s code", sh)
		}
	}
	return ""
}

// CheckName tells whether name can be the function name of command id of add-on
// addon in shell sh, as a proposal rather than as something already written: it
// returns the first reason it cannot, or "" when it is usable. The reasons are the
// ones init applies (charset, my-workspace's own names, the shell's builtins and
// reserved words, the words the generated code uses) plus the claims that init
// would drop both functions for: the entry function name, a function of another
// add-on in others, and another command of the same add-on, which is read from
// cfg.Addons[addon].Commands (a caller that proposes several names puts them
// there). It is pure: no PATH, no files, nothing executed.
func CheckName(cfg config.Config, others []LoadedAddon, addon, id, name string, sh dialect.Shell) string {
	switch {
	case !nameCharset.MatchString(name):
		return fmt.Sprintf("%q is not a valid function name (letters, digits, - and _, a letter first, at most 32)", name)
	case isInternalName(name):
		return fmt.Sprintf("%q is reserved for my-workspace internals", name)
	}
	if what := shellTier(name, sh); what != "" {
		return fmt.Sprintf("%q is %s", name, what)
	}
	if name == cfg.Core.EntryName {
		return fmt.Sprintf("%q is the entry function name (core.entry_name)", name)
	}
	for _, o := range others {
		if o.Name == addon {
			continue
		}
		resolved := ResolvedNames(cfg, o.Name, o.Manifest, sh)
		for _, c := range o.Manifest.Commands {
			if resolved[c.ID] == name {
				return fmt.Sprintf("%q is already a function of add-on %s (command %s)", name, o.Name, c.ID)
			}
		}
		for _, w := range WrapNames(cfg, o.Name, o.Manifest) {
			if w.Original == name {
				return fmt.Sprintf("%q is already the escape hatch of add-on %s (wrap %s)", name, o.Name, w.Command)
			}
		}
	}
	ids := make([]string, 0, len(cfg.Addons[addon].Commands))
	for other := range cfg.Addons[addon].Commands {
		ids = append(ids, other)
	}
	sort.Strings(ids)
	for _, other := range ids {
		if other != id && cfg.Addons[addon].Commands[other] == name {
			return fmt.Sprintf("%q is already the name of command %s of add-on %s", name, other, addon)
		}
	}
	return ""
}

// resolveNames decides the names of the shell functions: the entry name from
// core.entry_name, and one function per manifest command, named by
// addons.<name>.commands.<id> when that key is present and by the manifest's
// default name otherwise (D-03). The steps run in a fixed order and the result
// is a function of the inputs' content, never of add-on or map order.
//
//  1. Every claim is collected (the entry and each add-on command).
//  2. A name with two or more claimants is dropped for every claimant, in every
//     shell, with one warning per claimant that lists all claimants (D-06, A11).
//  3. Each remaining claim passes the tiers in order, and the first one it fails
//     skips that one function with a warning naming its config path: charset,
//     internal names, the shell's builtins and reserved words (D-05, D-19; no
//     unalias is emitted for a skipped name, so the user's own alias stays), and
//     the words the generated code invokes bare.
//  4. There is no PATH lookup and no filesystem access: a name that shadows a PATH
//     binary is allowed (D-07).
//
// The specs come back sorted by name, the entry name is "" when it is dropped, and
// the warnings are sorted by path.
func resolveNames(cfg config.Config, addons []loadedAddon, sh dialect.Shell) ([]dialect.FunctionSpec, string, []diag.Warning) {
	var (
		claims = claimants(cfg, addons)
		warns  []diag.Warning
		specs  []dialect.FunctionSpec
		entry  string
	)

	for _, a := range addons {
		for _, w := range a.Manifest.Wraps {
			if !hasCommand(a.Manifest.Commands, w.Command) {
				warns = append(warns, diag.Warning{
					Source: "addons." + a.Name,
					Path:   "wraps." + w.Command,
					Msg:    fmt.Sprintf("wraps %s names no command with that id; not wrapped", w.Command),
				})
			}
		}
	}

	byName := map[string][]int{}
	for i, c := range claims {
		byName[c.name] = append(byName[c.name], i)
	}
	dropped := make([]bool, len(claims))
	for name, idxs := range byName {
		if len(idxs) < 2 {
			continue
		}
		paths := make([]string, 0, len(idxs))
		for _, i := range idxs {
			paths = append(paths, claims[i].cfgPath)
		}
		sort.Strings(paths)
		for _, i := range idxs {
			dropped[i] = true
			c := claims[i]
			skipped := "function skipped"
			if c.entry {
				skipped = "entry function not defined"
			}
			warns = append(warns, diag.Warning{
				Source: c.source,
				Path:   c.path,
				Msg:    fmt.Sprintf("%q is claimed by %s; %s", name, strings.Join(paths, ", "), skipped),
			})
		}
	}

	for i, c := range claims {
		if dropped[i] {
			continue
		}
		if msg := c.check(sh); msg != "" {
			warns = append(warns, diag.Warning{Source: c.source, Path: c.path, Msg: msg})
			continue
		}
		if c.entry {
			entry = c.name
		} else {
			specs = append(specs, c.spec)
		}
	}

	sort.SliceStable(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	sort.SliceStable(warns, func(i, j int) bool {
		a, b := warns[i], warns[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.Msg < b.Msg
	})
	return specs, entry, warns
}
