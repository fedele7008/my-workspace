package doctor

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/namecheck"
)

func init() {
	Register(Section{Name: "Names", Order: 40, Run: namesSection})
}

// maxRCRead caps how much of an rc file the alias scan reads.
const maxRCRead = namecheck.MaxRCRead

// nameClaim is one function name the init will define and the config key that
// decides it. Intended marks the wrapper of an override wrap, whose name is the
// wrapped command's own: shadowing that command on PATH is the point of the wrap,
// so it is no PATH-shadow finding (wrapTargets reports it instead).
type nameClaim struct {
	Name, Key string
	Intended  bool
}

// functionNames are the names the generated init defines: the entry function and
// one per add-on command, in name order.
func functionNames(st *State, env Env) []nameClaim {
	rep := st.Report(env, st.firstShell())
	var out []nameClaim
	if rep.EntryName != "" {
		out = append(out, nameClaim{Name: rep.EntryName, Key: "core.entry_name"})
	}
	for _, s := range rep.Specs {
		switch s.Kind {
		case dialect.KindOriginal:
			out = append(out, nameClaim{Name: s.Name, Key: "addons." + s.Addon + ".wraps." + s.Wrap + ".original"})
		case dialect.KindWrap, dialect.KindRefuse:
			// A refusing stub (D-25) stands in for the wrapper and shadows the
			// wrapped command on purpose just as the wrapper does.
			out = append(out, nameClaim{Name: s.Name, Key: "addons." + s.Addon + ".commands." + s.CommandID, Intended: s.Name == s.Wrap})
		default:
			out = append(out, nameClaim{Name: s.Name, Key: "addons." + s.Addon + ".commands." + s.CommandID})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// pathShadows reports the function names that are also an executable on PATH,
// and the PATH directories that did not answer in time.
func pathShadows(env Env, st *State, claims []nameClaim) []Check {
	names := make([]string, len(claims))
	for i, c := range claims {
		names[i] = c.Name
	}
	hits := st.scan.find(env, names)
	var out []Check
	for _, d := range st.scan.deadDirs(env) {
		out = append(out, Check{
			ID: "names.path-timeout", Status: Warn,
			Message: fmt.Sprintf("PATH entry %s did not answer within %s; skipped", d, env.StatTimeout.Round(time.Millisecond)),
			Fix:     fmt.Sprintf("check what is mounted at %s, or remove %s from PATH", d, d),
		})
	}
	for _, c := range claims {
		h := hits[c.Name]
		if len(h) == 0 || c.Intended {
			continue
		}
		out = append(out, Check{
			ID: "names.shadows", Status: Warn,
			Message: fmt.Sprintf("%s shadows %s on PATH", c.Name, h[0].Path),
			Fix:     fmt.Sprintf("rename it in config.yaml (%s), or keep it if intended", c.Key),
		})
	}
	return out
}

// rcAliases is the static alias scan (A7): it reads rc files as text. Nothing is
// sourced and no shell is started (T-03-30). The file list, the line pattern and
// the fish function lookup are shared with the add-on commands (namecheck), so
// both agree on what an alias clash is.
func rcAliases(env Env, st *State, claims []nameClaim) []Check {
	var out []Check
	files := namecheck.RCAliasFiles(env.Getenv, st.Shells)
	home := env.Getenv("HOME")
	for _, f := range files {
		data, err := fsutil.ReadResolved(f.Path, maxRCRead)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		for _, c := range claims {
			re := namecheck.AliasLine(f.Shell, c.Name)
			for i, line := range lines {
				if re.MatchString(line) {
					out = append(out, Check{
						ID: "names.alias", Status: Warn,
						Message: fmt.Sprintf("%s is also an alias in %s line %d", c.Name, tilde(f.Path, home), i+1),
						Fix:     fmt.Sprintf("remove the alias, or rename the function in config.yaml (%s)", c.Key),
					})
					break
				}
			}
		}
	}
	if st.HasShell(dialect.Fish) {
		for _, c := range claims {
			if p, ok := namecheck.FishFunctionFile(env.Getenv, c.Name); ok {
				out = append(out, Check{
					ID: "names.alias", Status: Warn,
					Message: fmt.Sprintf("%s is also a fish function file %s", c.Name, tilde(p, home)),
					Fix:     fmt.Sprintf("remove the alias, or rename the function in config.yaml (%s)", c.Key),
				})
			}
		}
	}
	out = append(out, Check{
		ID: "names.alias-scope", Status: OK,
		Message: "aliases checked in your rc files only; aliases from frameworks or other sourced files are not seen",
	})
	return out
}

var quotedName = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// nameWarnings turns the warnings init raised about names (dropped, invalid,
// builtin, duplicate) into checks: the function was not defined.
func nameWarnings(ws []diag.Warning) []Check {
	var out []Check
	for _, w := range ws {
		key := w.Path
		if strings.HasPrefix(w.Source, "addons.") && w.Path != "" {
			key = w.Source + "." + strings.TrimSuffix(w.Path, " (manifest default)")
		} else if key == "" {
			key = w.Source
		}
		name := key
		if q := quotedName.FindString(w.Msg); q != "" {
			if u, err := strconv.Unquote(q); err == nil && u != "" {
				name = u
			}
		}
		msg := w.Msg
		if i := strings.LastIndex(msg, "; "); i >= 0 {
			if tail := msg[i+2:]; strings.HasPrefix(tail, "function ") || strings.HasPrefix(tail, "entry function ") {
				msg = msg[:i]
			}
		}
		out = append(out, Check{
			ID: "names.dropped", Status: Warn,
			Message: fmt.Sprintf("%s: %s; the function is not defined", name, msg),
			Fix:     fmt.Sprintf("choose another name at %s in config.yaml", key),
		})
	}
	return out
}

// wrapTargets looks each loaded add-on's declared wrap targets up on PATH (A8). A
// wrap whose wrapper function init really defines is reported by the wrapper's own
// name: in override mode the shadow of the wrapped command is the user's choice
// and the line says where the original stays reachable (RESEARCH Pitfall 10), in
// side-by-side mode it names rbt-enhanced style wrapper and nothing is shadowed.
func wrapTargets(env Env, st *State) []Check {
	rep := st.Report(env, st.firstShell())
	var cmds []string
	seen := map[string]bool{}
	for _, a := range rep.Addons {
		for _, w := range a.Manifest.Wraps {
			if !seen[w.Command] {
				seen[w.Command] = true
				cmds = append(cmds, w.Command)
			}
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	// The functions init defines, by add-on and kind: a name init dropped (a tier,
	// a duplicate) is not a wrapper or an escape hatch the user can type.
	type defined struct {
		addon, name string
		kind        dialect.FuncKind
	}
	have := map[defined]bool{}
	for _, sp := range rep.Specs {
		have[defined{sp.Addon, sp.Name, sp.Kind}] = true
	}
	hits := st.scan.find(env, cmds)
	var out []Check
	for _, a := range rep.Addons {
		names := initgen.WrapNames(rep.Config, a.Name, a.Manifest)
		for _, w := range a.Manifest.Wraps {
			h := hits[w.Command]
			if len(h) == 0 {
				out = append(out, Check{
					ID: "names.wrap", Addon: a.Name, Status: Warn,
					Message: fmt.Sprintf("%s wraps %s, which is not on PATH", a.Name, w.Command),
					Fix:     fmt.Sprintf("install %s, or disable add-on %s", w.Command, a.Name),
				})
				continue
			}
			var wn *initgen.WrapName
			for i := range names {
				if names[i].Command == w.Command && have[defined{a.Name, names[i].Wrapper, dialect.KindWrap}] {
					wn = &names[i]
				}
			}
			if initgen.WrapFailsClosed(rep.Config, a.Name, w) && (wn == nil || wn.Wrapper != w.Command) {
				out = append(out, unguardedCheck(a.Name, w.Command, wn))
				continue
			}
			switch {
			case wn == nil:
				out = append(out, Check{
					ID: "names.wrap", Addon: a.Name, Status: OK,
					Message: fmt.Sprintf("%s wraps %s (%s)", a.Name, w.Command, h[0].Path),
				})
			case wn.Mode != initgen.WrapModeOverride:
				out = append(out, Check{
					ID: "names.wrap", Addon: a.Name, Status: OK,
					Message: fmt.Sprintf("%s wraps %s (%s)", matcher.Sanitize(wn.Wrapper), matcher.Sanitize(w.Command), h[0].Path),
				})
			case have[defined{a.Name, wn.Original, dialect.KindOriginal}]:
				out = append(out, Check{
					ID: "names.wrap", Addon: a.Name, Status: OK,
					Message: fmt.Sprintf("%s wraps %s (%s) on purpose; the original stays reachable as %s",
						matcher.Sanitize(wn.Wrapper), matcher.Sanitize(w.Command), h[0].Path, matcher.Sanitize(wn.Original)),
				})
			default:
				out = append(out, Check{
					ID: "names.wrap", Addon: a.Name, Status: Warn,
					Message: fmt.Sprintf("%s wraps %s (%s) but its escape hatch %s is not defined, so the original is reachable only as command %s",
						matcher.Sanitize(wn.Wrapper), matcher.Sanitize(w.Command), h[0].Path, matcher.Sanitize(wn.Original), matcher.Sanitize(w.Command)),
					Fix: fmt.Sprintf("choose another escape-hatch name at %s in config.yaml", wn.OriginalPath),
				})
			}
		}
	}
	return out
}

// unguardedCheck is the warning for a wrap that fails closed, a guard, whose
// wrapper is not the wrapped command's own name, so typing the command runs
// it unguarded (C-IN-06): side-by-side mode, a wrapper renamed away from the
// command, or a wrapper init did not define (wn nil). The fix says how to
// guard the command itself.
func unguardedCheck(addon, cmd string, wn *initgen.WrapName) Check {
	c := Check{ID: "names.wrap", Addon: addon, Status: Warn}
	cmd = matcher.Sanitize(cmd)
	switch {
	case wn == nil:
		c.Message = fmt.Sprintf("plain %s is not guarded; its guard has no usable name", cmd)
		c.Fix = fmt.Sprintf("choose a valid name at addons.%s.commands.%s", addon, cmd)
	case wn.Mode != initgen.WrapModeOverride:
		c.Message = fmt.Sprintf("plain %s is not guarded; only %s is", cmd, matcher.Sanitize(wn.Wrapper))
		c.Fix = fmt.Sprintf("to guard %s itself, set addons.%s.wraps.%s.mode: override", cmd, addon, cmd)
	default:
		c.Message = fmt.Sprintf("plain %s is not guarded; only %s is", cmd, matcher.Sanitize(wn.Wrapper))
		c.Fix = fmt.Sprintf("to guard %s itself, remove %s", cmd, wn.WrapperPath)
	}
	return c
}

func namesSection(env Env, st *State) []Check {
	if st.DirsErr != nil {
		return []Check{notChecked("names.home", st)}
	}
	rep := st.Report(env, st.firstShell())
	if rep.Panic != "" {
		return []Check{{
			ID: "names.panic", Status: Error,
			Message: "names not checked: init generation failed internally",
			Fix:     "run my-workspace init " + string(st.firstShell()) + " and report the message it prints",
		}}
	}
	claims := functionNames(st, env)
	var out []Check
	out = append(out, pathShadows(env, st, claims)...)
	out = append(out, rcAliases(env, st, claims)...)
	out = append(out, nameWarnings(rep.Warnings.Names)...)
	out = append(out, wrapTargets(env, st)...)
	return out
}
