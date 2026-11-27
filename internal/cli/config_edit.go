package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/backup"
	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/formrun"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/internal/picker"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// newConfigEditCmd opens a configuration file in the user's editor and checks
// the result (FB-08, D-15, D-16): the core's config.yaml by default, or a file
// of an add-on. Everything is said on stderr; stdout stays empty so a shell
// function that captures it is never confused.
func newConfigEditCmd() *cobra.Command {
	var fileID string
	cmd := &cobra.Command{
		Use:   "edit [add-on]",
		Short: "Open config.yaml, or a file of an add-on, in $VISUAL, else $EDITOR, else vi, and check it afterwards",
		Long: "Open the core's config.yaml in $VISUAL, else $EDITOR, else vi. The editor runs\n" +
			"directly on your terminal, never through a shell. The file is backed up first\n" +
			"and checked when the editor exits; a broken file is reported with its line and\n" +
			"you choose to edit again, restore the backup or keep it.\n\n" +
			"With an add-on name the command opens one of that add-on's files: the profile\n" +
			"file it declares, or its settings block in config.yaml (the editor opens at the\n" +
			"block when it takes +N). With several files it opens a picker on your terminal with\n" +
			"the settings block first; --file <id> picks one without asking (--file settings\n" +
			"is the settings block). An add-on's own file is checked by the add-on itself,\n" +
			"when it can.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageErrorf("%s: accepts at most 1 arg(s), received %d", cmd.CommandPath(), len(args))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) == 1 {
				target = args[0]
			}
			return runConfigEdit(cmd.ErrOrStderr(), target, fileID)
		},
	}
	cmd.Flags().StringVar(&fileID, "file", "", "the id of the file to open, without asking (needs an add-on; settings is the settings block)")
	return cmd
}

// editChoice asks what to do with a file that does not pass its check and
// returns 'e' (edit again), 'r' (restore the backup) or 'k' (keep it). It is a
// variable so tests answer without a terminal.
var editChoice = askEditChoice

// editSubject names the file the question is about. runEdit sets it for the
// duration of one edit; the command runs one edit per process.
var editSubject = config.FileName

// editMaxAsks is how often an unrecognised answer is asked again before the file
// is kept as it is.
const editMaxAsks = 3

// askEditChoice asks on the terminal itself.
func askEditChoice(tty *os.File) byte { return askChoice(tty, tty) }

// askChoice writes the question to w and reads one line from r. Empty means e;
// an unrecognised answer asks again, and after editMaxAsks tries, like end of
// input, the answer is k: the file is left as the user saved it, never changed by
// a guess.
func askChoice(r io.Reader, w io.Writer) byte {
	br := bufio.NewReader(r)
	for range editMaxAsks {
		fmt.Fprintf(w, "%s is broken. [e]dit again, [r]estore the backup, [k]eep it as it is? [e] ", editSubject)
		line, err := br.ReadString('\n')
		if err != nil && line == "" {
			return 'k'
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "", "e", "edit":
			return 'e'
		case "r", "restore":
			return 'r'
		case "k", "keep":
			return 'k'
		}
	}
	return 'k'
}

// settingsFileID is the --file id of an add-on's settings block in config.yaml.
const settingsFileID = "settings"

// addonFileMax caps how many bytes of an add-on's own file the core reads to back
// it up and compare it. The add-on's loader has its own, lower cap.
const addonFileMax = 16 << 20

// editTarget is one file `config edit <add-on>` can open. Core is true for the
// add-on's settings block, which lives in config.yaml and is checked by the
// core's own loader; otherwise the file is the add-on's and its own __validate
// checks it. Line is where the editor opens (0 for the top).
type editTarget struct {
	Label, Path string
	Line        int
	Addon       string
	FileID      string
	Core        bool
}

// targetsFor lists what can be edited for an add-on, in the order the picker
// shows them: the settings block of config.yaml first (the default row), then each
// file the manifest declares, else <name>.yaml when it exists. cfgBytes is the content of config.yaml
// (nil when absent), used to find the block's line. A declared file that would
// open outside the config directory is left out.
func targetsFor(name string, m protocol.Manifest, dirs paths.Dirs, cfgBytes []byte) []editTarget {
	return buildTargets(name, m, dirs, cfgBytes, nil)
}

