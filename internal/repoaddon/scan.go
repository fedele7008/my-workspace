package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
)

func init() {
	register(subcommand{
		names: []string{"scan"},
		usage: "repo scan [DIR] [--depth N] [--yes]\n" +
			"                        find existing clones under DIR (default: work_root) and register the new ones with --yes",
		run: runScan,
	})
}

// inspectFn is Inspect; unit tests replace it so they never run git.
var inspectFn = Inspect

// defaultScanDepth is how many levels below the scanned directory a clone may
// sit: ~/work/prod-7.2 is level 1, ~/work/prod/7.10 level 2.
const defaultScanDepth = 2

// scanHeader names the table's columns.
var scanHeader = []string{"status", "project", "version", "ref", "ref_type", "path", "remote"}

// scanRow is one clone found by the walk. Status is `new`, `registered` or
// `skipped: <message>`.
type scanRow struct {
	Checkout
	Project, Version, Status string
}

// gitEntryExists reports whether dir holds a `.git` entry, file or directory (a
// worktree or a submodule checkout has a file).
func gitEntryExists(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// walkClones returns the clone directories under root and warnings for the
// directories it could not read. It is pure filesystem work: a directory that
// holds a `.git` entry is a clone and is not descended into, names starting
// with "." are skipped (that includes the hidden `.mw-clone-*` temporary
// directories of an unfinished clone), and a symlinked directory is never
// followed. root is depth 0 and may itself be a clone; a clone may sit at most
// depth levels below it (T-02-33).
func walkClones(root string, depth int) ([]string, []string) {
	if gitEntryExists(root) {
		return []string{root}, nil
	}
	var clones, warns []string
	var walk func(dir string, level int)
	walk = func(dir string, level int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			warns = append(warns, matcher.Sanitize(fmt.Sprintf("cannot read %s: %v", dir, err)))
			return
		}
		for _, e := range entries {
			// DirEntry.IsDir is false for a symlink, so a link to a directory is
			// never followed.
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			child := filepath.Join(dir, e.Name())
			switch {
			case gitEntryExists(child):
				clones = append(clones, child)
			case level+1 < depth:
				walk(child, level+1)
			}
		}
	}
	walk(root, 0)
	return clones, warns
}

// realPath resolves symlinks so two spellings of one directory compare equal; a
// path that cannot be resolved is only cleaned.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// profileOf is the profile `repo scan --yes` registers for a clone row: no alias,
// the parent directory spelled with ~ when it is under home.
func (r scanRow) profileOf(home string) Profile {
	return Profile{
		Parent:  CollapseHome(filepath.Dir(r.Path), home),
		Dir:     filepath.Base(r.Path),
		Project: r.Project,
		Version: r.Version,
		Remote:  r.Remote,
		Ref:     r.Ref,
		RefType: r.RefType,
	}
}

