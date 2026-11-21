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

	entry, rerr := o.Shell.RenderEntry(o.CorePath, cfg.Core.EntryName)
	if rerr != nil {
		warns = append(warns, diag.Warning{
			Source: "config.yaml",
			Path:   "core.entry_name",
			Msg:    fmt.Sprintf("invalid name %q; entry function not defined", cfg.Core.EntryName),
		})
	} else {
		script.WriteString(entry)
	}

	if o.Stderr != nil {
		diag.Write(o.Stderr, warns)
	}
	return []byte(script.String())
}
