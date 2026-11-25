package portable

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"my-workspace/internal/backup"
	"my-workspace/internal/bundle"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/internal/rchook"
	"my-workspace/internal/secrets"
	"my-workspace/pkg/protocol"
)

// bundleFileMax is the largest bundle file Import reads. The reader's own caps
// (internal/bundle) are what actually bound the unpacked size.
const bundleFileMax = 1 << 30

// Runner runs a prepared `__import` call as an interactive pass-through (the
// user's terminal attached, no timeout) and returns the add-on's exit status. It
// calls afterStart once the add-on has started. The core's runner is
// cli.runPassthrough in own-group mode; a test supplies its own.
type Runner func(child *exec.Cmd, afterStart func()) (int, error)

// ImportOptions are the inputs of Import.
type ImportOptions struct {
	// Path is the bundle file; Password opens it (never empty here).
	Path, Password string
	// Getenv reads the environment (HOME, PATH, the config directories, USER).
	Getenv func(string) string
	// CorePath and CoreVersion are handed to every add-on call.
	CorePath, CoreVersion string
	// Stdout and Stderr receive the report; the report goes to Stderr.
	Stdout, Stderr io.Writer
	// Run runs each add-on's `__import` call.
	Run Runner
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// WorkRoot, when set (absolute, `~` already expanded), is where the imported
	// profiles that travelled as `{work_root}/...` land, instead of this machine's
	// work_root setting. It never changes the setting itself (D-26).
	WorkRoot string
	// DryRun plans the import and writes nothing: no file is created or changed,
	// no backup folder is made, and the add-ons are asked to plan too (MIG-04).
	DryRun bool
	// Yes answers every question with yes: missing repositories are cloned, the
	// shell hook is installed, and the programs the bundle carries for enabled
	// add-ons are installed and run without asking (D-12, D-14, D-24). A program of
	// an add-on that is disabled in config.yaml is never written, Yes or not.
	// NoClone registers without cloning even with Yes.
	Yes, NoClone bool
	// Shells, when not empty, names the shells whose hook to install (names that
	// dialect.Parse accepts), instead of the ones the bundle recorded.
	Shells []string
	// Interactive says a terminal can be asked: the add-ons are told, and the
	// hook question and the question about the bundle's add-on programs are put
	// through Confirm.
	Interactive bool
	// Confirm asks one yes/no question on the terminal; haveTTY is false when
	// there is none. Nil means no terminal.
	Confirm func(prompt string) (yes, haveTTY bool)
	// AskTree asks, for one working tree whose target folder already exists, what
	// to do with it (D-21). haveTTY is false when there is no terminal to ask on,
	// which is the same as TreeSkip. Nil means never ask. It is not called with
	// DryRun or Yes: a script, and a plan, never get a question.
	AskTree func(id, target string) (choice TreeChoice, haveTTY bool)
	// Resume applies the data earlier imports kept aside instead of opening Path
	// (see Resume). AskPassword supplies Password when it is empty, and is called
	// only once something is pending.
	Resume      bool
	AskPassword func() (string, error)
}

// TreeChoice is the answer to the per-tree question of a terminal import: what to
// do with a bundle tree whose folder already exists on this machine.
type TreeChoice int

const (
	// TreeSkip leaves the folder alone and does not restore the tree.
	TreeSkip TreeChoice = iota
	// TreeBeside restores the tree next to the folder as <dir>.imported.
	TreeBeside
	// TreeOverwrite moves the existing folder into the import's backup and then
	// restores the tree in its place.
	TreeOverwrite
)

// Summary is the outcome of an import that ran to the end. BackupDir is the
// folder that holds the old copies, empty when nothing was backed up; Failed is
// the number of add-ons whose import failed.
type Summary struct {
	BackupDir string
	Failed    int
	// Failures counts the steps inside add-ons and the hook step that failed
	// (a clone that did not work, an rc file that could not be edited).
	Failures int
}