// scanRows inspects every clone and works out its row. registered holds the
// resolved paths of the profiles already in the store.
func scanRows(clones []string, st Settings, registered map[string]bool, home string) []scanRow {
	rows := make([]scanRow, 0, len(clones))
	for _, dir := range clones {
		co, err := inspectFn(dir)
		row := scanRow{Checkout: co}
		row.Path = dir
		switch {
		case err != nil:
			row.Status = "skipped: " + err.Error()
			row.Project = filepath.Base(dir)
		default:
			// The same inference as `repo clone` (D-17); a clone without an origin
			// is named after its directory.
			row.Project = ProjectFromRemote(co.Remote)
			if row.Project == "" {
				row.Project = filepath.Base(dir)
			}
			row.Version = VersionFromRef(st.VersionRegex, co.Ref)
			row.Status = "new"
			if registered[realPath(dir)] {
				row.Status = "registered"
			} else if verr := validateProfile(row.profileOf(home)); verr != nil {
				row.Status = "skipped: " + verr.Error()
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// selectClones asks on tty which of the new clones to register (D-21): a
// multi-select with every clone pre-selected. Already-registered clones are not
// options (huh has no disabled option); they are only in the table. It returns the
// chosen absolute paths.
func selectClones(tty *os.File, rows []scanRow, home string) ([]string, error) {
	opts := make([]huh.Option[string], len(rows))
	for i, r := range rows {
		key := strings.TrimSpace(r.Project + " " + r.Version + " " + CollapseHome(r.Path, home))
		opts[i] = huh.NewOption(matcher.Sanitize(key), r.Path).Selected(true)
	}
	var chosen []string
	field := huh.NewMultiSelect[string]().Title("Register these clones?").Options(opts...).Value(&chosen)
	if err := runForm(tty, huh.NewForm(huh.NewGroup(field))); err != nil {
		return nil, err
	}
	return chosen, nil
}

// runScan is `repo scan [dir]` (REPO-04, D-21): it finds clones under dir,
// shows what it inferred for each, and registers the new ones in one locked
// write: all of them with --yes, the ones picked in a pre-checked multi-select on
// a terminal, none without either.
func runScan(a *App, args []string) int {
	fs := pflag.NewFlagSet("repo scan", pflag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.SetInterspersed(true)
	fs.Usage = func() {}
	depth := fs.Int("depth", defaultScanDepth, "how many levels below DIR a clone may be")
	yes := fs.Bool("yes", false, "register every new clone without asking")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			printUsage(a.Stdout)
			return 0
		}
		fmt.Fprintf(a.Stderr, "repo scan: %v\n", err)
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintf(a.Stderr, "repo scan: unexpected argument %q (usage: repo scan [DIR] [--depth N] [--yes])\n", fs.Arg(1))
		return 2
	}
	if *depth < 1 {
		fmt.Fprintf(a.Stderr, "repo scan: --depth must be at least 1, got %d\n", *depth)
		return 2
	}

	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "repo: %s\n", w)
	}
	root := st.WorkRoot
	if fs.NArg() == 1 {
		root = ExpandHome(fs.Arg(0), a.Home)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		fmt.Fprintf(a.Stderr, "repo scan: %s is not a directory\n", CollapseHome(root, a.Home))
		return 1
	}

	profiles, err := a.load()
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	registered := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		registered[a.Store.identity(p)] = true
	}

	clones, walkWarns := walkClones(root, *depth)
	for _, w := range walkWarns {
		fmt.Fprintf(a.Stderr, "repo: warning: %s\n", w)
	}
	if len(clones) == 0 {
		fmt.Fprintf(a.Stderr, "no git clones found under %s (depth %d)\n", CollapseHome(root, a.Home), *depth)
		return 0
	}
	rows := scanRows(clones, st, registered, a.Home)

	cells := make([][]string, len(rows))
	var fresh []Profile
	var freshRows []scanRow
	for i, r := range rows {
		cells[i] = []string{r.Status, r.Project, r.Version, r.Ref, r.RefType, CollapseHome(r.Path, a.Home), RedactURL(r.Remote)}
		if r.Status != "new" {
			continue
		}
		fresh = append(fresh, r.profileOf(a.Home))
		freshRows = append(freshRows, r)
		if HasPassword(r.Remote) {
			fmt.Fprintf(a.Stderr, "repo: warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", matcher.Sanitize(filepath.Base(r.Path)))
		}
	}
	WriteTable(a.Stderr, scanHeader, cells, nil)

	if !*yes {
		if len(fresh) == 0 {
			fmt.Fprintln(a.Stderr, "0 new clone(s)")
			return 0
		}
		tty, terr := openTTY()
		if terr != nil {
			fmt.Fprintf(a.Stderr, "%d new clone(s); run again with --yes to register them\n", len(fresh))
			return 0
		}
		chosen, err := selectClones(tty, freshRows, a.Home)
		_ = tty.Close()
		if errors.Is(err, ErrFormCancelled) {
			fmt.Fprintln(a.Stderr, "repo scan: cancelled; nothing registered")
			return exitCancelled
		}
		if err != nil {
			fmt.Fprintf(a.Stderr, "repo scan: %v\n", err)
			return 1
		}
		picked := make(map[string]bool, len(chosen))
		for _, c := range chosen {
			picked[c] = true
		}
		var keep []Profile
		for i, r := range freshRows {
			if picked[r.Path] {
				keep = append(keep, fresh[i])
			}
		}
		if len(keep) == 0 {
			fmt.Fprintln(a.Stderr, "nothing selected; nothing registered")
			return 0
		}
		fresh = keep
	}

	// One locked write for every chosen clone: a path another terminal registered
	// since the walk is skipped inside the lock, not added twice.
	added, err := a.Store.Add(fresh, AddOptions{SkipRegistered: true})
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	fmt.Fprintf(a.Stderr, "registered %d new clone(s)\n", len(added))
	return 0
}
