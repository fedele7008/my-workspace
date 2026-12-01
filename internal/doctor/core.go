package doctor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/rchook"
	"my-workspace/pkg/protocol"
)

func init() {
	Register(Section{Name: "Shell hook", Order: 10, Run: shellHookSection})
	Register(Section{Name: "Config", Order: 20, Run: configSection})
	Register(Section{Name: "Add-ons", Order: 30, Run: addonsSection})
}

const homeFix = "set HOME to your home directory (an absolute path)"

// notChecked is the one line of a section that cannot run because HOME does not
// resolve; the Config section names the problem itself.
func notChecked(id string, st *State) Check {
	return Check{
		ID: id, Status: Error,
		Message: "not checked: " + st.DirsErr.Error(),
		Fix:     homeFix,
	}
}

// tilde shows path with the home directory as ~.
func tilde(path, home string) string {
	if home != "" && strings.HasPrefix(path, home+"/") {
		return "~/" + strings.TrimPrefix(path, home+"/")
	}
	return path
}

// hookFix is the command that installs the hook for sh.
func hookFix(sh dialect.Shell) string { return "my-workspace hook install " + string(sh) }

// shellHookSection reports, for each shell found on PATH, whether its rc file
// holds the hook and whether the init a new shell would run still equals the
// snapshot its last start saved. It reads the rc files as text only.
func shellHookSection(env Env, st *State) []Check {
	if st.DirsErr != nil {
		return []Check{notChecked("hook.home", st)}
	}
	if len(st.Shells) == 0 {
		return []Check{{
			ID: "hook.shells", Status: Warn,
			Message: "none of bash, zsh, fish found on PATH",
			Fix:     "install bash, zsh or fish, or add its directory to PATH",
		}}
	}
	home := env.Getenv("HOME")
	var out []Check
	var missing []int // indexes in out of the "no hook" warnings
	var hooked []dialect.Shell
	for _, sh := range st.Shells {
		stt, err := rchook.Detect(sh, env.CorePath, env.Getenv)
		switch {
		case err != nil:
			c := Check{ID: "hook." + string(sh), Status: Error, Message: fmt.Sprintf("%s: %v", sh, err)}
			if errors.Is(err, rchook.ErrUnterminated) && stt.Path != "" {
				c.Fix = fmt.Sprintf("edit %s: remove the stray my-workspace marker line, then run %s", stt.Path, hookFix(sh))
			} else {
				c.Fix = fmt.Sprintf("make the rc file readable and a regular file, then run %s", hookFix(sh))
			}
			out = append(out, c)
		case stt.Installed && stt.Managed && !stt.Stale:
			hooked = append(hooked, sh)
			out = append(out, Check{ID: "hook." + string(sh), Status: OK,
				Message: fmt.Sprintf("%s: hook installed in %s", sh, tilde(stt.Path, home))})
		case stt.Installed && !stt.Managed:
			hooked = append(hooked, sh)
			out = append(out, Check{ID: "hook." + string(sh), Status: OK,
				Message: fmt.Sprintf("%s: hook line %d in %s (not managed by hook install)", sh, stt.Line, tilde(stt.Path, home))})
		case stt.Installed && stt.Stale:
			hooked = append(hooked, sh)
			out = append(out, Check{ID: "hook." + string(sh), Status: Warn,
				Message: fmt.Sprintf("%s: hook block in %s is out of date", sh, tilde(stt.Path, home)),
				Fix:     hookFix(sh)})
		default:
			missing = append(missing, len(out))
			out = append(out, Check{ID: "hook." + string(sh), Status: Warn,
				Message: fmt.Sprintf("%s: no hook in %s", sh, tilde(stt.Path, home)),
				Fix:     hookFix(sh)})
		}
	}
	// A missing hook is an error when no shell has one at all, else a warning.
	if len(hooked) == 0 {
		for _, i := range missing {
			out[i].Status = Error
		}
	}
	for _, sh := range hooked {
		if sh == dialect.Bash {
			out = append(out, loginBash(env)...)
		}
	}
	for _, sh := range hooked {
		out = append(out, initFreshness(env, st, sh))
	}
	return out
}

// loginBash checks that a login bash would load ~/.bashrc (Pitfall 3): a login
// shell reads the first of ~/.bash_profile, ~/.bash_login and ~/.profile and
// never ~/.bashrc by itself, so that file must mention .bashrc. Static reading
// only; doctor never edits a profile file.
func loginBash(env Env) []Check {
	home := env.Getenv("HOME")
	var profile string
	for _, n := range []string{".bash_profile", ".bash_login", ".profile"} {
		p := filepath.Join(home, n)
		if _, err := os.Stat(p); err == nil {
			profile = p
			break
		}
	}
	if profile != "" {
		data, err := fsutil.ReadResolved(profile, maxRCRead)
		if err != nil || strings.Contains(string(data), ".bashrc") {
			return nil // loads it, or cannot be read: nothing to say
		}
	}
	read, target := "no profile file", "~/.bash_profile"
	if profile != "" {
		read = tilde(profile, home)
		target = read
	}
	return []Check{{
		ID: "hook.login-bash", Status: Warn,
		Message: fmt.Sprintf("login bash shells read %s and will not load ~/.bashrc", read),
		Fix:     fmt.Sprintf("add to %s: [ -f ~/.bashrc ] && . ~/.bashrc", target),
	}}
}