// Exit statuses of a pass-through child that was ended from outside: 128 plus
// SIGHUP, SIGINT, SIGQUIT, SIGKILL or SIGTERM. They are an interruption, not an
// add-on's own failure, so the whole import stops instead of moving on to the
// next add-on.
func interrupted(code int) bool {
	switch code {
	case 129, 130, 131, 137, 143:
		return true
	}
	return false
}

// Import applies a bundle on this machine. The steps, in order:
//
//   - open the bundle: a wrong password, a damaged or newer file, and any file
//     whose checksum does not match the manifest end the import with exit 1
//     before anything is written (D-06);
//   - config.yaml is written from the bundle when the target has none; when it
//     has one, the bundle's leaves are merged in with existing-wins after a
//     backup (MergeConfig), and a run that adds nothing changes nothing (D-13);
//   - the programs the bundle carries (export --with-binaries) are installed:
//     the core is copied when absent and never run; an add-on program of an
//     enabled add-on is written, and so run by this import and by later shells,
//     only after --yes or a y on the terminal, else it is held and its data kept
//     for `import --resume`; a program of a disabled add-on is never written
//     (D-24 as amended, installPrograms);
//   - for each add-on in the bundle, in name order, that is enabled in the
//     resulting config, installed and has an import hook: its files go to its
//     `__import` call, which runs as an interactive pass-through through o.Run
//     with a backup folder to copy every file it changes into (D-16). An add-on
//     that cannot be imported is named and skipped; one that fails is reported
//     and counted, and the next one still runs;
//   - the report goes to stderr, then the backup folder when anything was copied.
//
// A call that was interrupted (Ctrl-C, SIGTERM) stops the import with the
// signal's exit status; what earlier add-ons already did stays done and is
// reported.
func Import(o ImportOptions) (sum Summary, err error) {
	if o.Resume {
		return Resume(o)
	}
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	stdout, stderr := o.Stdout, o.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if o.Run == nil {
		return Summary{}, fail(exitFailure, "import: no runner for the add-on calls")
	}
	prefix := "import: "
	if o.DryRun {
		prefix = "import (dry run): "
	}
	say := func(format string, args ...any) {
		fmt.Fprintf(stderr, prefix+format+"\n", args...)
	}

	dirs, _, err := paths.Resolve(getenv)
	if err != nil {
		return Summary{}, fail(exitFailure, "%v", err)
	}
	home := getenv("HOME")

	// The bundle is streamed, never held whole: its trees can be far larger than
	// memory. This first read verifies every checksum (tree bytes are hashed and
	// dropped); the trees are read again, after the add-ons ran, to restore them.
	bf, err := fsutil.OpenResolved(o.Path)
	if err != nil {
		return Summary{}, fail(exitFailure, "read %s: %s", o.Path, matcher.Sanitize(unwrapPathError(err)))
	}
	c, err := bundle.ReadStream(bf, o.Password, nil)
	_ = bf.Close()
	if err != nil {
		return Summary{}, fail(exitFailure, "%s", matcher.Sanitize(err.Error()))
	}
	if len(c.Bad) > 0 {
		for _, name := range c.Bad {
			say("checksum mismatch: %s", matcher.Sanitize(name))
		}
		return Summary{}, fail(exitFailure, "the bundle does not match its checksums; nothing was changed")
	}

	// config.yaml first: the add-ons that run are the ones it enables. The
	// session is created before it so the config copy lands in the same folder.
	session := backup.New(dirs.State, now())
	cfgPath := filepath.Join(dirs.Config, config.FileName)
	changed := false
	// effective holds the config.yaml the import would leave behind; a dry run
	// writes nothing, so it plans against these bytes instead of the disk.
	var effective []byte
	wouldBackup := false
	// What the config merge added, for the wrap guard: only an enabled key this
	// import put there is its to turn off.
	var cfgOut configOutcome
	cfgMerged := false
	if bundled, ok := c.Files["core/config.yaml"]; ok {
		// A path of the old home in the bundle's config is re-rooted under this
		// home before anything is merged, so an existing value still wins (W-3).
		bundled, notes, err := RerootConfigPaths(bundled, c.Manifest.Source.Home, home)
		if err != nil {
			return Summary{}, fail(exitBadConfig, "%s; nothing was changed", matcher.Sanitize(err.Error()))
		}
		if err := checkBundledConfig(bundled); err != nil {
			return Summary{}, err
		}
		out, err := importConfig(cfgPath, bundled, session, say, o.DryRun)
		if err != nil {
			return Summary{}, err
		}
		changed = out.Changed
		cfgOut, cfgMerged = out, true
		effective = out.Effective
		wouldBackup = out.WouldBackup
		reportConfigPaths(say, notes, out)
	}
	var cfg config.Config
	if effective != nil {
		cfg, err = loadConfigBytes(effective)
	} else {
		cfg, _, err = config.Load(dirs.Config)
	}
	if err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return Summary{}, fail(exitBadConfig, "%s", matcher.Sanitize(err.Error()))
		}
		return Summary{}, fail(exitFailure, "%v", err)
	}

	host, _ := os.Hostname()
	defer func() {
		switch {
		case o.DryRun && wouldBackup:
			say("backups would go to %s", collapseHome(session.Dir(), home))
		case !o.DryRun && session.Used():
			sum.BackupDir = session.Dir()
			say("backups in %s", collapseHome(session.Dir(), home))
		}
	}()

	// The manifest cache is a file under the cache directory: a dry run neither
	// reads nor writes it, so it leaves that directory as it found it.
	manifestDirs := dirs
	if o.DryRun {
		manifestDirs.Cache = ""
	}

	// The add-on step is built first: the program step needs the effective config
	// it classifies the bundle's add-on programs against.
	step := &addonStep{
		o: o, say: say, dirs: dirs, manifestDirs: manifestDirs, cfg: cfg,
		getenv: getenv, home: home, host: host, pathEnv: getenv("PATH"), session: session,
		freshConfig: cfgMerged && cfgOut.Fresh,
	}

	// Programs the bundle carries are installed before the add-on step, so an
	// add-on that came with the bundle takes its data in this same run, but only
	// after a yes (D-24 as amended): see installPrograms.
	prog := step.installPrograms(c, nil)
	if prog.failed {
		sum.Failures++
	}

	// What `import --resume` keeps for an add-on that cannot take its data now: the
	// bundle file itself, or, when it carries trees, a copy without them.
	var keptBytes []byte
	raw := func() ([]byte, error) {
		if keptBytes != nil {
			return keptBytes, nil
		}
		var err error
		if len(c.Manifest.Trees) == 0 {
			keptBytes, err = fsutil.ReadResolved(o.Path, bundleFileMax)
		} else {
			keptBytes, err = slimBundle(c, o.Password)
		}
		return keptBytes, err
	}

	var counts reportCounts
	kept := 0 // add-ons whose data was set aside for `import --resume`
	wrapNotes := 0
	took := map[string]bool{}
	targets := map[string]protocol.TreeTarget{}
	// guard runs after an add-on's own step, whether or not it took any data: an
	// add-on this import switched on for a command that is missing here is left off.
	guard := func(name string) {
		disabled, missing, gerr := step.wrapGuard(name, cfgMerged && addedByImport(cfgOut, name))
		switch {
		case gerr != nil:
			say("%s: could not leave it disabled, and it wraps %s, which is not on PATH here: %s; set addons.%s.enabled to false in config.yaml yourself", clean(name), clean(strings.Join(missing, ", ")), clean(gerr.Error()), clean(name))
			sum.Failures++
		case disabled:
			say("%s", wrapGuardLine(name, missing, o.DryRun))
			wrapNotes++
		}
	}
	addons := append([]bundle.Addon(nil), c.Manifest.Addons...)
	sort.Slice(addons, func(i, j int) bool { return addons[i].Name < addons[j].Name })
	for _, ba := range addons {
		name := ba.Name
		exe, env, why := step.ready(name)
		if why == reasonNotInstalled && prog.gated[name] {
			// A dry run writes no program, so ready() cannot find it: say what a real
			// run would do instead of that the add-on is not installed.
			switch {
			case o.DryRun && prog.consent == consentYes:
				say("add-on %s: would take its data once its program is installed from the bundle", clean(name))
				guard(name)
				continue
			case prog.consent == consentDryRun:
				say("add-on %s: a real import asks before it installs and runs its program; on yes the add-on takes its data, otherwise its data is kept for later", clean(name))
				kept++
				guard(name)
				continue
			}
		}
		if why == reasonNotInstalled && prog.held[name] {
			why = ReasonNotConfirmed
		}
		if why != "" {
			kept++
			if !step.keep(raw, c, name, why, now()) {
				sum.Failures++
			}
			guard(name)
			continue
		}
		r := step.run(name, ba, c, exe, env)
		counts.add(r.counts)
		switch {
		case r.interrupted != 0:
			sum.Failures += counts.failures
			return sum, fail(r.interrupted, "import interrupted during add-on %s", matcher.Sanitize(name))
		case r.failed:
			sum.Failed++
			guard(name)
			continue
		}
		guard(name)
		took[name] = true
		for _, t := range r.trees {
			targets[t.ID] = t
		}
		if r.backedUp {
			wouldBackup = true
		}
	}
	sum.Failures += counts.failures

	treeChanges, terr := importTrees(o, c, took, targets, session, say, &sum, &counts)
	if terr != nil {
		return sum, terr
	}

	hook := hookStep(o, say, stderr, c.Manifest.Shells, getenv, home, session)
	sum.Failures += hook.failed

	if !o.DryRun && !o.Yes && !o.Interactive {
		var parts []string
		switch {
		case prog.consent == consentNoTerminal && len(prog.held) == 1:
			parts = append(parts, "installing and running 1 program from the bundle")
		case prog.consent == consentNoTerminal && len(prog.held) > 1:
			parts = append(parts, fmt.Sprintf("installing and running %d programs from the bundle", len(prog.held)))
		}
		switch {
		case counts.noTerminal == 1:
			parts = append(parts, "cloning 1 repository")
		case counts.noTerminal > 1:
			parts = append(parts, fmt.Sprintf("cloning %d repositories", counts.noTerminal))
		}
		if hook.noTerminal {
			parts = append(parts, "installing the shell hook")
		}
		if len(parts) > 0 {
			say("skipped without a terminal: %s; run again with --yes, or on a terminal", strings.Join(parts, ", "))
		}
	}
	if len(counts.failedNames) > 0 {
		say("failed: %s", strings.Join(counts.failedNames, ", "))
	}
	if !changed && prog.installed == 0 && len(prog.held) == 0 && len(prog.disabled) == 0 && kept == 0 && wrapNotes == 0 && treeChanges == 0 && counts.added == 0 && counts.cloned == 0 && counts.undone == 0 && counts.failures == 0 &&
		sum.Failed == 0 && !session.Used() && !hook.pending && hook.failed == 0 {
		say("nothing to change")
	}
	return sum, nil
}

