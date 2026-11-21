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
// reserved/builtin, template-word, internal-prefix and duplicate tiers here.
func resolveNames(cfg config.Config, addons []loadedAddon, sh dialect.Shell) ([]dialect.FunctionSpec, string, []diag.Warning) {
	_ = sh // used by the per-shell tiers of Plan 01-10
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
			}
			specs = append(specs, dialect.FunctionSpec{Name: name, Addon: a.Name, CommandID: c.ID})
		}
	}
	sort.SliceStable(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs, entry, warns
}