// buildTargets is targetsFor with a warning callback for the files it leaves out.
func buildTargets(name string, m protocol.Manifest, dirs paths.Dirs, cfgBytes []byte, warn func(string)) []editTarget {
	if warn == nil {
		warn = func(string) {}
	}
	out := []editTarget{{
		Label:  fmt.Sprintf("settings in %s (addons.%s.settings)", config.FileName, name),
		Path:   filepath.Join(dirs.Config, config.FileName),
		Line:   settingsLine(cfgBytes, name),
		Addon:  name,
		FileID: settingsFileID,
		Core:   true,
	}}
	for _, f := range m.Files {
		if f.ID == settingsFileID {
			warn(fmt.Sprintf("add-on %s declares a file with the id %q, which is reserved for the settings block; left out", name, settingsFileID))
			continue
		}
		abs, err := insideConfigDir(dirs.Config, f.Path)
		if err != nil {
			warn(fmt.Sprintf("add-on %s declares %s, which cannot be opened (%v); left out", name, matcher.Sanitize(f.Path), err))
			continue
		}
		label := matcher.Sanitize(f.Summary)
		if label == "" {
			label = matcher.Sanitize(f.ID)
		}
		out = append(out, editTarget{
			Label:  fmt.Sprintf("%s (%s)", label, matcher.Sanitize(f.Path)),
			Path:   abs,
			Addon:  name,
			FileID: f.ID,
		})
	}
	if len(m.Files) == 0 {
		own := name + ".yaml"
		abs := filepath.Join(dirs.Config, own)
		if fi, err := os.Stat(abs); err == nil && fi.Mode().IsRegular() {
			out = append(out, editTarget{Label: fmt.Sprintf("%s file (%s)", name, own), Path: abs, Addon: name, FileID: "file"})
		}
	}
	return out
}

// insideConfigDir joins a path the add-on declared to the config directory and
// checks that the file stays inside it, also after the symlinks of its directory
// are resolved (T-03.2-40). The manifest parser already refuses an absolute path,
// "..", and config.yaml; this is the second, independent check at the point of
// opening. A symlink as the file itself is the user's own arrangement (a dotfiles
// repository) and is followed, like config.yaml.
func insideConfigDir(cfgDir, declared string) (string, error) {
	if declared == "" || filepath.IsAbs(declared) || filepath.Clean(declared) != declared ||
		declared == ".." || strings.HasPrefix(declared, "../") || declared == config.FileName {
		return "", errors.New("not a clean path inside the config directory")
	}
	abs := filepath.Join(cfgDir, declared)
	root := resolveExisting(cfgDir)
	dir := resolveExisting(filepath.Dir(abs))
	if dir != root && !strings.HasPrefix(dir, root+string(filepath.Separator)) {
		return "", errors.New("it resolves outside the config directory")
	}
	return abs, nil
}

// resolveExisting resolves the symlinks of the longest existing prefix of path
// and appends the rest unchanged, so a directory that does not exist yet still
// has a comparable absolute spelling.
func resolveExisting(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return filepath.Join(path, rest)
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = parent
	}
}

// settingsLine is the line, in config.yaml, of addons.<name>.settings; when the
// key is absent the line of addons.<name>; line 0 when that is absent too or the
// file does not parse.
func settingsLine(cfgBytes []byte, name string) int {
	if len(cfgBytes) == 0 {
		return 0
	}
	doc, err := yamlio.UnmarshalNode(cfgBytes)
	if err != nil || doc == nil || len(doc.Content) == 0 {
		return 0
	}
	_, addons, idx := yamlio.MapLookup(doc.Content[0], "addons")
	if idx < 0 {
		return 0
	}
	k, entry, idx := yamlio.MapLookup(addons, name)
	if idx < 0 {
		return 0
	}
	if sk, _, sidx := yamlio.MapLookup(entry, "settings"); sidx >= 0 {
		return sk.Line
	}
	return k.Line
}