// initFreshness compares the init a new shell would run now with the snapshot
// the last shell start saved (A16). A running shell with stale functions cannot
// be seen yet.
func initFreshness(env Env, st *State, sh dialect.Shell) Check {
	id := "init." + string(sh)
	const fix = "my-workspace doctor --fix"
	rep := st.Report(env, sh)
	if rep.Panic != "" {
		return Check{ID: id, Status: Error,
			Message: fmt.Sprintf("%s: init generation failed internally", sh),
			Fix:     fmt.Sprintf("run my-workspace init %s and report the message it prints", sh)}
	}
	if rep.Broken != nil {
		// A shell replays its last good init from a config that does not parse;
		// the Config section reports the broken file.
		return Check{ID: id, Status: Warn,
			Message: fmt.Sprintf("%s: init freshness not checked: config.yaml does not parse", sh),
			Fix:     fmt.Sprintf("edit %s line %d", st.ConfigPath, rep.Broken.Line)}
	}
	lg, _, err := initgen.ReadLastGood(st.Dirs.Cache, sh)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Check{ID: id, Status: Warn, Message: fmt.Sprintf("%s: no init snapshot yet", sh), Fix: fix}
	case err != nil:
		return Check{ID: id, Status: Warn, Message: fmt.Sprintf("%s: the init snapshot is unusable", sh), Fix: fix}
	case lg.Script != rep.Script:
		return Check{ID: id, Status: Warn,
			Message: fmt.Sprintf("%s: init output changed since the last %s started", sh, sh), Fix: fix}
	}
	return Check{ID: id, Status: OK, Message: fmt.Sprintf("%s: init up to date", sh)}
}

// configSection reports config.yaml: missing, unusable (file and line, never a
// value), valid with its load warnings, and the MW_DISABLE switch.
func configSection(env Env, st *State) []Check {
	var out []Check
	if st.DirsErr != nil {
		out = append(out, Check{ID: "config.home", Status: Error, Message: st.DirsErr.Error(), Fix: homeFix})
	} else {
		out = append(out, configFile(st)...)
	}
	if v := env.Getenv("MW_DISABLE"); v != "" && v != "0" {
		out = append(out, Check{ID: "config.disabled", Status: Warn,
			Message: "MW_DISABLE is set: new shells register no functions",
			Fix:     "unset MW_DISABLE"})
	}
	return out
}

func configFile(st *State) []Check {
	var broken *config.BrokenError
	switch {
	case errors.As(st.ConfigErr, &broken):
		fix := "edit " + st.ConfigPath
		if broken.Line > 0 {
			fix = fmt.Sprintf("edit %s line %d", st.ConfigPath, broken.Line)
		}
		return []Check{{ID: "config.file", Status: Error, Message: broken.Error(), Fix: fix}}
	case st.ConfigErr != nil:
		return []Check{{ID: "config.file", Status: Error, Message: st.ConfigErr.Error(),
			Fix: "make " + st.ConfigPath + " a readable regular file you own"}}
	case st.ConfigMissing:
		return []Check{{ID: "config.file", Status: Warn,
			Message: fmt.Sprintf("config.yaml not found in %s", st.Dirs.Config),
			Fix:     "my-workspace config init"}}
	}
	out := []Check{{ID: "config.file", Status: OK,
		Message: fmt.Sprintf("config.yaml valid (schema %d)", st.Config.Schema)}}
	for _, w := range st.ConfigWarns {
		fix := "edit " + st.ConfigPath
		if w.Line > 0 {
			fix = fmt.Sprintf("edit %s line %d", st.ConfigPath, w.Line)
		}
		out = append(out, Check{ID: "config.warning", Status: Warn, Message: warningText(w.Line, w.Path, w.Msg), Fix: fix})
	}
	return out
}

// warningText is "line N: path: message" with the empty parts left out.
func warningText(line int, path, msg string) string {
	var parts []string
	if line > 0 {
		parts = append(parts, fmt.Sprintf("line %d", line))
	}
	if path != "" {
		parts = append(parts, path)
	}
	parts = append(parts, msg)
	return strings.Join(parts, ": ")
}

