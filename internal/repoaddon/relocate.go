package repoaddon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/pflag"

	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names: []string{"relocate"},
		run:   runRelocate,
		spec:  func() addonsdk.CommandSpec { return relocateSpec(&relocateOptions{}) },
	})
}

// relocateOptions holds the values of `repo relocate`'s flags.
type relocateOptions struct {
	dryRun, includeMissing bool
}

// relocateSpec is the one definition of `repo relocate`: its flag set bound to o,
// and the text of its help and usage errors (D-01, D-02).
func relocateSpec(o *relocateOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("relocate", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.BoolVar(&o.dryRun, "dry-run", false, "show what would change; write nothing")
	fs.BoolVar(&o.includeMissing, "include-missing", false, "also repoint profiles whose new folder does not exist yet")
	return addonsdk.CommandSpec{
		Sub:      "relocate",
		Summary:  "repoint every profile under a folder you renamed; files are not moved",
		Usage:    "relocate <old-dir> <new-dir> [--dry-run] [--include-missing]",
		Examples: []string{"relocate ~/work ~/code --dry-run", "relocate ~/work ~/code"},
		Flags:    fs,
		MinArgs:  2,
		MaxArgs:  2,
	}
}

// settingsHint is the command that opens the add-on's settings in the core's
// config.yaml, which only the core writes.
const settingsHint = "my-workspace config edit repo --file settings"

// runRelocate is `repo relocate <old-dir> <new-dir>`: after a folder that holds
// checkouts was renamed or moved by hand, it repoints every profile whose parent
// is old-dir or below it to the same place under new-dir, in one locked write of
// repo.yaml. It moves no file. A profile is repointed only when its new place
// exists and holds a .git (--include-missing also takes a place that does not
// exist yet); every other one is reported as skipped with the reason. --dry-run
// prints the same report and writes nothing. Matching is lexical on the stored
// parent, since the old folder usually no longer exists. config.yaml is the
// core's file and an add-on never writes it, so a work_root that pointed into the
// old folder is only reported, with the new value and the command to change it.
func runRelocate(a *App, args []string) int {
	var o relocateOptions
	rest, code, done := relocateSpec(&o).Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	oldDir, err := absPath(rest[0], a.Home)
	if err != nil {
		a.errSub("relocate", "%v\n", err)
		return 1
	}
	newDir, err := absPath(rest[1], a.Home)
	if err != nil {
		a.errSub("relocate", "%v\n", err)
		return 1
	}
	oldShown, newShown := CollapseHome(oldDir, a.Home), CollapseHome(newDir, a.Home)
	fi, err := os.Stat(newDir)
	switch {
	case err != nil:
		a.errSub("relocate", "%s does not exist; rename the folder first, then run relocate\n", newShown)
		return 1
	case !fi.IsDir():
		a.errSub("relocate", "%s is not a directory\n", newShown)
		return 1
	case oldDir == newDir:
		a.errSub("relocate", "%s and %s are the same folder; nothing to do\n", oldShown, newShown)
		return 1
	}

	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errRepo("%s\n", w)
	}

	arrow := a.Ctx.Symbols().Arrow
	res, err := a.Store.UpdateEach(func(p Profile) (Profile, error) {
		rel, ok := within(oldDir, filepath.Clean(ExpandHome(p.Parent, a.Home)))
		if !ok {
			return p, nil
		}
		newParent := filepath.Join(newDir, filepath.FromSlash(rel))
		newPath := filepath.Join(newParent, p.Dir)
		shown := CollapseHome(newPath, a.Home)
		if _, err := os.Stat(newPath); err != nil {
			if !o.includeMissing {
				return p, fmt.Errorf("%s does not exist (--include-missing repoints it anyway)", shown)
			}
		} else if _, err := os.Lstat(filepath.Join(newPath, ".git")); err != nil {
			return p, fmt.Errorf("%s is not a git clone (no .git)", shown)
		}
		p.Parent = CollapseHome(newParent, a.Home)
		return p, nil
	}, o.dryRun)
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}

	if len(res) == 0 {
		msg := "no profile lives in or under " + oldShown
		if ps, _, err := a.Store.Load(); err == nil {
			for _, p := range ps {
				if filepath.Clean(p.Path(a.Home)) == oldDir {
					msg += fmt.Sprintf("; %s is the folder of %s itself: use %s edit %s --path <new-folder>",
						oldShown, p.Name(), a.name("repo"), ShellArg(p.Name()))
					break
				}
			}
		}
		a.errSub("relocate", "%s\n", msg)
		return 1
	}

	moved, skipped := 0, 0
	for _, r := range res {
		name := r.Old.Name()
		if r.Err != nil {
			skipped++
			verb := "skipped"
			if o.dryRun {
				verb = "would skip"
			}
			a.errf("%s %s: %s\n", verb, name, r.Err)
			continue
		}
		moved++
		verb := "repointed"
		if o.dryRun {
			verb = "would repoint"
		}
		a.errf("%s %s: %s %s %s\n", verb, name,
			CollapseHome(r.Old.Path(a.Home), a.Home), arrow, CollapseHome(r.New.Path(a.Home), a.Home))
		if !o.dryRun {
			if err := Rename(a.Ctx.StateDir, r.Old.Path(a.Home), r.New.Path(a.Home)); err != nil {
				a.errRepo("warning: cannot move the recent-use entry of %s: %v\n", name, err)
			}
		}
	}

	var line string
	switch {
	case o.dryRun && skipped > 0:
		line = fmt.Sprintf("dry run: %s would be repointed, %d skipped; nothing written", plural(moved, "profile"), skipped)
	case o.dryRun:
		line = fmt.Sprintf("dry run: %s would be repointed; nothing written", plural(moved, "profile"))
	case skipped > 0:
		line = fmt.Sprintf("relocated %s, skipped %d", plural(moved, "profile"), skipped)
	default:
		line = "relocated " + plural(moved, "profile")
	}
	fmt.Fprintln(a.Stderr, line)

	if moved > 0 {
		a.workRootHint(st, oldDir, newDir)
	}
	if moved == 0 {
		return 1
	}
	return 0
}