// addedByImport reports whether the config merge is what put the add-on's enabled
// key into config.yaml: the file was new, or the merge added the addons section,
// the add-on's section or its enabled key. A value the target already had is not.
func addedByImport(out configOutcome, name string) bool {
	if out.Fresh {
		return true
	}
	for _, p := range out.Added {
		if p == "addons" || p == "addons."+name || p == "addons."+name+".enabled" {
			return true
		}
	}
	return false
}

// importTrees restores the bundle's working trees where the add-ons that took
// their data said they live. A tree whose add-on did not take its data (kept for
// later, failed, not in the bundle's list) is named and left for a later import.
// It returns how many trees were (with a dry run, would be) restored; failures are
// added to sum and counts. A tree outcome that is not a plain `folder exists`
// counts as something left undone.
func importTrees(o ImportOptions, c *bundle.Contents, took map[string]bool, targets map[string]protocol.TreeTarget,
	session *backup.Session, say func(string, ...any), sum *Summary, counts *reportCounts) (int, error) {
	if len(c.Manifest.Trees) == 0 {
		return 0, nil
	}
	cc := *c
	cc.Manifest.Trees = nil
	for _, t := range c.Manifest.Trees {
		if took[t.Addon] {
			cc.Manifest.Trees = append(cc.Manifest.Trees, t)
			continue
		}
		say("tree %s: not restored: add-on %s did not take its data; import the bundle again once it does", clean(t.ID), clean(t.Addon))
	}
	if len(cc.Manifest.Trees) == 0 {
		return 0, nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var bk treeBackup
	if session != nil {
		bk = session
	}
	outcomes, err := restoreTrees(ctx, o, &cc, targets, bk, say)
	changes := 0
	for _, oc := range outcomes {
		switch {
		case oc.Action == "restored" || oc.Action == "would-restore":
			changes++
		case oc.Action == "failed":
			sum.Failures++
			counts.failedNames = append(counts.failedNames, "tree "+clean(oc.ID))
		case oc.Note != noteFolderExists:
			counts.undone++
		}
	}
	return changes, err
}

// unwrapPathError is the reason of an *fs.PathError without the path, which the
// caller prints once itself.
func unwrapPathError(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// checkBundledConfig refuses a config.yaml that config.Load would refuse (a newer
// schema, a broken file), before it is put in the config folder where it would
// break every shell start.
func checkBundledConfig(data []byte) error {
	return checkConfigBytes(data, "config.yaml of the bundle")
}

// checkConfigBytes is checkBundledConfig for any config.yaml bytes; what names
// them in the message.
func checkConfigBytes(data []byte, what string) error {
	dir, err := os.MkdirTemp("", "mw-import-check-")
	if err != nil {
		return fail(exitFailure, "check %s: %v", what, err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, config.FileName), data, 0o600); err != nil {
		return fail(exitFailure, "check %s: %v", what, err)
	}
	if _, _, err := config.Load(dir); err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return fail(exitBadConfig, "%s: %s; nothing was changed", what, matcher.Sanitize(err.Error()))
		}
		return fail(exitFailure, "%s: %s", what, matcher.Sanitize(err.Error()))
	}
	return nil
}

