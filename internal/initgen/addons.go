package initgen

import (
	"fmt"
	"sort"
	"time"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/directive"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// loadedAddon is an enabled add-on that answered the manifest handshake.
// InitDirectives holds the validated init directives it contributes: the
// manifest's own first, then the ones its __init verb returned (D-21).
type loadedAddon struct {
	Name, Exe      string
	Manifest       protocol.Manifest
	InitDirectives []protocol.Directive
}

// loadAddons resolves and loads the manifests of ONLY the add-ons whose config entry has
// enabled: true, in sorted name order. A disabled or unlisted add-on is never
// looked up, let alone executed (ADDON-01, T-01-33). A failure skips that
// add-on with one warning and the rest still load (D-10).
func loadAddons(cfg config.Config, dirs paths.Dirs, o Options) ([]loadedAddon, []diag.Warning) {
	names := make([]string, 0, len(cfg.Addons))
	for name, a := range cfg.Addons {
		if a.Enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	var (
		loaded []loadedAddon
		warns  []diag.Warning
	)
	skip := func(name, msg string) {
		warns = append(warns, diag.Warning{Source: "addons." + name, Msg: msg + "; add-on skipped"})
	}
	for _, name := range names {
		exe, err := addon.Resolve(name, dirs, o.Getenv("PATH"))
		if err != nil {
			skip(name, err.Error())
			continue
		}
		// LoadManifest answers from the stat-keyed cache and runs the handshake
		// only on a miss (D-12).
		env := HandshakeEnv(name, dirs, o)
		m, err := addon.LoadManifest(name, exe, dirs, env, timeoutOf(cfg))
		if err != nil {
			skip(name, "manifest handshake failed: "+err.Error())
			continue
		}
		la := loadedAddon{Name: name, Exe: exe, Manifest: m}
		// A failure of either init source skips only that source's directives:
		// the add-on's functions still register and the shell still starts (D-21).
		// Both sources are validated all or nothing in ContextInit (T-01-28).
		if len(m.Init.Directives) > 0 {
			if verr := directive.Validate(m.Init.Directives, directive.ContextInit, name); verr != nil {
				warns = append(warns, diag.Warning{Source: "addons." + name,
					Msg: "manifest init directives rejected: " + verr.Error() + "; skipped"})
			} else {
				la.InitDirectives = append(la.InitDirectives, m.Init.Directives...)
			}
		}
		// __init runs on every init (Phase 1 has no whole-init cache, Phase 6), and
		// only for an enabled add-on whose manifest asks for it. It is bounded by
		// core.addon_timeout and a 64 KiB cap (T-01-42). A failure is reported as an
		// add-on warning, so the last-good snapshot guard sees it like any other
		// skipped add-on piece.
		if m.Init.Emit {
			ds, ierr := addon.InitDirectives(exe, env, o.Shell, timeoutOf(cfg))
			if ierr == nil {
				ierr = directive.Validate(ds, directive.ContextInit, name)
			}
			if ierr != nil {
				warns = append(warns, diag.Warning{Source: "addons." + name,
					Msg: "__init " + ierr.Error() + "; init directives skipped"})
			} else {
				la.InitDirectives = append(la.InitDirectives, ds...)
			}
		}
		loaded = append(loaded, la)
	}
	return loaded, warns
}

func timeoutOf(cfg config.Config) time.Duration {
	if cfg.Core.AddonTimeout > 0 {
		return cfg.Core.AddonTimeout
	}
	return config.Default().Core.AddonTimeout
}

// HandshakeEnv is the protocol environment for the manifest call: the contract
// variables plus the few ordinary ones an add-on needs to find its way around.
// `my-workspace addons` builds the same environment, so a handshake behaves the
// same wherever it happens.
func HandshakeEnv(name string, dirs paths.Dirs, o Options) []string {
	env := []string{
		fmt.Sprintf("%s=%d", protocol.EnvProtocol, protocol.Version),
		protocol.EnvCore + "=" + o.CorePath,
		protocol.EnvAddon + "=" + name,
		protocol.EnvShell + "=" + string(o.Shell),
		protocol.EnvConfigDir + "=" + dirs.Config,
		protocol.EnvStateDir + "=" + dirs.State,
		protocol.EnvCacheDir + "=" + dirs.Cache,
		protocol.EnvAddonDir + "=" + dirs.Addon,
		protocol.EnvAddonConfig + "=" + dirs.Config + "/" + name + ".yaml",
	}
	for _, k := range []string{"HOME", "PATH", "TMPDIR", "LANG"} {
		if v := o.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}
