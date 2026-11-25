package portable

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"my-workspace/internal/addon"
	"my-workspace/internal/backup"
	"my-workspace/internal/bundle"
	"my-workspace/internal/config"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/namecheck"
	"my-workspace/internal/paths"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/protocol"
)

// The reasons an add-on cannot take its data now. They are what the pending
// index stores and what `import --resume` and doctor print.
const (
	reasonNotInstalled = "not installed"
	reasonDisabled     = "disabled in config.yaml"
	reasonNoHook       = "has no import hook"
	reasonCannotLoad   = "cannot be loaded"
)

// ReasonNotConfirmed is the reason of an add-on whose program came in the bundle
// and was not installed because the user did not say yes to installing and
// running it (D-24 as amended). It is exported because doctor names it too.
const ReasonNotConfirmed = "its program from the bundle was not confirmed"

// maxReasonRunes bounds the detail an add-on's own error adds to a reason.
const maxReasonRunes = 200

// reasonIs is the reason as a predicate of the add-on: "is not installed", "has
// no import hook".
func reasonIs(reason string) string {
	if reason == ReasonNotConfirmed {
		return reason
	}
	if strings.HasPrefix(reason, "has ") || strings.HasPrefix(reason, reasonCannotLoad) {
		return reason
	}
	return "is " + reason
}

// reasonTodo is what the user does about a reason before running resume.
func reasonTodo(reason string) string {
	switch {
	case reason == reasonNotInstalled:
		return "install it"
	case reason == reasonDisabled:
		return "enable it in config.yaml"
	case reason == reasonNoHook:
		return "update it"
	}
	return "fix it (my-workspace addons shows why)"
}

// addonStep is the per-add-on part of an import, shared by Import and Resume:
// whether an add-on can take its data now, and the interactive __import call that
// hands it over.
type addonStep struct {
	o                  ImportOptions
	say                func(string, ...any)
	dirs, manifestDirs paths.Dirs
	cfg                config.Config
	getenv             func(string) string
	home, host         string
	pathEnv            string
	session            *backup.Session
	// freshConfig is true when this import created config.yaml: there is nothing
	// of the user's in it to back up before it is edited again.
	freshConfig bool
}

// wrapCheckTimeout bounds the PATH lookup of one wrapped command (a dead network
// mount in PATH costs at most this long).
const wrapCheckTimeout = 500 * time.Millisecond

// wrapGuard keeps an import from switching on a wrapper for a command this machine
// does not have (D-30). When addedByImport is true (the import itself put the
// add-on's enabled key into config.yaml; a value the target already had wins and is
// never touched) and the add-on is enabled, every command its manifest wraps is
// looked up on this machine's PATH. If one is missing, addons.<name>.enabled is set
// to false in config.yaml, through the import's backup session and keeping the
// file's comments, and s.cfg follows. The add-on's data is not affected: the caller
// runs this after the add-on's own import step.
//
// disabled is true when the add-on was left (on a dry run: would be left) disabled;
// missing lists the commands that are not on PATH. An add-on that cannot be
// resolved or whose manifest does not load is not this guard's business (ready
// reports it) and gives false, nil, nil. A dry run writes nothing.
func (s *addonStep) wrapGuard(name string, addedByImport bool) (disabled bool, missing []string, err error) {
	a, ok := s.cfg.Addons[name]
	if !ok || !a.Enabled || !addedByImport {
		return false, nil, nil
	}
	exe, rerr := addon.Resolve(name, s.dirs, s.pathEnv)
	if rerr != nil {
		return false, nil, nil
	}
	env := addon.LifecycleEnv(name, s.dirs, s.o.CorePath, s.o.CoreVersion, a.Settings, s.getenv)
	m, lerr := addon.LoadManifest(name, exe, s.manifestDirs, env, s.cfg.Core.Timeout())
	if lerr != nil {
		return false, nil, nil
	}
	seen := map[string]bool{}
	for _, w := range m.Wraps {
		if seen[w.Command] {
			continue
		}
		seen[w.Command] = true
		if _, found := namecheck.PathCommand(s.pathEnv, w.Command, wrapCheckTimeout); !found {
			missing = append(missing, w.Command)
		}
	}
	if len(missing) == 0 {
		return false, nil, nil
	}
	if s.o.DryRun {
		return true, missing, nil
	}
	cfgPath := filepath.Join(s.dirs.Config, config.FileName)
	err = fsutil.UpdateFile(cfgPath, 0o600, config.MaxFileBytes, func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("%s is gone", config.FileName)
		}
		if !s.freshConfig {
			if _, err := s.session.Save(cfgPath, "core/config.yaml"); err != nil {
				return nil, err
			}
		}
		return yamlio.SetScalar(old, []string{"addons", name, "enabled"}, "false")
	})
	if err != nil {
		return false, missing, err
	}
	a.Enabled = false
	s.cfg.Addons[name] = a
	return true, missing, nil
}