// addonFiles are the bundle's files of one add-on, with the addons/<name>/ prefix
// stripped, in path order. The count and sizes are held to the same limits an
// __export answer is, which export never exceeds, so the request always fits
// protocol.ImportRequestLimit; a hand-made bundle that exceeds them fails that
// add-on only.
func addonFiles(all map[string][]byte, name string) ([]protocol.PayloadFile, error) {
	prefix := "addons/" + name + "/"
	var names []string
	for p := range all {
		if strings.HasPrefix(p, prefix) {
			names = append(names, p)
		}
	}
	sort.Strings(names)
	tooLarge := errors.New("its data is larger than the protocol allows")
	if len(names) > protocol.ExportMaxFiles {
		return nil, tooLarge
	}
	total := 0
	files := make([]protocol.PayloadFile, 0, len(names))
	for _, p := range names {
		data := all[p]
		total += len(data)
		if len(data) > protocol.ExportMaxFileBytes || total > protocol.ExportMaxTotalBytes {
			return nil, tooLarge
		}
		files = append(files, protocol.PayloadFile{Path: strings.TrimPrefix(p, prefix), Data: data})
	}
	return files, nil
}

// changeWord is how an action is worded in the report.
var changeWord = map[string]string{
	"add": "added", "same": "unchanged", "keep": "kept",
	"clone": "cloned", "skip": "skipped", "fail": "failed",
}