// targetPickRequest is the picker request that asks which of an add-on's files to
// open: one row per target in target order (the settings block first, the default),
// the id and the label as cells and as the search text. The title names the add-on.
func targetPickRequest(name string, ts []editTarget) protocol.PickRequest {
	req := protocol.PickRequest{
		Title:  "which file of add-on " + matcher.Sanitize(name) + "?",
		Header: []string{"file", "what"},
	}
	for _, t := range ts {
		req.Items = append(req.Items, protocol.PickItem{
			ID:     t.FileID,
			Cells:  []string{t.FileID, t.Label},
			Search: []string{t.FileID, t.Label},
		})
	}
	return req
}

// chooseTarget asks which of several targets to open, with the core's picker on
// the terminal. It returns addonsdk.ErrCancelled for Esc or Ctrl-C and any other
// picker error (a hung-up terminal included) unchanged. It is a variable so tests
// answer without a terminal.
var chooseTarget = func(tty *os.File, name string, ts []editTarget) (editTarget, error) {
	req := picker.Sanitized(targetPickRequest(name, ts))
	id, err := picker.RunWith(req, tty, os.Environ(), pickerOptions(loadPickUI(), os.Getenv))
	if err != nil {
		return editTarget{}, err
	}
	for _, t := range ts {
		if t.FileID == id {
			return t, nil
		}
	}
	return editTarget{}, fmt.Errorf("picker answered %q, which is not one of the files", id)
}

func runConfigEdit(stderr io.Writer, target, fileID string) error {
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(dirs.Config, config.FileName)

	if target == "" {
		if fileID != "" {
			return usageErrorf("--file needs an add-on: config edit <add-on> --file <id>")
		}
		tty, err := openTTY()
		if err != nil {
			fmt.Fprintf(stderr, "my-workspace: config edit needs a terminal; edit %s directly\n", cfgPath)
			return &exitError{code: 1, msg: "config edit needs a terminal"}
		}
		defer tty.Close()
		return editConfigYAML(stderr, tty, dirs, "")
	}

	if !config.ValidAddonName(target) {
		return usageErrorf("%q is not an add-on name (letters, digits and hyphens, a letter first)", matcher.Sanitize(target))
	}
	ctx, err := loadEditAddon(stderr, target, dirs)
	if err != nil {
		return err
	}
	targets := buildTargets(target, ctx.manifest, dirs, ctx.cfgBytes, func(msg string) { fmt.Fprintf(stderr, "my-workspace: warning: %s\n", msg) })

	var picked *editTarget
	if fileID != "" {
		for i := range targets {
			if targets[i].FileID == fileID {
				picked = &targets[i]
			}
		}
		if picked == nil {
			ids := make([]string, len(targets))
			for i, t := range targets {
				ids[i] = t.FileID
			}
			return usageErrorf("--file %q: add-on %s has no such file (ids: %s)", matcher.Sanitize(fileID), target, strings.Join(ids, ", "))
		}
	}

	tty, err := openTTY()
	if err != nil {
		where := cfgPath
		if picked != nil {
			where = picked.Path
		} else if len(targets) > 0 {
			where = targets[0].Path
		}
		if picked == nil && len(targets) > 1 {
			picker.WritePlainWith(stderr, picker.Sanitized(targetPickRequest(target, targets)), pickerOptions(loadPickUI(), os.Getenv))
			fmt.Fprintln(stderr, "use --file <id> to pick one")
		}
		fmt.Fprintf(stderr, "my-workspace: config edit needs a terminal; edit %s directly\n", where)
		return &exitError{code: 1, msg: "config edit needs a terminal"}
	}
	defer tty.Close()

	if picked == nil {
		switch len(targets) {
		case 1:
			picked = &targets[0]
		default:
			t, err := chooseTarget(tty, target, targets)
			if errors.Is(err, addonsdk.ErrCancelled) {
				fmt.Fprintf(stderr, "my-workspace: no file chosen; use --file <id> to pick one (ids: %s)\n", targetIDs(targets))
				return &exitError{code: 1, msg: "no file chosen"}
			}
			if err != nil {
				return err
			}
			picked = &t
		}
	}

	if picked.Core {
		return editConfigYAML(stderr, tty, dirs, picked.Addon)
	}
	return editAddonFile(stderr, tty, dirs, ctx, *picked)
}

func targetIDs(ts []editTarget) string {
	ids := make([]string, len(ts))
	for i, t := range ts {
		ids[i] = t.FileID
	}
	return strings.Join(ids, ", ")
}

