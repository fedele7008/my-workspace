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
	// skip marks the wrapper of a wrap whose mode is unknown: the whole wrap is
	// skipped (config.yaml already warned) and the claim is never made.
	skip bool
	spec dialect.FunctionSpec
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
			cl := commandClaimant(cfg, a.Name, c, a.Manifest.Wraps)
			if cl.skip {
				continue
			}
			// The wrapper of an add-on that failed to load is a refusing stub
			// (D-25): same name, same escape hatch, but it never calls the core.
			if a.Stub && cl.spec.Kind == dialect.KindWrap {
				cl.spec.Kind = dialect.KindRefuse
			}
			out = append(out, cl)
			if w, ok := wrapOf(a.Manifest.Wraps, c.ID); ok {
				if mode, _ := wrapMode(cfg, a.Name, w); mode == config.WrapOverride {
					out = append(out, originalClaimant(cfg, a.Name, c.ID, w.Command))
				}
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

// enhancedSuffix turns a wrapped command's name into the default name of its
// wrapper in side-by-side mode (D-28): rbt becomes rbt-enhanced.
const enhancedSuffix = "-enhanced"

// wrapMode reads the mode of the manifest wrap w of addon from config: absent
// is override, and any value other than override or side-by-side (the empty string
// included) comes back with ok false, which skips the whole wrap. A wrap that
// fails closed is never skipped that way (C-CR-01): a mode it does not know
// reads as override, so the guard keeps the wrapped command's own name
// rather than leaving the real command unguarded. It is the one rule the
// claimants, ResolvedNames and WrapNames share.
func wrapMode(cfg config.Config, addon string, w protocol.Wrap) (mode string, ok bool) {
	cw, has := cfg.Addons[addon].Wraps[w.Command]
	if !has || cw.Mode == nil {
		return config.WrapOverride, true
	}
	switch *cw.Mode {
	case config.WrapOverride, config.WrapSideBySide:
		return *cw.Mode, true
	}
	if wrapFailsClosed(cfg, addon, w) {
		return config.WrapOverride, true
	}
	return *cw.Mode, false
}

// WrapFailsClosed reports whether the manifest wrap w of addon fails closed,
// by the rule init renders wrappers with: the manifest declares it, or
// config.yaml marks it fail_closed: true. Doctor reads it.
func WrapFailsClosed(cfg config.Config, addon string, w protocol.Wrap) bool {
	return wrapFailsClosed(cfg, addon, w)
}

// wrapFailsClosed reports whether the manifest wrap w of addon fails closed:
// its wrapper refuses, rather than runs the real command, when the add-on
// cannot run. The manifest declares it, or config.yaml marks it with
// fail_closed: true (C-CR-03); the mark can only add it.
func wrapFailsClosed(cfg config.Config, addon string, w protocol.Wrap) bool {
	return w.FailClosed || cfg.MarkedFailClosed(addon, w.Command)
}

// originalClaimant builds the claim of the escape-hatch function of the wrap of
// command cmd, whose wrapper is command id of addon (override mode only): the
// addons.<addon>.wraps.<cmd>.original override when that key is present, even with
// an empty value (D-03), else <cmd>-ordinary.
func originalClaimant(cfg config.Config, addon, id, cmd string) claimant {
	cfgPath := fmt.Sprintf("addons.%s.wraps.%s.original", addon, cmd)
	cl := claimant{cfgPath: cfgPath, spec: dialect.FunctionSpec{
		Addon: addon, CommandID: id, Wrap: cmd, Kind: dialect.KindOriginal,
	}}
	if o := cfg.Addons[addon].Wraps[cmd].Original; o != nil {
		cl.name, cl.source, cl.path = *o, "config.yaml", cfgPath
	} else {
		cl.name, cl.isDefault = cmd+originalSuffix, true
		cl.source, cl.path = "addons."+addon, fmt.Sprintf("wraps.%s.original (default)", cmd)
	}
	cl.spec.Name = cl.name
	return cl
}

// commandClaimant builds the claim of one manifest command: the override when
// the addons.<addon>.commands.<id> key is present, the manifest default otherwise.
// A command whose id equals a manifest wrap's command is that command's wrapper:
// its default name is the wrapped command in override mode and <command>-enhanced
// in side-by-side mode, and it renders as a wrapper function. A wrap whose mode is
// unknown comes back with skip set.
func commandClaimant(cfg config.Config, addon string, c protocol.Command, wraps []protocol.Wrap) claimant {
	cfgPath := fmt.Sprintf("addons.%s.commands.%s", addon, c.ID)
	cl := claimant{cfgPath: cfgPath, spec: dialect.FunctionSpec{Addon: addon, CommandID: c.ID}}
	defName := c.DefaultName
	if w, ok := wrapOf(wraps, c.ID); ok {
		mode, valid := wrapMode(cfg, addon, w)
		if !valid {
			cl.skip = true
			return cl
		}
		cl.spec.Wrap, cl.spec.Kind, cl.spec.FailClosed = w.Command, dialect.KindWrap, wrapFailsClosed(cfg, addon, w)
		defName = w.Command
		if mode == config.WrapSideBySide {
			defName += enhancedSuffix
		}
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
	own := map[string]bool{cfg.Core.EntryName: true} // names this add-on's own claims already hold
	for _, c := range m.Commands {
		cl := commandClaimant(cfg, addon, c, m.Wraps)
		if !cl.skip {
			own[cl.name] = true
		}
		if !cl.skip && cl.check(sh) == "" {
			out[c.ID] = cl.name
		}
	}
	// The escape hatch of an override wrap rides along as "<cmd>.original" (Plan
	// 04-04 decision item 4; a command id never holds a dot, so the key cannot clash
	// with one). It is there only when init really defines that function: the claim
	// passes its tiers and no other claim of this add-on or the entry function holds
	// the name. A name two add-ons both claim stays doctor's report, as for commands.
	for _, c := range m.Commands {
		w, ok := wrapOf(m.Wraps, c.ID)
		if !ok {
			continue
		}
		if mode, valid := wrapMode(cfg, addon, w); !valid || mode != config.WrapOverride {
			continue
		}
		oc := originalClaimant(cfg, addon, c.ID, w.Command)
		if oc.check(sh) != "" || own[oc.name] {
			continue
		}
		out[w.Command+".original"] = oc.name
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

// WrapModeOverride and WrapModeSideBySide are the two modes WrapName reports.
const (
	WrapModeOverride   = config.WrapOverride
	WrapModeSideBySide = config.WrapSideBySide
)

// WrapNames returns, for each of the add-on's manifest wraps that has a wrapper
// command (a command whose id equals the wrapped command), the mode from config
// and the names of the wrapper and of the escape hatch. The wrapper is the user's
// override when addons.<addon>.commands.<id> is present, else the wrapped command's
// name (override) or that name plus "-enhanced" (side-by-side). The escape hatch
// is the addons.<addon>.wraps.<cmd>.original override when present, else the
// wrapped command plus "-ordinary"; side-by-side defines none, so Original and
// OriginalPath are empty. A wrap with no command of that id, and a wrap whose mode
// is unknown (config.yaml warned), is left out. It reads neither PATH nor any other
// add-on and is pure.
func WrapNames(cfg config.Config, addon string, m protocol.Manifest) []WrapName {
	var out []WrapName
	for _, c := range m.Commands {
		w, ok := wrapOf(m.Wraps, c.ID)
		if !ok {
			continue
		}
		mode, valid := wrapMode(cfg, addon, w)
		if !valid {
			continue
		}
		wr := commandClaimant(cfg, addon, c, m.Wraps)
		n := WrapName{Command: w.Command, Mode: mode, Wrapper: wr.name, WrapperPath: wr.cfgPath}
		if mode == config.WrapOverride {
			or := originalClaimant(cfg, addon, c.ID, w.Command)
			n.Original, n.OriginalPath = or.name, or.cfgPath
		}
		out = append(out, n)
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
//     The one exception is a fail-closed wrapper or its refusing stub: it keeps
//     the name and only the other claimants are dropped, each with a warning
//     naming the add-on that keeps it (C-CR-01).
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
		if c.name == "" {
			continue // an empty name is its own "empty name" warning, not a duplicate
		}
		byName[c.name] = append(byName[c.name], i)
	}
	dropped := make([]bool, len(claims))
	for name, idxs := range byName {
		if len(idxs) < 2 {
			continue
		}
		skippedOf := func(c claimant) string {
			if c.entry {
				return "entry function not defined"
			}
			return "function skipped"
		}
		// C-CR-01: a fail-closed wrapper (or its refusing stub) is never
		// dropped over a collision, since that would leave the wrapped
		// command unguarded. It keeps the name and every other claimant
		// loses it. Of two fail-closed claims, the first by config path keeps
		// it, so the name is always one of the guards.
		if keep := failClosedKeeper(claims, idxs); keep >= 0 {
			for _, i := range idxs {
				if i == keep {
					continue
				}
				dropped[i] = true
				c := claims[i]
				warns = append(warns, diag.Warning{
					Source: c.source,
					Path:   c.path,
					Msg: fmt.Sprintf("%q stays with add-on %s (it fails closed); %s",
						name, claims[keep].spec.Addon, skippedOf(c)),
				})
			}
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
			warns = append(warns, diag.Warning{
				Source: c.source,
				Path:   c.path,
				Msg:    fmt.Sprintf("%q is claimed by %s; %s", name, strings.Join(paths, ", "), skippedOf(c)),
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

// failClosedKeeper is the index, among the claims at idxs, of the fail-closed
// wrapper or refusing stub that keeps a name several claims want: the one
// with the first config path when there are several. It is -1 when no claim
// there fails closed.
func failClosedKeeper(claims []claimant, idxs []int) int {
	keep := -1
	for _, i := range idxs {
		c := claims[i]
		if !c.spec.FailClosed || (c.spec.Kind != dialect.KindWrap && c.spec.Kind != dialect.KindRefuse) {
			continue
		}
		if keep < 0 || c.cfgPath < claims[keep].cfgPath {
			keep = i
		}
	}
	return keep
}