// configOutcome is what importConfig did, or with a dry run would do. Changed is
// whether the file on disk changed (would change). Effective is the config.yaml
// the import leaves behind, set only for a dry run (a real run reads the file
// back). WouldBackup is whether an existing config.yaml would be copied first.
type configOutcome struct {
	Changed     bool
	Effective   []byte
	WouldBackup bool
	// Fresh is true when this machine had no config.yaml, so every key of the
	// bundle's is new; otherwise Added lists the key paths the merge added.
	Fresh bool
	Added []string
}

// importConfig puts the bundle's config.yaml on this machine and reports it. A
// target without one gets the bundle's bytes. Otherwise the two are merged with
// existing-wins (MergeConfig): the old file is copied into the backup session
// and the merged one is written inside the file lock, from the bytes read under
// that lock, so a change another process made in between is not lost. A merge
// that adds nothing touches nothing (no lock file, no backup). With dryRun the
// same decisions are made and reported, and nothing is written, locked or backed
// up.
func importConfig(cfgPath string, bundled []byte, session *backup.Session, say func(string, ...any), dryRun bool) (configOutcome, error) {
	existing, err := fsutil.ReadResolved(cfgPath, config.MaxFileBytes)
	switch {
	case errors.Is(err, os.ErrNotExist):
		existing = nil
	case err != nil:
		return configOutcome{}, fail(exitFailure, "read %s: %s", config.FileName, matcher.Sanitize(unwrapPathError(err)))
	}
	if existing == nil {
		if dryRun {
			say("config.yaml would be written from the bundle")
			return configOutcome{Changed: true, Effective: bundled, Fresh: true}, nil
		}
		wrote := false
		err := fsutil.UpdateFile(cfgPath, 0o600, config.MaxFileBytes, func(old []byte) ([]byte, error) {
			if old != nil {
				return old, nil
			}
			wrote = true
			return bundled, nil
		})
		if err != nil {
			return configOutcome{}, fail(exitFailure, "write %s: %v", config.FileName, err)
		}
		if wrote {
			say("config.yaml written from the bundle")
		}
		return configOutcome{Changed: wrote, Fresh: true}, nil
	}

	merged, rep, err := MergeConfig(existing, bundled)
	if err != nil {
		return configOutcome{}, fail(exitBadConfig, "%s; nothing was changed", matcher.Sanitize(err.Error()))
	}
	out := configOutcome{}
	if dryRun {
		if rep.Written {
			if err := checkConfigBytes(merged, "merged config.yaml"); err != nil {
				return configOutcome{}, err
			}
		}
		out = configOutcome{Changed: rep.Written, Effective: merged, WouldBackup: rep.Written}
	} else if rep.Written {
		wrote := false
		err := fsutil.UpdateFile(cfgPath, 0o600, config.MaxFileBytes, func(old []byte) ([]byte, error) {
			merged, r, err := MergeConfig(old, bundled)
			if err != nil {
				return nil, err
			}
			rep = r
			if !r.Written {
				return old, nil
			}
			if err := checkConfigBytes(merged, "merged config.yaml"); err != nil {
				return nil, err
			}
			if _, err := session.Save(cfgPath, "core/config.yaml"); err != nil {
				return nil, fail(exitFailure, "%v", err)
			}
			wrote = true
			return merged, nil
		})
		if err != nil {
			var ee *ExitError
			if errors.As(err, &ee) {
				return configOutcome{}, err
			}
			return configOutcome{}, fail(exitFailure, "write %s: %s", config.FileName, matcher.Sanitize(err.Error()))
		}
		out.Changed = wrote
	}
	say("config.yaml: %d added, %d unchanged, %d kept", len(rep.Added), rep.Same, len(rep.Kept))
	for _, p := range rep.Kept {
		say("config.yaml: kept your value of %s", matcher.Sanitize(p))
	}
	out.Added = rep.Added
	return out, nil
}

