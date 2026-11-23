package doctor

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"my-workspace/internal/backup"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/internal/paths"
	"my-workspace/internal/rchook"
	"my-workspace/pkg/protocol"
)

// Fix is one repair of the core setup. What is the one line shown in the plan,
// Preview prints the exact change (nil when What says it all) and Apply makes it.
// Nothing here is run before the user agreed (D-22).
type Fix struct {
	What    string
	Apply   func() error
	Preview func(w io.Writer)

	// Backup is the session every hook fix of one plan saves rc files into; nil
	// for the other fixes. Use BackupDir to find out whether it was used.
	Backup *backup.Session
}

// BackupDir is the backup folder the applied fixes created, or "" when none was
// (the session is shared, so any fix that carries it will do).
func BackupDir(fixes []Fix) string {
	for _, f := range fixes {
		if f.Backup != nil && f.Backup.Used() {
			return f.Backup.Dir()
		}
	}
	return ""
}

// initFixCommand is the fix text the init-freshness check gives for a missing,
// unusable or changed snapshot; it is how PlanFixes recognises a snapshot
// problem it can repair (a broken config.yaml or an internal error carry other
// text and are not repaired here).
const initFixCommand = "my-workspace doctor --fix"

// PlanFixes plans the repairs of the core problems in cs, in the order they must
// be applied: the starter config.yaml, then the rc hook of each shell whose hook
// is missing or out of date, then the init snapshot of each shell that has, or
// after this plan will have, a hook and whose snapshot is not known to be up to
// date. Only the Config and Shell hook checks are looked at; add-on checks never
// produce a fix, so an add-on's data (repos, profiles, history) is never touched
// (D-22).
//
// A shell hooked by this very plan has no init check in cs (init freshness is
// measured only for shells that already have a hook), yet its snapshot is
// refreshed too, so the report that follows the fixes has no init warning for it.
//
// Planning reads files and changes nothing. A shell whose rc file cannot be
// planned (damaged marker block, not a regular file) is left alone: its check
// keeps saying what is wrong.
func PlanFixes(env Env, cs []Check) ([]Fix, error) {
	env = env.withDefaults()
	dirs, _, err := paths.Resolve(env.Getenv)
	if err != nil {
		return nil, err
	}
	home := env.Getenv("HOME")
	var fixes []Fix

	// 1. config.yaml: only the missing file, never an existing one. The check is
	// the trigger; the file is looked at again so a stale report cannot plan an
	// overwrite (WriteStarter would refuse anyway).
	for _, c := range cs {
		if c.ID != "config.file" || c.Status != Warn {
			continue
		}
		path := filepath.Join(dirs.Config, config.FileName)
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		fixes = append(fixes, Fix{
			What: "create config.yaml (starter file)",
			Preview: func(w io.Writer) {
				fmt.Fprintf(w, "--- %s\n+ a commented starter config (schema 1, no add-ons enabled)\n", tilde(path, home))
			},
			Apply: func() error {
				_, err := config.WriteStarter(dirs.Config)
				return err
			},
		})
		break
	}

	// 2. hooks. One backup session for the whole run.
	session := backup.New(dirs.State, time.Now())
	willHook := map[dialect.Shell]bool{}
	present := map[dialect.Shell]bool{}
	for _, c := range cs {
		sh, ok := shellOfCheck(c, "hook.")
		if !ok || c.Section != "Shell hook" {
			continue
		}
		present[sh] = true
		if c.Status == OK {
			willHook[sh] = true
			continue
		}
		plan, err := rchook.PlanInstall(sh, env.CorePath, env.Getenv)
		if err != nil || !plan.Action.Changes() {
			continue
		}
		willHook[sh] = true
		fixes = append(fixes, Fix{
			What:    fmt.Sprintf("install the hook in %s", tilde(plan.Path, home)),
			Backup:  session,
			Preview: func(w io.Writer) { rchook.Preview(w, plan, home) },
			Apply:   func() error { return rchook.Apply(plan, session) },
		})
	}

	// 3. init snapshots. MW_DISABLE makes Generate a no-op, so nothing is planned
	// that could not take effect.
	if v := env.Getenv(protocol.EnvDisable); v != "" && v != "0" {
		return fixes, nil
	}
	stale := map[dialect.Shell]bool{}
	hasInit := map[dialect.Shell]bool{}
	for _, c := range cs {
		sh, ok := shellOfCheck(c, "init.")
		if !ok {
			continue
		}
		hasInit[sh] = true
		if c.Status != OK && c.Fix == initFixCommand {
			stale[sh] = true
		}
	}
	for _, sh := range shellOrder {
		if !present[sh] || !willHook[sh] || (hasInit[sh] && !stale[sh]) {
			continue
		}
		sh := sh
		fixes = append(fixes, Fix{
			What: fmt.Sprintf("refresh the init snapshot for %s", sh),
			Preview: func(w io.Writer) {
				fmt.Fprintf(w, "the saved init for %s in %s is rewritten from the current configuration\n",
					sh, tilde(dirs.Cache, home))
			},
			Apply: func() error {
				initgen.Generate(initgen.Options{
					Shell:       sh,
					CorePath:    env.CorePath,
					CoreVersion: env.CoreVersion,
					Getenv:      env.Getenv,
					Stderr:      io.Discard,
				})
				return nil
			},
		})
	}
	return fixes, nil
}

// shellOfCheck is the shell of a check whose ID is prefix+shell ("hook.bash").
func shellOfCheck(c Check, prefix string) (dialect.Shell, bool) {
	if !strings.HasPrefix(c.ID, prefix) {
		return "", false
	}
	sh, err := dialect.Parse(strings.TrimPrefix(c.ID, prefix))
	return sh, err == nil
}