// wrapGuardLine is what the import says about an add-on wrapGuard left disabled.
func wrapGuardLine(name string, missing []string, dryRun bool) string {
	cmds := make([]string, len(missing))
	for i, c := range missing {
		cmds[i] = matcher.Sanitize(c)
	}
	list := strings.Join(cmds, ", ")
	are := "which is"
	if len(cmds) > 1 {
		are = "which are"
	}
	name = matcher.Sanitize(name)
	lead := name + ": left disabled"
	if dryRun {
		lead = "would leave " + name + " disabled"
	}
	return fmt.Sprintf("%s — it wraps %s, %s not on PATH here; install %s, then run: my-workspace addons enable %s", lead, list, are, list, name)
}

// ready finds out whether name can take its data: it is enabled in the config,
// installed, loads, and has an import hook. When it cannot, why is the reason
// (one of the reason constants, `cannot be loaded` with what the add-on said).
func (s *addonStep) ready(name string) (exe string, env []string, why string) {
	a, enabled := s.cfg.Addons[name]
	if !enabled || !a.Enabled {
		return "", nil, reasonDisabled
	}
	exe, err := addon.Resolve(name, s.dirs, s.pathEnv)
	if err != nil {
		return "", nil, reasonNotInstalled
	}
	env = addon.LifecycleEnv(name, s.dirs, s.o.CorePath, s.o.CoreVersion, a.Settings, s.getenv)
	m, err := addon.LoadManifest(name, exe, s.manifestDirs, env, s.cfg.Core.Timeout())
	if err != nil {
		detail := []rune(matcher.Sanitize(err.Error()))
		if len(detail) > maxReasonRunes {
			detail = append(detail[:maxReasonRunes], '.', '.', '.')
		}
		return "", nil, reasonCannotLoad + ": " + string(detail)
	}
	if !addon.HasLifecycle(m, protocol.LifecycleImport) {
		return "", nil, reasonNoHook
	}
	return exe, env, ""
}

// stepResult is what one add-on's __import call came to. counts holds what its
// result added up to (empty when it gave none); failed is true when the call
// failed as a whole; interrupted is the exit status of a call that was ended from
// outside (the whole import then stops); backedUp is true when a dry run was told
// the add-on would copy files into the backup folder; trees is where the add-on
// says each tree it was asked about lives (validated: ids the core sent, absolute
// clean paths).
type stepResult struct {
	counts      reportCounts
	failed      bool
	interrupted int
	backedUp    bool
	trees       []protocol.TreeTarget
}

