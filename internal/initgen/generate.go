// Package initgen generates the init script for one shell: it resolves the
// directories, loads config.yaml and renders the user's functions. It never
// creates or writes anything in the config dir (D-09).
package initgen

import (
	"fmt"
	"io"
	"strings"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/directive"
	"my-workspace/internal/paths"
)

// Options configure Generate. Getenv and Stderr are injected so tests never
// touch the process environment.
type Options struct {
	Shell    dialect.Shell
	CorePath string
	Getenv   func(string) string
	Stderr   io.Writer
}

// Generate returns the init script. Problems become warnings written to
// o.Stderr, one line each; they never reach the returned bytes (stdout carries
// only the script).
func Generate(o Options) []byte {
	var (
		warns  []diag.Warning
		script strings.Builder
	)
	cfg := config.Default()

	dirs, pathWarns, err := paths.Resolve(o.Getenv)
	for _, w := range pathWarns {
		name, msg, _ := strings.Cut(w, ": ")
		warns = append(warns, diag.Warning{Source: "env", Path: name, Msg: msg})
	}
	if err != nil {
		warns = append(warns, diag.Warning{Source: "env", Path: "HOME", Msg: err.Error() + "; using built-in defaults"})
	} else {
		loaded, cw, lerr := config.Load(dirs.Config)
		warns = append(warns, cw...)
		if lerr != nil {
			warns = append(warns, diag.Warning{Source: "config.yaml", Msg: fmt.Sprintf("%v; using built-in defaults", lerr)})
		} else {
			cfg = loaded
		}
	}

	// Without a usable HOME there are no dirs and so no add-ons to load.
	var addons []loadedAddon
	if err == nil {
		var aw []diag.Warning
		addons, aw = loadAddons(cfg, dirs, o)
		warns = append(warns, aw...)
	}
	specs, entryName, nw := resolveNames(cfg, addons, o.Shell)
	warns = append(warns, nw...)

	if entryName != "" {
		entry, rerr := o.Shell.RenderEntry(o.CorePath, entryName)
		if rerr != nil {
			warns = append(warns, diag.Warning{
				Source: "config.yaml",
				Path:   "core.entry_name",
				Msg:    fmt.Sprintf("cannot render entry function %q: %v", entryName, rerr),
			})
		} else {
			script.WriteString(entry)
		}
	}
	for _, spec := range specs {
		fn, ferr := o.Shell.RenderFunction(o.CorePath, spec)
		if ferr != nil {
			warns = append(warns, diag.Warning{
				Source: "addons." + spec.Addon,
				Path:   "commands." + spec.CommandID,
				Msg:    fmt.Sprintf("cannot render function %q: %v; function skipped", spec.Name, ferr),
			})
			continue
		}
		script.WriteString(fn)
	}
	for _, a := range addons {
		text, derr := directive.RenderAllFor(o.Shell, a.Name, a.InitDirectives, directive.ContextInit, o.Getenv)
		if derr != nil {
			warns = append(warns, diag.Warning{
				Source: "addons." + a.Name,
				Msg:    fmt.Sprintf("init directives rejected: %v; init directives skipped", derr),
			})
			continue
		}
		script.WriteString(text)
	}

	if o.Stderr != nil {
		diag.Write(o.Stderr, warns)
	}
	return []byte(script.String())
}
