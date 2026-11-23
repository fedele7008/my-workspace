package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/rchook"
)

func init() {
	Register(Section{Name: "Names", Order: 40, Run: namesSection})
}

// maxRCRead caps how much of an rc file the alias scan reads.
const maxRCRead = 1 << 20

// nameClaim is one function name the init will define and the config key that
// decides it.
type nameClaim struct{ Name, Key string }

// functionNames are the names the generated init defines: the entry function and
// one per add-on command, in name order.
func functionNames(st *State, env Env) []nameClaim {
	rep := st.Report(env, st.firstShell())
	var out []nameClaim
	if rep.EntryName != "" {
		out = append(out, nameClaim{rep.EntryName, "core.entry_name"})
	}
	for _, s := range rep.Specs {
		out = append(out, nameClaim{s.Name, "addons." + s.Addon + ".commands." + s.CommandID})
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
		if len(h) == 0 {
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

// aliasFile is a file whose lines are scanned for aliases of a shell.
type aliasFile struct {
	path string
	sh   dialect.Shell
}

// rcAliasFiles are the files the static alias scan reads for the present shells:
// bash ~/.bashrc and ~/.bash_aliases, the zsh rc target, fish's config.fish.
func rcAliasFiles(env Env, st *State) []aliasFile {
	var out []aliasFile
	home := env.Getenv("HOME")
	for _, sh := range st.Shells {
		switch sh {
		case dialect.Bash:
			out = append(out, aliasFile{filepath.Join(home, ".bashrc"), sh}, aliasFile{filepath.Join(home, ".bash_aliases"), sh})
		default:
			if p, err := rchook.TargetFor(sh, env.Getenv); err == nil {
				out = append(out, aliasFile{p, sh})
			}
		}
	}
	return out
}

// aliasLine is the pattern of a line that defines name as an alias in sh's rc.
func aliasLine(sh dialect.Shell, name string) *regexp.Regexp {
	q := regexp.QuoteMeta(name)
	if sh == dialect.Fish {
		return regexp.MustCompile(`^\s*(?:alias|abbr(?:\s+(?:-a|--add))?)\s+` + q + `(?:\s|=|$)`)
	}
	return regexp.MustCompile(`^\s*alias\s+(?:-\S+\s+)*` + q + `=`)
}

// fishFunctionsDir is $XDG_CONFIG_HOME/fish/functions (default ~/.config).
func fishFunctionsDir(env Env) string {
	if x := env.Getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "fish", "functions")
	}
	return filepath.Join(env.Getenv("HOME"), ".config", "fish", "functions")
}

// rcAliases is the static alias scan (A7): it reads rc files as text. Nothing is
// sourced and no shell is started (T-03-30).
func rcAliases(env Env, st *State, claims []nameClaim) []Check {
	var out []Check
	files := rcAliasFiles(env, st)
	home := env.Getenv("HOME")
	for _, f := range files {
		data, err := fsutil.ReadResolved(f.path, maxRCRead)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		for _, c := range claims {
			re := aliasLine(f.sh, c.Name)
			for i, line := range lines {
				if re.MatchString(line) {
					out = append(out, Check{
						ID: "names.alias", Status: Warn,
						Message: fmt.Sprintf("%s is also an alias in %s line %d", c.Name, tilde(f.path, home), i+1),
						Fix:     fmt.Sprintf("remove the alias, or rename the function in config.yaml (%s)", c.Key),
					})
					break
				}
			}
		}
	}
	if st.HasShell(dialect.Fish) {
		dir := fishFunctionsDir(env)
		for _, c := range claims {
			p := filepath.Join(dir, c.Name+".fish")
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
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

// wrapTargets looks each loaded add-on's declared wrap targets up on PATH (A8).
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
	hits := st.scan.find(env, cmds)
	var out []Check
	for _, a := range rep.Addons {
		for _, w := range a.Manifest.Wraps {
			if h := hits[w.Command]; len(h) > 0 {
				out = append(out, Check{
					ID: "names.wrap", Addon: a.Name, Status: OK,
					Message: fmt.Sprintf("%s wraps %s (%s)", a.Name, w.Command, h[0].Path),
				})
				continue
			}
			out = append(out, Check{
				ID: "names.wrap", Addon: a.Name, Status: Warn,
				Message: fmt.Sprintf("%s wraps %s, which is not on PATH", a.Name, w.Command),
				Fix:     fmt.Sprintf("install %s, or disable add-on %s", w.Command, a.Name),
			})
		}
	}
	return out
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