// absPath expands a leading ~, makes the path absolute against the current
// directory and cleans it.
func absPath(arg, home string) (string, error) {
	abs, err := filepath.Abs(ExpandHome(arg, home))
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// plural is "1 profile" or "N profiles".
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// workRootHint says what to do about work_root when it points into the folder
// that was relocated: where new clones go now, and the new value to set. It only
// prints; config.yaml is the core's file, which an add-on never opens for writing.
func (a *App) workRootHint(st Settings, oldDir, newDir string) {
	rel, ok := within(oldDir, st.WorkRoot)
	if !ok {
		return
	}
	next := CollapseHome(filepath.Join(newDir, filepath.FromSlash(rel)), a.Home)
	cur := CollapseHome(st.WorkRoot, a.Home)
	switch {
	case !workRootSet(a.Ctx.Settings, a.Home):
		a.errf("work_root is not set, so new clones go to %s (the default); to clone into %s instead, set work_root with: %s\n",
			cur, next, settingsHint)
	case rel == "":
		a.errf("work_root is %s; new clones still go there. Change it to %s with: %s\n", cur, next, settingsHint)
	default:
		a.errf("work_root (%s) is under %s; new clones still go there. Change it to %s with: %s\n",
			cur, CollapseHome(oldDir, a.Home), next, settingsHint)
	}
}

// workRootSet reports whether addons.repo.settings holds a usable work_root: an
// absent, empty, mistyped or relative one is unset (LoadSettings then uses the
// default).
func workRootSet(settings json.RawMessage, home string) bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal(settings, &raw) != nil {
		return false
	}
	var root string
	if json.Unmarshal(raw["work_root"], &root) != nil {
		return false
	}
	return root != "" && filepath.IsAbs(ExpandHome(root, home))
}