// reportConfigPaths prints what RerootConfigPaths did to the bundle's config.yaml,
// by key path only (never a value), for the keys this import actually put in
// config.yaml: a key the target kept, or already had equal, was not touched, so a
// note about it would mislead.
func reportConfigPaths(say func(string, ...any), notes []ConfigPathNote, out configOutcome) {
	covered := func(key string) bool {
		if out.Fresh {
			return true
		}
		for _, a := range out.Added {
			if key == a || strings.HasPrefix(key, a+".") || strings.HasPrefix(key, a+"[") {
				return true
			}
		}
		return false
	}
	for _, n := range notes {
		if !covered(n.Key) {
			continue
		}
		key := matcher.Sanitize(n.Key)
		switch n.Kind {
		case notedMoved:
			say("config.yaml: %s: path moved from the old home into yours", key)
		case notedOutside:
			say("config.yaml: %s points outside your home; check that the folder exists here", key)
		}
	}
}

// loadConfigBytes is config.Load for config.yaml bytes that are not on disk (a
// dry run plans against the merged result). It reads them through a temporary
// folder, so Load's own guards apply and nothing under the user's directories is
// touched.
func loadConfigBytes(data []byte) (config.Config, error) {
	dir, err := os.MkdirTemp("", "mw-import-plan-")
	if err != nil {
		return config.Config{}, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, config.FileName), data, 0o600); err != nil {
		return config.Config{}, err
	}
	cfg, _, err := config.Load(dir)
	return cfg, err
}

