package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/spf13/pflag"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names: []string{"scan"},
		run:   runScan,
		spec:  func() addonsdk.CommandSpec { return scanSpec(&scanOptions{}) },
	})
}

// scanOptions holds the values of `repo scan`'s flags.
type scanOptions struct {
	depth int
	yes   bool
}

// scanSpec is the one definition of `repo scan`: its flag set bound to o, and the
// text of its help and usage errors (D-01, D-02).
func scanSpec(o *scanOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("scan", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.IntVar(&o.depth, "depth", defaultScanDepth, "how many levels below DIR a clone may be")
	fs.BoolVar(&o.yes, "yes", false, "register every new clone without asking")
	return addonsdk.CommandSpec{
		Sub:      "scan",
		Summary:  "find existing clones under DIR (default: work_root) and register the new ones with --yes",
		Usage:    "scan [DIR] [--depth N] [--yes]",
		Examples: []string{"scan", "scan ~/src --depth 3", "scan --yes"},
		Flags:    fs,
		MinArgs:  0,
		MaxArgs:  1,
	}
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
			} else if verr := validateProfile(row.profileOf(home), home); verr != nil {
				row.Status = "skipped: " + verr.Error()
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// cloneSelectTitle heads the multi-select of `repo scan`.
const cloneSelectTitle = "Register these clones?"

// cloneSelectTheme is the theme the scan form is given explicitly (it is huh's
// own default, so nothing changes on screen), so the title arithmetic below and
// the form use one theme value instead of assuming the default.
var cloneSelectTheme huh.Theme = huh.ThemeFunc(huh.ThemeCharm)

// titleLines is the number of lines huh v2.0.3 draws for title in a MultiSelect
// width columns wide: it wraps the title at the width minus the horizontal frame
// (border and padding) of the active style, with the breakpoints ",.-; ". The
// frame is the same for the dark and light variants and for the blurred style,
// only colours differ. An unknown width (0 or less) or a wrap limit below 1
// counts the title as one line.
func titleLines(title string, width int) int {
	limit := width - cloneSelectTheme.Theme(false).Focused.Base.GetHorizontalFrameSize()
	if width <= 0 || limit < 1 {
		return lipgloss.Height(title)
	}
	return lipgloss.Height(lipgloss.Wrap(title, limit, ",.-; "))
}

// cloneSelectTitleLines is titleLines for the title of `repo scan`.
func cloneSelectTitleLines(width int) int { return titleLines(cloneSelectTitle, width) }

// cloneSelectForm builds the form of selectClones: a multi-select with every row
// pre-selected, bound to chosen.
func cloneSelectForm(rows []scanRow, home string, chosen *[]string) (*huh.Form, func(width int)) {
	return checklistForm(cloneSelectTitle, rows, home, chosen)
}

// checklistForm builds a multi-select titled title with every row pre-selected,
// bound to chosen (the rows' paths). The returned func gives the field its
// explicit total height (the options plus the title's lines at that width);
// runForm calls it on every resize.
//
// The height is explicit because huh v2.0.3 MultiSelect.updateViewportSize
// subtracts the title height from an options-only height when none is set, so N
// options showed N-1 rows and a single option showed none, whatever the terminal
// size (UAT G-02-2); the upstream fix (charmbracelet/huh#831) is open and
// unreleased, and an explicit total height takes huh's correct branch. It is
// recomputed on every resize because the title wraps on a narrow terminal and
// because huh's group only ever shrinks a field, so a field shrunk on a short
// terminal needs its full height back on the next resize.
func checklistForm(title string, rows []scanRow, home string, chosen *[]string) (*huh.Form, func(width int)) {
	opts := make([]huh.Option[string], len(rows))
	for i, r := range rows {
		key := strings.TrimSpace(r.Project + " " + r.Version + " " + CollapseHome(r.Path, home))
		opts[i] = huh.NewOption(matcher.Sanitize(key), r.Path).Selected(true)
	}
	field := huh.NewMultiSelect[string]().Title(title).Options(opts...).Value(chosen)
	fit := func(width int) { field.Height(len(opts) + titleLines(title, width)) }
	fit(0)
	// The wrapper's footer names the keys that act (D-03) and its filter is off;
	// fit keeps sizing the same underlying field.
	return huh.NewForm(huh.NewGroup(formrun.NewChecklist(field, "register"))).WithTheme(cloneSelectTheme), fit
}

// selectClones asks on tty which of the new clones to register (D-21): a
// multi-select with every clone pre-selected and an explicit height, so every
// option row is drawn (see cloneSelectForm). Already-registered clones are not
// options (huh has no disabled option); they are only in the table. It returns the
// chosen absolute paths.
func selectClones(tty *os.File, rows []scanRow, home string) ([]string, error) {
	var chosen []string
	form, fit := cloneSelectForm(rows, home, &chosen)
	if err := runForm(tty, form, fit); err != nil {
		return nil, err
	}
	return chosen, nil
}

// runScan is `repo scan [dir]` (REPO-04, D-21): it finds clones under dir,
// shows what it inferred for each, and registers the new ones in one locked
// write: all of them with --yes, the ones picked in a pre-checked multi-select on
// a terminal, none without either.
func runScan(a *App, args []string) int {
	var o scanOptions
	spec := scanSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	depth, yes := &o.depth, &o.yes
	if *depth < 1 {
		a.errSub("scan", "--depth must be at least 1, got %d\n", *depth)
		return 2
	}

	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errRepo("%s\n", w)
	}
	root := st.WorkRoot
	if len(rest) == 1 {
		root = ExpandHome(rest[0], a.Home)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		a.errSub("scan", "%s is not a directory\n", CollapseHome(root, a.Home))
		return 1
	}

	profiles, err := a.load()
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	registered := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		registered[a.Store.identity(p)] = true
	}

	clones, walkWarns := walkClones(root, *depth)
	for _, w := range walkWarns {
		a.errRepo("warning: %s\n", w)
	}
	if len(clones) == 0 {
		a.errf("no git clones found under %s (depth %d)\n", CollapseHome(root, a.Home), *depth)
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
			a.errRepo("warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", matcher.Sanitize(filepath.Base(r.Path)))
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
			a.errf("%d new clone(s); run again with --yes to register them\n", len(fresh))
			return 0
		}
		chosen, err := selectClones(tty, freshRows, a.Home)
		_ = tty.Close()
		if errors.Is(err, ErrFormCancelled) {
			a.errSub("scan", "cancelled; nothing registered\n")
			return exitCancelled
		}
		if err != nil {
			a.errSub("scan", "%v\n", err)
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
		a.errRepo("%v\n", err)
		return 1
	}
	a.errf("registered %d new clone(s)\n", len(added))
	return 0
}
