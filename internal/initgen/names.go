package initgen

import (
	"fmt"
	"regexp"
	"sort"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
)

// nameCharset is the D-05 charset tier. dialect re-checks the same pattern
// right before a name is spliced bare into generated code, so this tier is
// about reporting the offending config path, not about safety.
var nameCharset = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

// resolveNames decides the names of the shell functions: the entry name from
// core.entry_name, and one function per manifest command, named by
// addons.<name>.commands.<id> when that key is present and by the manifest's
// default name otherwise (D-03). A name that fails the charset tier is left out
// with a warning that names its config path. The specs come back sorted by
// name; the entry name is "" when it is unusable. Plan 01-10 adds the
// template-word, internal-prefix and duplicate tiers here.
//
// The per-shell tier (D-05, D-19): a name that is a builtin or reserved word of
// sh, per the committed enumeration of every lane, is skipped for sh only. It
// gets no unalias line, so the user's own alias of that name stays untouched.
func resolveNames(cfg config.Config, addons []loadedAddon, sh dialect.Shell) ([]dialect.FunctionSpec, string, []diag.Warning) {
	var (
		specs []dialect.FunctionSpec
		warns []diag.Warning
		entry = cfg.Core.EntryName
	)
	if !nameCharset.MatchString(entry) {
		warns = append(warns, diag.Warning{
			Source: "config.yaml",
			Path:   "core.entry_name",
			Msg:    fmt.Sprintf("invalid name %q; entry function not defined", entry),
		})
		entry = ""
	} else if msg := shellTier(sh, entry); msg != "" {
		warns = append(warns, diag.Warning{Source: "config.yaml", Path: "core.entry_name", Msg: msg})
		entry = ""
	}
	for _, a := range addons {
		for _, c := range a.Manifest.Commands {
			name, ok := cfg.Addons[a.Name].Commands[c.ID]
			if ok {
				if !nameCharset.MatchString(name) {
					warns = append(warns, diag.Warning{
						Source: "config.yaml",
						Path:   fmt.Sprintf("addons.%s.commands.%s", a.Name, c.ID),
						Msg:    fmt.Sprintf("invalid name %q; function skipped", name),
					})
					continue
				}
				if msg := shellTier(sh, name); msg != "" {
					warns = append(warns, diag.Warning{
						Source: "config.yaml",
						Path:   fmt.Sprintf("addons.%s.commands.%s", a.Name, c.ID),
						Msg:    msg,
					})
					continue
				}
			} else {
				name = c.DefaultName
				if !nameCharset.MatchString(name) {
					warns = append(warns, diag.Warning{
						Source: "addons." + a.Name,
						Path:   "commands." + c.ID,
						Msg: fmt.Sprintf("invalid default name %q; function skipped (set addons.%s.commands.%s in config.yaml)",
							name, a.Name, c.ID),
					})
					continue
				}
				if msg := shellTier(sh, name); msg != "" {
					warns = append(warns, diag.Warning{
						Source: "addons." + a.Name,
						Path:   fmt.Sprintf("commands.%s (manifest default)", c.ID),
						Msg:    msg,
					})
					continue
				}
			}
			specs = append(specs, dialect.FunctionSpec{Name: name, Addon: a.Name, CommandID: c.ID})
		}
	}
	sort.SliceStable(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs, entry, warns
}

// shellTier returns the warning text when name is a builtin or reserved word of
// sh, and "" when it is not.
func shellTier(sh dialect.Shell, name string) string {
	kind, ok := dialect.ReservedOrBuiltin(sh, name)
	if !ok {
		return ""
	}
	what := "builtin"
	if kind == dialect.KindReserved {
		what = "reserved word"
	}
	return fmt.Sprintf("%q is a %s %s; function not defined in %s", name, sh, what, sh)
}