// editAddon is what `config edit <add-on>` knows about its target add-on.
type editAddon struct {
	name     string
	exe      string // empty when the executable cannot be found
	manifest protocol.Manifest
	env      []string
	timeout  time.Duration
	cfgBytes []byte
}

// loadEditAddon finds the add-on and reads its manifest, through the manifest
// cache. The add-on must be named in config.yaml or be discoverable, else the
// command says to look at `my-workspace addons`. An add-on that is not enabled is
// handshaken only because the user named it, as `addons enable` does. A missing
// executable or a failed handshake still leaves the settings block editable.
func loadEditAddon(stderr io.Writer, name string, dirs paths.Dirs) (editAddon, error) {
	cfgPath := filepath.Join(dirs.Config, config.FileName)
	cfg, _, err := config.Load(dirs.Config)
	var broken *config.BrokenError
	if err != nil && !errors.As(err, &broken) {
		return editAddon{}, err
	}
	if err != nil {
		cfg = config.Default()
	}
	_, inConfig := cfg.Addons[name]
	ea := editAddon{name: name, timeout: cfg.Core.Timeout()}
	if b, rerr := fsutil.ReadResolved(cfgPath, config.MaxFileBytes); rerr == nil {
		ea.cfgBytes = b
	}

	exe, rerr := addon.Resolve(name, dirs, os.Getenv("PATH"))
	if rerr != nil {
		if !inConfig {
			fmt.Fprintf(stderr, "my-workspace: add-on %s is not in config.yaml and was not found (looked in %s and PATH); see `my-workspace addons`\n", name, dirs.Addon)
			return editAddon{}, &exitError{code: 1, msg: "add-on " + name + " not found"}
		}
		fmt.Fprintf(stderr, "my-workspace: warning: add-on %s: executable not found; only its settings can be edited\n", name)
		return ea, nil
	}
	ea.exe = exe

	core, _ := os.Executable()
	sh, perr := dialect.Parse(os.Getenv(protocol.EnvShell))
	if perr != nil {
		sh = dialect.Bash
	}
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}
	env := initgen.HandshakeEnv(name, dirs, opts, cfg.Addons[name].Settings)
	m, lerr := addon.LoadManifest(name, exe, dirs, env, ea.timeout)
	if lerr != nil {
		fmt.Fprintf(stderr, "my-workspace: warning: add-on %s: %v; its own files are not offered\n", name, lerr)
		ea.env = env
		return ea, nil
	}
	ea.manifest = m
	ea.env = append(env, protocol.EnvCommandNames+"="+addon.NamesEnv(initgen.ResolvedNames(cfg, name, m, sh)))
	return ea, nil
}

// editConfigYAML edits the core's config.yaml and checks it with the core loader.
// With settingsOf set (an add-on name) the editor opens at that add-on's settings
// block, found after the fill below; otherwise at the top.
//
// Before the editor opens, a file that loads is completed (D-30, D-32): every
// missing known key (knownKeyEdits) and the missing settings keys of each enabled
// add-on whose manifest is in the cache (fillEdits; an add-on is never run for
// this) are added blank, each with its comment, through patchConfig. A broken
// file is opened as it is, a complete one is left byte-identical, and a failed
// fill only warns: the editor still opens.
func editConfigYAML(stderr io.Writer, tty *os.File, dirs paths.Dirs, settingsOf string) error {
	cfgPath := filepath.Join(dirs.Config, config.FileName)
	if _, err := os.Lstat(cfgPath); errors.Is(err, os.ErrNotExist) {
		if _, err := config.WriteStarter(dirs.Config); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "my-workspace: %s did not exist; wrote the starter file\n", cfgPath)
	}
	fillConfigYAML(stderr, dirs)
	line := 0
	if settingsOf != "" {
		if b, err := fsutil.ReadResolved(cfgPath, config.MaxFileBytes); err == nil {
			line = settingsLine(b, settingsOf)
		}
	}
	return runEdit(stderr, tty, dirs, editSpec{
		path:    cfgPath,
		rel:     config.FileName,
		subject: config.FileName,
		max:     config.MaxFileBytes,
		line:    line,
		replay:  "new shells replay the last good init until it is fixed",
		check: func(sessionDir string) (bool, string, error) {
			_, warns, err := config.Load(dirs.Config)
			var broken *config.BrokenError
			switch {
			case err == nil:
				diag.Write(stderr, warns)
				fmt.Fprintf(stderr, "config.yaml checked: ok (backup: %s)\n", sessionDir)
				return true, "", nil
			case !errors.As(err, &broken):
				return false, "", err
			}
			fmt.Fprintf(stderr, "my-workspace: %v\n", broken)
			where := config.FileName
			if broken.Line > 0 {
				where = fmt.Sprintf("config.yaml line %d", broken.Line)
			}
			return false, where, nil
		},
	})
}