// treeIDsOf are the ids of the trees of c that came from add-on name.
func treeIDsOf(c *bundle.Contents, name string) []string {
	var ids []string
	for _, t := range c.Manifest.Trees {
		if t.Addon == name {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// validTargets keeps the folders an add-on named for the trees it was sent: the id
// must be one the core asked about (once) and the path absolute and clean. A target
// that is neither is dropped and said so (T-03.2-32).
func validTargets(say func(string, ...any), name string, asked []string, got []protocol.TreeTarget) []protocol.TreeTarget {
	askedSet := map[string]bool{}
	for _, id := range asked {
		askedSet[id] = true
	}
	var out []protocol.TreeTarget
	seen := map[string]bool{}
	for _, t := range got {
		switch {
		case !askedSet[t.ID]:
			say("%s: tree %s: the add-on named a folder for a tree it was not asked about; ignored", matcher.Sanitize(name), matcher.Sanitize(t.ID))
		case seen[t.ID]:
			say("%s: tree %s: named twice; the first folder is used", matcher.Sanitize(name), matcher.Sanitize(t.ID))
		case !filepath.IsAbs(t.Path) || filepath.Clean(t.Path) != t.Path:
			say("%s: tree %s: the folder %s is not an absolute, clean path; tree ignored", matcher.Sanitize(name), matcher.Sanitize(t.ID), matcher.Sanitize(t.Path))
		default:
			seen[t.ID] = true
			out = append(out, t)
		}
	}
	return out
}

// run hands the add-on its part of c and reports what it answered.
func (s *addonStep) run(name string, ba bundle.Addon, c *bundle.Contents, exe string, env []string) stepResult {
	say, o := s.say, s.o
	files, err := addonFiles(c.Files, name)
	if err != nil {
		say("%s: failed: %s", matcher.Sanitize(name), err)
		return stepResult{failed: true}
	}
	req := protocol.ImportRequest{
		Schema:        1,
		PayloadSchema: ba.PayloadSchema,
		Source: protocol.Party{
			Home: c.Manifest.Source.Home,
			User: c.Manifest.Source.User,
			Host: c.Manifest.Source.Host,
		},
		Target:           protocol.Party{Home: s.home, User: s.getenv("USER"), Host: s.host},
		DryRun:           o.DryRun,
		Yes:              o.Yes,
		NoClone:          o.NoClone,
		Interactive:      o.Interactive,
		WorkRootOverride: o.WorkRoot,
		BackupDir:        s.session.AddonDir(name),
		Files:            files,
		Trees:            treeIDsOf(c, name),
	}
	call, err := addon.PrepareImport(exe, env, req)
	if err != nil {
		say("%s: failed: %s", matcher.Sanitize(name), matcher.Sanitize(err.Error()))
		return stepResult{failed: true}
	}
	code, err := o.Run(call.Cmd, call.AfterStart)
	if err != nil {
		call.Close()
		say("%s: failed: %s", matcher.Sanitize(name), matcher.Sanitize(err.Error()))
		return stepResult{failed: true}
	}
	res, rerr := call.Result()
	if interrupted(code) {
		// An add-on that ended itself (cancelled in its own form) hands over a
		// result first: what it did before stopping is reported.
		var out stepResult
		if rerr == nil {
			out.counts = report(say, name, res)
		}
		say("%s: interrupted", matcher.Sanitize(name))
		out.interrupted = code
		return out
	}
	switch {
	case code != 0:
		say("%s: failed: exit status %d", matcher.Sanitize(name), code)
		return stepResult{failed: true}
	case rerr != nil:
		say("%s: failed: %s", matcher.Sanitize(name), matcher.Sanitize(rerr.Error()))
		return stepResult{failed: true}
	}
	return stepResult{
		counts:   report(say, name, res),
		backedUp: o.DryRun && len(res.BackedUp) > 0,
		trees:    validTargets(say, name, req.Trees, res.Trees),
	}
}

// keep sets the data of an add-on that cannot take it now aside for
// `import --resume` (D-17): the bundle is copied encrypted and the index names
// the add-on and the reason, never a value. A dry run only says what would be
// kept. It reports false when the data could not be kept.
//
// raw yields the bytes to keep (see Import: the file itself, or a copy without
// trees); it is called only when something is really kept.
func (s *addonStep) keep(raw func() ([]byte, error), c *bundle.Contents, name, why string, now time.Time) bool {
	phrase := fmt.Sprintf("add-on %s %s; its data is kept for later: %s, then run my-workspace import --resume",
		matcher.Sanitize(name), reasonIs(why), reasonTodo(why))
	if why == ReasonNotConfirmed {
		phrase = fmt.Sprintf("add-on %s: its program from the bundle was not installed or run; its data is kept for later: run my-workspace import --resume and answer y, or add --yes",
			matcher.Sanitize(name))
	}
	if s.o.DryRun {
		s.say("%s", strings.Replace(phrase, "is kept for later", "would be kept for later", 1))
		return true
	}
	src := matcher.Sanitize(c.Manifest.Source.User) + "@" + matcher.Sanitize(c.Manifest.Source.Host)
	data, err := raw()
	if err == nil {
		err = addPending(s.dirs.State, data, PendingEntry{Addon: name, Created: now, Source: src, Reason: why})
	}
	if err != nil {
		s.say("add-on %s: its data could not be kept for later: %s", matcher.Sanitize(name), matcher.Sanitize(err.Error()))
		return false
	}
	s.say("%s", phrase)
	return true
}