// clean is what an add-on said, made safe to print: every credential, token or
// password span becomes *** (the Plan 03-04 prohibition applied to import) and
// terminal escapes and control characters are dropped.
func clean(text string) string { return matcher.Sanitize(secrets.Mask(text)) }

// reportCounts is what the add-ons' results add up to.
type reportCounts struct {
	// added and cloned count the changes that put something on disk.
	added, cloned int
	// undone counts what was left undone: clones that failed or were not made
	// (skipped, deselected, cancelled, interrupted, no terminal).
	undone int
	// failures counts the changes that failed; failedNames lists them.
	failures    int
	failedNames []string
	// noTerminal counts the clones skipped only because there was no terminal.
	noTerminal int
}

func (c *reportCounts) add(n reportCounts) {
	c.added += n.added
	c.cloned += n.cloned
	c.undone += n.undone
	c.failures += n.failures
	c.failedNames = append(c.failedNames, n.failedNames...)
	c.noTerminal += n.noTerminal
}

// report prints one add-on's result: a summary line, one line per change that is
// not a plain add or unchanged (or that carries a note), then the warnings.
// Everything an add-on said passes clean. It returns what the changes add up to.
func report(say func(string, ...any), name string, res protocol.ImportResult) reportCounts {
	name = clean(name)
	var counts reportCounts
	var added, same, kept, cloned, skipped, failed int
	for _, ch := range res.Changes {
		switch ch.Action {
		case "add":
			added++
		case "same":
			same++
		case "keep":
			kept++
		case "clone":
			cloned++
		case "skip":
			skipped++
			if strings.HasPrefix(ch.Note, "not cloned") {
				counts.undone++
			}
			if ch.Note == "not cloned: no terminal" {
				counts.noTerminal++
			}
		case "fail":
			failed++
			counts.undone++
			counts.failedNames = append(counts.failedNames, name+" "+clean(ch.Subject))
		}
	}
	counts.added, counts.cloned, counts.failures = added, cloned, failed
	summary := fmt.Sprintf("%s: %d added, %d unchanged, %d kept", name, added, same, kept)
	if cloned > 0 {
		summary += fmt.Sprintf(", %d cloned", cloned)
	}
	if skipped > 0 {
		summary += fmt.Sprintf(", %d skipped", skipped)
	}
	if failed > 0 {
		summary += fmt.Sprintf(", %d failed", failed)
	}
	say("%s", summary)
	for _, ch := range res.Changes {
		plain := ch.Action == "add" || ch.Action == "same"
		if plain && ch.Note == "" {
			continue
		}
		word, ok := changeWord[ch.Action]
		if !ok {
			word = clean(ch.Action)
		}
		line := fmt.Sprintf("%s: %s: %s", name, clean(ch.Subject), word)
		if ch.Note != "" {
			line += ": " + clean(ch.Note)
		}
		say("%s", line)
	}
	for _, w := range res.Warnings {
		say("%s: %s", name, clean(w))
	}
	return counts
}