// fillConfigYAML adds the missing keys of config.yaml before `config edit` opens
// it; see editConfigYAML. It reports what it added on stderr.
func fillConfigYAML(stderr io.Writer, dirs paths.Dirs) {
	cfg, _, err := config.Load(dirs.Config)
	if err != nil {
		return // broken or unreadable: the editor opens on it as it is
	}
	var edits []configEdit
	names := make([]string, 0, len(cfg.Addons))
	for name, a := range cfg.Addons {
		if a.Enabled {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		exe, err := addon.Resolve(name, dirs, os.Getenv("PATH"))
		if err != nil {
			continue
		}
		if m, ok := addon.CachedManifest(name, exe, dirs); ok {
			edits = append(edits, fillEdits(name, &m)...)
		}
	}
	edits = append(edits, knownKeyEdits()...)
	res, err := patchConfig(filepath.Join(dirs.Config, config.FileName), edits, verifyEdits)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: warning: config.yaml: missing keys not added: %v\n", err)
		return
	}
	if res.added > 0 {
		fmt.Fprintf(stderr, "config.yaml: added %d missing keys (each with a comment)\n", res.added)
	}
}

// runFill is addon.RunFill behind a seam, so tests answer without an add-on.
var runFill = addon.RunFill

// editAddonFile edits one of the add-on's own files and has the add-on check it.
// Before the editor opens, an add-on that lists protocol.FeatureFill is asked to
// add the file's missing keys (`__fill`, D-32); a failure is one warning and the
// editor still opens. An add-on without the feature is never asked.
func editAddonFile(stderr io.Writer, tty *os.File, dirs paths.Dirs, ea editAddon, t editTarget) error {
	subject, err := filepath.Rel(dirs.Config, t.Path)
	if err != nil {
		subject = filepath.Base(t.Path)
	}
	if err := os.MkdirAll(filepath.Dir(t.Path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(t.Path), err)
	}
	if ea.exe != "" && slices.Contains(ea.manifest.Features, protocol.FeatureFill) {
		req := protocol.FillRequest{Schema: 1, File: t.FileID, Path: t.Path}
		ans, err := runFill(ea.exe, ea.env, req, ea.timeout)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "my-workspace: warning: %s: missing keys not filled: add-on %s __fill: %v\n", subject, ea.name, err)
		default:
			for _, p := range ans.Problems {
				fmt.Fprintf(stderr, "my-workspace: warning: %s: %s\n", subject, p)
			}
			if ans.Changed {
				fmt.Fprintf(stderr, "filled missing keys in %s\n", subject)
			}
		}
	}
	return runEdit(stderr, tty, dirs, editSpec{
		path:    t.Path,
		rel:     filepath.Join(ea.name, subject),
		subject: subject,
		max:     addonFileMax,
		check: func(sessionDir string) (bool, string, error) {
			if ea.exe == "" || !slices.Contains(ea.manifest.Features, protocol.FeatureValidate) {
				fmt.Fprintf(stderr, "not validated (add-on %s has no __validate)\n", ea.name)
				return true, "", nil
			}
			req := protocol.ValidateRequest{Schema: 1, File: t.FileID, Path: t.Path}
			ans, err := addon.RunValidate(ea.exe, ea.env, req, ea.timeout)
			if err != nil {
				fmt.Fprintf(stderr, "my-workspace: %s was not validated: add-on %s __validate: %v\n", subject, ea.name, err)
				return true, "", nil
			}
			where := subject
			for i, p := range ans.Problems {
				at := subject
				if p.Line > 0 {
					at = fmt.Sprintf("%s line %d", subject, p.Line)
				}
				if i == 0 {
					where = at
				}
				if ans.OK {
					fmt.Fprintf(stderr, "my-workspace: warning: %s: %s\n", at, p.Message)
				} else {
					fmt.Fprintf(stderr, "my-workspace: %s: %s\n", at, p.Message)
				}
			}
			if ans.OK {
				fmt.Fprintf(stderr, "%s checked by add-on %s: ok (backup: %s)\n", subject, ea.name, sessionDir)
				return true, "", nil
			}
			if len(ans.Problems) == 0 {
				fmt.Fprintf(stderr, "my-workspace: %s: add-on %s rejected the file without saying why\n", subject, ea.name)
			}
			return false, where, nil
		},
	})
}

