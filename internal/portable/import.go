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
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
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
}

// Summary is the outcome of an import that ran to the end. BackupDir is the
// folder that holds the old copies, empty when nothing was backed up; Failed is
// the number of add-ons whose import failed.
type Summary struct {
	BackupDir string
	Failed    int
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
//   - config.yaml is written from the bundle when the target has none, and left
//     as it is when it exists (the leaf merge is a later plan's);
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
	say := func(format string, args ...any) {
		fmt.Fprintf(stderr, "import: "+format+"\n", args...)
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

	// config.yaml first: the add-ons that run are the ones it enables.
	cfgPath := filepath.Join(dirs.Config, config.FileName)
	if bundled, ok := c.Files["core/config.yaml"]; ok {
		wrote := false
		if _, err := fsutil.ReadResolved(cfgPath, config.MaxFileBytes); errors.Is(err, os.ErrNotExist) {
			if err := checkBundledConfig(bundled); err != nil {
				return Summary{}, err
			}
			err := fsutil.UpdateFile(cfgPath, 0o600, config.MaxFileBytes, func(old []byte) ([]byte, error) {
				if old != nil {
					return old, nil
				}
				wrote = true
				return bundled, nil
			})
			if err != nil {
				return Summary{}, fail(exitFailure, "write %s: %v", config.FileName, err)
			}
		}
		if wrote {
			say("config.yaml written from the bundle")
		} else {
			say("config.yaml kept (exists)")
		}
	}
	cfg, _, err := config.Load(dirs.Config)
	if err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return Summary{}, fail(exitBadConfig, "%s", matcher.Sanitize(err.Error()))
		}
		return Summary{}, fail(exitFailure, "%v", err)
	}

	session := backup.New(dirs.State, now())
	host, _ := os.Hostname()
	defer func() {
		if session.Used() {
			sum.BackupDir = session.Dir()
			say("backups in %s", collapseHome(session.Dir(), home))
		}
	}()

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
		m, err := addon.LoadManifest(name, exe, dirs, env, cfg.Core.Timeout())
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
			Target:    protocol.Party{Home: home, User: getenv("USER"), Host: host},
			BackupDir: session.AddonDir(name),
			Files:     files,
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
			say("%s: interrupted", matcher.Sanitize(name))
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
		report(say, name, res)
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
	dir, err := os.MkdirTemp("", "mw-import-check-")
	if err != nil {
		return fail(exitFailure, "check config.yaml of the bundle: %v", err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, config.FileName), data, 0o600); err != nil {
		return fail(exitFailure, "check config.yaml of the bundle: %v", err)
	}
	if _, _, err := config.Load(dir); err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return fail(exitBadConfig, "config.yaml of the bundle: %s; nothing was changed", matcher.Sanitize(err.Error()))
		}
		return fail(exitFailure, "config.yaml of the bundle: %s", matcher.Sanitize(err.Error()))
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

// report prints one add-on's result: a summary line, one line per change that is
// not a plain add or unchanged (or that carries a note), then the warnings.
// Everything an add-on said is sanitised.
func report(say func(string, ...any), name string, res protocol.ImportResult) {
	name = matcher.Sanitize(name)
	var added, same int
	for _, ch := range res.Changes {
		switch ch.Action {
		case "add":
			added++
		case "same":
			same++
		}
	}
	say("%s: %d added, %d unchanged", name, added, same)
	for _, ch := range res.Changes {
		plain := ch.Action == "add" || ch.Action == "same"
		if plain && ch.Note == "" {
			continue
		}
		word, ok := changeWord[ch.Action]
		if !ok {
			word = matcher.Sanitize(ch.Action)
		}
		line := fmt.Sprintf("%s: %s: %s", name, matcher.Sanitize(ch.Subject), word)
		if ch.Note != "" {
			line += ": " + matcher.Sanitize(ch.Note)
		}
		say("%s", line)
	}
	for _, w := range res.Warnings {
		say("%s: %s", name, matcher.Sanitize(w))
	}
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