// hookOutcome is what the shell hook step did.
type hookOutcome struct {
	// failed counts plans that could not be made or applied.
	failed int
	// pending: a hook change was shown or skipped and not made (a dry run, no
	// terminal, an answer of no), or was made; either way the import was not a
	// no-op.
	pending bool
	// noTerminal: the hook was left alone only because there was no terminal.
	noTerminal bool
}

// shellInstalled reports whether an executable called like the shell is in one
// of the absolute directories of pathEnv.
func shellInstalled(sh dialect.Shell, pathEnv string) bool {
	for _, dir := range filepath.SplitList(pathEnv) {
		if !filepath.IsAbs(dir) {
			continue
		}
		fi, err := os.Stat(filepath.Join(dir, string(sh)))
		if err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return true
		}
	}
	return false
}

// hookStep puts the shell hook back (MIG-03, D-14): for the shells the user named
// with --shell, else the ones the bundle recorded, that exist on this machine.
// Every change is planned first and previewed; it is applied with --yes or after
// `y` on the terminal, with the old rc files copied into the import's backup
// session. A dry run only previews. Without a terminal and without --yes
// nothing is changed and the caller says so.
func hookStep(o ImportOptions, say func(string, ...any), stderr io.Writer, recorded []string, getenv func(string) string, home string, session *backup.Session) hookOutcome {
	var out hookOutcome
	names := recorded
	if len(o.Shells) > 0 {
		names = o.Shells
	}
	if len(names) == 0 {
		say("no shell hook recorded in the bundle; add one with: my-workspace hook install <shell>")
		return out
	}
	var plans []rchook.Plan
	seen := map[dialect.Shell]bool{}
	for _, n := range names {
		sh, err := dialect.Parse(n)
		if err != nil {
			say("the bundle names a shell this version does not know (%s); its hook was skipped", clean(n))
			continue
		}
		if seen[sh] {
			continue
		}
		seen[sh] = true
		if !shellInstalled(sh, getenv("PATH")) {
			say("%s is not installed here; its hook was skipped", sh)
			continue
		}
		p, err := rchook.PlanInstall(sh, o.CorePath, getenv)
		if err != nil {
			say("hook: %s", clean(err.Error()))
			out.failed++
			continue
		}
		plans = append(plans, p)
	}
	var changing []rchook.Plan
	for _, p := range plans {
		if p.Action.Changes() {
			changing = append(changing, p)
		}
	}
	if len(changing) == 0 {
		return out
	}
	out.pending = true

	preview := func() {
		var buf bytes.Buffer
		for _, p := range changing {
			rchook.Preview(&buf, p, home)
		}
		for _, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
			if o.DryRun {
				say("%s", clean(line))
			} else {
				fmt.Fprintln(stderr, clean(line))
			}
		}
	}
	if o.DryRun {
		preview()
		return out
	}
	if !o.Yes {
		if !o.Interactive || o.Confirm == nil {
			out.noTerminal = true
			return out
		}
		preview()
		yes, haveTTY := o.Confirm("Install the shell hook in these files? [y/N] ")
		switch {
		case !haveTTY:
			out.noTerminal = true
			return out
		case !yes:
			var shells []string
			for _, p := range changing {
				shells = append(shells, string(p.Shell))
			}
			say("hook not installed; add it later with: my-workspace hook install %s", strings.Join(shells, " "))
			return out
		}
	} else {
		preview()
	}
	for _, p := range changing {
		if err := rchook.Apply(p, session); err != nil {
			say("hook: %s", clean(err.Error()))
			out.failed++
			continue
		}
		say("hook installed in %s", clean(collapseHome(p.Path, home)))
	}
	return out
}

// collapseHome writes a path under home as ~/..., for output.
func collapseHome(path, home string) string {
	if home == "" || !filepath.IsAbs(home) {
		return path
	}
	home = filepath.Clean(home)
	if rest, ok := strings.CutPrefix(path, home+"/"); ok {
		return "~/" + rest
	}
	return path
}