// editSpec describes one edit: the file, where the editor opens, and how the
// result is checked.
type editSpec struct {
	path    string // absolute
	rel     string // path inside the backup session
	subject string // how messages name the file
	max     int64
	line    int
	// replay is the consequence of a broken file to tell the user, "" for none.
	replay string
	// check runs after the editor exited and prints its own findings. ok is false
	// for a file that is broken; where then names its first problem.
	check func(sessionDir string) (ok bool, where string, err error)
}

// runEdit is the backup, editor, check and recover loop shared by every target.
func runEdit(stderr io.Writer, tty *os.File, dirs paths.Dirs, s editSpec) error {
	prevSubject := editSubject
	editSubject = s.subject
	defer func() { editSubject = prevSubject }()

	before, err := fsutil.ReadResolved(s.path, s.max)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", s.path, err)
	}
	session := backup.New(dirs.State, time.Now())
	saved, err := session.Save(s.path, s.rel)
	if err != nil {
		return err
	}
	argv := formrun.ChooseEditor(os.Getenv, "vi")
	note := ""
	if s.replay != "" {
		note = s.replay + "; "
	}

	line := s.line
	for {
		runErr := formrun.RunEditor(argv, s.path, line, tty)
		line = 0
		interrupted := errors.Is(runErr, formrun.ErrInterrupted)
		if runErr != nil && !interrupted {
			return runErr
		}

		after, err := fsutil.ReadResolved(s.path, s.max)
		exists := err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read %s: %w", s.path, err)
		}
		if exists == existed && bytes.Equal(before, after) && !interrupted {
			if saved {
				_ = os.RemoveAll(session.Dir())
			}
			fmt.Fprintln(stderr, "no changes")
			return nil
		}
		ok, where, err := s.check(session.Dir())
		if err != nil {
			return err
		}
		if ok {
			if interrupted {
				return &exitError{code: exitInterrupted, msg: "interrupted"}
			}
			return nil
		}

		if interrupted {
			sep := ";"
			if s.replay != "" {
				sep = strings.TrimSuffix(", "+note, " ")
			}
			fmt.Fprintf(stderr, "my-workspace: interrupted; %s is still broken%s the file before your edit is in %s\n", s.subject, sep, session.Dir())
			return &exitError{code: exitInterrupted, msg: "interrupted"}
		}
		switch editChoice(tty) {
		case 'e':
			continue
		case 'r':
			if !existed {
				if err := os.Remove(s.path); err != nil {
					return fmt.Errorf("restore %s: %w", s.path, err)
				}
				fmt.Fprintf(stderr, "removed %s: it did not exist before your edit\n", s.subject)
				return nil
			}
			err := fsutil.UpdateFile(s.path, 0o600, s.max, func([]byte) ([]byte, error) { return before, nil })
			if err != nil {
				return fmt.Errorf("restore %s: %w", s.path, err)
			}
			fmt.Fprintf(stderr, "restored %s from %s\n", s.subject, filepath.Join(session.Dir(), s.rel))
			return nil
		default:
			fmt.Fprintf(stderr, "my-workspace: kept as it is, still broken at %s; %sthe file before your edit is in %s\n", where, note, session.Dir())
			return &exitError{code: 1, msg: s.subject + " is broken"}
		}
	}
}

// exitInterrupted is the status of a command ended by Ctrl-C or SIGTERM
// (128 + SIGINT).
const exitInterrupted = 130
