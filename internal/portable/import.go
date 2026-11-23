package portable

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"my-workspace/internal/addon"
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
	// Yes answers every question with yes: missing repositories are cloned and
	// the shell hook is installed without asking (D-12, D-14). NoClone registers
	// without cloning even with Yes.
	Yes, NoClone bool
	// Shells, when not empty, names the shells whose hook to install (names that
	// dialect.Parse accepts), instead of the ones the bundle recorded.
	Shells []string
	// Interactive says a terminal can be asked: the add-ons are told, and the
	// hook question is put through Confirm.
	Interactive bool
	// Confirm asks one yes/no question on the terminal; haveTTY is false when
	// there is none. Nil means no terminal.
	Confirm func(prompt string) (yes, haveTTY bool)
}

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

	raw, err := fsutil.ReadResolved(o.Path, bundleFileMax)
	if err != nil {
		return Summary{}, fail(exitFailure, "read %s: %s", o.Path, matcher.Sanitize(unwrapPathError(err)))
	}
	c, err := bundle.Read(bytes.NewReader(raw), o.Password)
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

	// Programs the bundle carries are installed before the add-on step, so an
	// add-on that came with the bundle takes its data in this same run.
	installed := 0
	binResults, binErr := InstallBinaries(c, dirs, home, o.DryRun)
	for _, r := range binResults {
		switch {
		case r.Name == "":
			say("%s", clean(r.Note))
		case r.Note != "":
			say("program %s: %s: %s", clean(r.Name), r.Action, clean(r.Note))
		default:
			say("program %s: %s", clean(r.Name), r.Action)
		}
		if r.Action == "install" {
			installed++
		}
	}
	if binErr != nil {
		say("programs: %s", clean(binErr.Error()))
		sum.Failures++
	}

	var counts reportCounts
	addons := append([]bundle.Addon(nil), c.Manifest.Addons...)
	sort.Slice(addons, func(i, j int) bool { return addons[i].Name < addons[j].Name })
	pathEnv := getenv("PATH")
	for _, ba := range addons {
		name := ba.Name
		skip := func(reason string) {
			say("add-on %s: %s; its data was not imported", matcher.Sanitize(name), reason)
		}
		a, enabled := cfg.Addons[name]
		if !enabled || !a.Enabled {
			skip("not enabled in config.yaml")
			continue
		}
		exe, err := addon.Resolve(name, dirs, pathEnv)
		if err != nil {
			skip("not installed")
			continue
		}
		env := addon.LifecycleEnv(name, dirs, o.CorePath, o.CoreVersion, a.Settings, getenv)
		m, err := addon.LoadManifest(name, exe, manifestDirs, env, cfg.Core.Timeout())
		if err != nil {
			skip(matcher.Sanitize(err.Error()))
			continue
		}
		if !addon.HasLifecycle(m, protocol.LifecycleImport) {
			skip("has no import hook")
			continue
		}

		files, err := addonFiles(c.Files, name)
		if err != nil {
			say("%s: failed: %s", matcher.Sanitize(name), err)
			sum.Failed++
			continue
		}
		req := protocol.ImportRequest{
			Schema:        1,
			PayloadSchema: ba.PayloadSchema,
			Source: protocol.Party{
				Home: c.Manifest.Source.Home,
				User: c.Manifest.Source.User,
				Host: c.Manifest.Source.Host,
			},
			Target:           protocol.Party{Home: home, User: getenv("USER"), Host: host},
			DryRun:           o.DryRun,
			Yes:              o.Yes,
			NoClone:          o.NoClone,
			Interactive:      o.Interactive,
			WorkRootOverride: o.WorkRoot,
			BackupDir:        session.AddonDir(name),
			Files:            files,
		}
		call, err := addon.PrepareImport(exe, env, req)
		if err != nil {
			say("%s: failed: %s", matcher.Sanitize(name), matcher.Sanitize(err.Error()))
			sum.Failed++
			continue
		}
		code, err := o.Run(call.Cmd, call.AfterStart)
		if err != nil {
			call.Close()
			say("%s: failed: %s", matcher.Sanitize(name), matcher.Sanitize(err.Error()))
			sum.Failed++
			continue
		}
		res, rerr := call.Result()
		if interrupted(code) {
			// An add-on that ended itself (cancelled in its own form) hands over a
			// result first: what it did before stopping is reported.
			if rerr == nil {
				counts.add(report(say, name, res))
			}
			say("%s: interrupted", matcher.Sanitize(name))
			sum.Failures += counts.failures
			return sum, fail(code, "import interrupted during add-on %s", matcher.Sanitize(name))
		}
		switch {
		case code != 0:
			say("%s: failed: exit status %d", matcher.Sanitize(name), code)
			sum.Failed++
			continue
		case rerr != nil:
			say("%s: failed: %s", matcher.Sanitize(name), matcher.Sanitize(rerr.Error()))
			sum.Failed++
			continue
		}
		counts.add(report(say, name, res))
		if o.DryRun && len(res.BackedUp) > 0 {
			wouldBackup = true
		}
	}
	sum.Failures += counts.failures

	hook := hookStep(o, say, stderr, c.Manifest.Shells, getenv, home, session)
	sum.Failures += hook.failed

	if !o.DryRun && !o.Yes && !o.Interactive {
		var parts []string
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
	if !changed && installed == 0 && counts.added == 0 && counts.cloned == 0 && counts.undone == 0 && counts.failures == 0 &&
		sum.Failed == 0 && !session.Used() && !hook.pending && hook.failed == 0 {
		say("nothing to change")
	}
	return sum, nil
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