// addonsSection reports each enabled add-on: resolved, manifest valid and
// protocol compatible, or the reason it is not.
func addonsSection(env Env, st *State) []Check {
	if st.DirsErr != nil {
		return []Check{notChecked("addons.home", st)}
	}
	var broken *config.BrokenError
	if errors.As(st.ConfigErr, &broken) {
		return []Check{{ID: "addons.config", Status: Warn,
			Message: "add-ons not checked: config.yaml does not parse",
			Fix:     fmt.Sprintf("edit %s line %d", st.ConfigPath, broken.Line)}}
	}
	rep := st.Report(env, st.firstShell())
	if rep.Panic != "" {
		return []Check{{ID: "addons.panic", Status: Error,
			Message: "add-ons not checked: init generation failed internally",
			Fix:     "run my-workspace init " + string(st.firstShell()) + " and report the message it prints"}}
	}
	var out []Check
	for _, a := range rep.Addons {
		out = append(out, Check{ID: "addons.loaded", Addon: a.Name, Status: OK,
			Message: fmt.Sprintf("%s %s: protocol %d", a.Name, a.Manifest.Version, a.Manifest.Protocol)})
		if c, ok := featuresCheck(a.Name, a.Manifest.Features); ok {
			out = append(out, c)
		}
	}
	for _, w := range rep.Warnings.Addons {
		name := strings.TrimPrefix(w.Source, "addons.")
		msg := strings.TrimSuffix(w.Msg, "; add-on skipped")
		fix := fmt.Sprintf("reinstall my-workspace-%s from a release that speaks this protocol, or set addons.%s.enabled: false", name, name)
		if strings.Contains(msg, "not found") {
			fix = fmt.Sprintf("install my-workspace-%s into %s, or set addons.%s.enabled: false", name, st.Dirs.Addon, name)
		}
		out = append(out, Check{ID: "addons.problem", Addon: name, Status: Error,
			Message: fmt.Sprintf("%s: %s", name, msg), Fix: fix})
	}
	out = append(out, markChecks(rep)...)
	out = append(out, stubChecks(rep)...)
	if len(out) == 0 {
		out = append(out, Check{ID: "addons.none", Status: OK, Message: "no add-ons enabled"})
	}
	return out
}

// markChecks warns, for each loaded add-on, about every wrap its manifest
// declares fail_closed that config.yaml does not mark fail_closed: true
// (C-CR-03). The mark is what makes init refuse the wrapped command at a
// shell start where the add-on has never loaded (a new machine, a wiped state
// dir); `addons enable` writes it, also for an add-on already enabled.
func markChecks(rep initgen.Report) []Check {
	var out []Check
	for _, a := range rep.Addons {
		for _, w := range a.Manifest.Wraps {
			if !w.FailClosed || rep.Config.MarkedFailClosed(a.Name, w.Command) {
				continue
			}
			out = append(out, Check{ID: "addons.failclosed-mark", Addon: a.Name, Status: Warn,
				Message: fmt.Sprintf("%s is not marked fail_closed in config.yaml", matcher.Sanitize(w.Command)),
				Fix:     fmt.Sprintf("run my-workspace addons enable %s; it adds the mark", a.Name)})
		}
	}
	return out
}

// stubChecks says, for each add-on that did not load but has a fail-closed
// record entry (D-25), what init defines in its place: each wrapped command
// refuses until the add-on loads, with the escape hatch that still reaches the
// real command, and a declared prompt function shows an unknown cluster
// ([k8s:?]) instead of failing. The add-on's own problem is the check above.
func stubChecks(rep initgen.Report) []Check {
	var out []Check
	for _, a := range rep.Stubs {
		var refusing []string
		orig, wrapped := "", ""
		for _, s := range rep.Specs {
			if s.Addon != a.Name || s.Kind != dialect.KindRefuse {
				continue
			}
			refusing = append(refusing, s.Name)
			if orig == "" {
				orig, wrapped = s.Original, s.Wrap
				if orig == "" {
					orig = "command " + s.Wrap
				}
			}
		}
		if len(refusing) == 0 {
			continue
		}
		msg := fmt.Sprintf("%s did not load: %s refuses (fails closed)", a.Name, strings.Join(refusing, ", "))
		if a.Manifest.Prompt != nil {
			msg += fmt.Sprintf("; mw_%s_prompt shows [k8s:?]", strings.ReplaceAll(a.Name, "-", "_"))
		}
		out = append(out, Check{ID: "addons.stub", Addon: a.Name, Status: Warn, Message: msg,
			Fix: fmt.Sprintf("fix the %s problem above; until then the real %s stays reachable as %s", a.Name, wrapped, orig)})
	}
	return out
}

// featuresCheck is the one warning for a loaded add-on whose manifest does not
// declare help, complete or both (D-10). A feature is a claim the add-on makes;
// the warning only tells the user what to expect and never stops the add-on: its
// functions are defined as for any other. ok is false when both are declared.
func featuresCheck(name string, features []string) (Check, bool) {
	var missing []string
	for _, f := range []string{protocol.FeatureHelp, protocol.FeatureComplete} {
		if !slices.Contains(features, f) {
			missing = append(missing, f)
		}
	}
	if len(missing) == 0 {
		return Check{}, false
	}
	return Check{ID: "addons.features", Addon: name, Status: Warn,
		Message: fmt.Sprintf("%s does not declare %s; -h or Tab may not work for its functions", name, strings.Join(missing, ", ")),
		Fix:     fmt.Sprintf("update add-on %s, or ask its author to support protocol help and completion", name)}, true
}
