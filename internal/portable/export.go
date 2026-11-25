// Package portable holds the orchestration of moving a workspace between
// machines: Export (this file) gathers the core's config.yaml and every enabled
// add-on's exported state into one encrypted bundle. It speaks to add-ons only
// through the lifecycle contract (pkg/protocol/lifecycle.go) and to the bundle
// only through internal/bundle.
package portable

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"my-workspace/internal/addon"
	"my-workspace/internal/bundle"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/formrun"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/internal/rchook"
	"my-workspace/internal/secrets"
	"my-workspace/pkg/protocol"
)

// Exit codes Export reports through ExitError. 78 is the code every command uses
// for a config.yaml that cannot be used.
const (
	exitFailure   = 1
	exitBadConfig = 78
)

// ExitError is a failure that carries the process exit code the command should
// end with. Msg is the whole message, without a program prefix.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

func fail(code int, format string, args ...any) error {
	return &ExitError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// ExportOptions are the inputs of Export.
type ExportOptions struct {
	// Out is the bundle file to write; empty means my-workspace-<UTC time>.mwbundle
	// in the working directory.
	Out string
	// Force replaces an existing Out. Without it an existing file is never touched.
	Force bool
	// Password encrypts the bundle; it is never empty here (the command resolves it).
	Password string
	// Getenv reads the environment (HOME, PATH, the config directories, USER).
	Getenv func(string) string
	// CorePath and CoreVersion are handed to every add-on call.
	CorePath, CoreVersion string
	// Stdout receives the bundle path; Stderr the progress and notes.
	Stdout, Stderr io.Writer
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// WithBinaries also packs the running core (CorePath) and the executable of
	// every add-on that was exported, for this machine's OS and CPU (D-04).
	WithBinaries bool
	// Extras name optional things the user asked for (protocol.ExportExtra*); each
	// is handed to every add-on's __export, and an add-on ignores one it does not
	// know (D-31).
	Extras []string
	// Trees, when set, also packs the working trees the add-ons declare, as the
	// selection says (D-17, D-18). Nil packs none and the bundle stays format 1.
	Trees *TreeSelection
	// Ctx stops a long tree packing (the spool files are then removed); nil means
	// context.Background.
	Ctx context.Context
	// TTY is the terminal the trees checklist is drawn on; nil means there is no
	// terminal, and every tree (or the ones named) is packed without asking.
	TTY *os.File
}

// Export writes the bundle and returns its path. The steps, in order:
//
//   - read config.yaml (a missing one is an error: with no config there is no
//     workspace to move);
//   - for each enabled add-on in name order, ask for its state through
//     `__export` if its manifest lists the export hook (30 s each, D-27);
//     one add-on failing fails the export, because a bundle that silently
//     lacks an add-on's state is worse than none;
//   - note on stderr each add-on that is installed but disabled: it is never
//     run, so its state is not in the bundle (D-25);
//   - write the bundle into a 0600 temporary file next to the target and put it
//     in place with a no-clobber link (or a rename with Force). The target never
//     holds an unencrypted or partial file, and the temporary file is removed on
//     every path (D-06).
//
// Only what config.yaml and an add-on's answer hand over is bundled: no
// directory of the config, state or cache folder is swept (D-01).
func Export(o ExportOptions) (string, error) {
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

	if o.Password == "" {
		return "", fail(exitFailure, "export: the bundle password is empty; nothing written")
	}

	dirs, _, err := paths.Resolve(getenv)
	if err != nil {
		return "", fail(exitFailure, "%v", err)
	}
	home := getenv("HOME")

	cfgPath := filepath.Join(dirs.Config, config.FileName)
	cfgBytes, err := fsutil.ReadResolved(cfgPath, config.MaxFileBytes)
	if errors.Is(err, os.ErrNotExist) {
		return "", fail(exitFailure, "nothing to export: %s not found in %s; run my-workspace config init first", config.FileName, dirs.Config)
	}
	if err != nil {
		return "", fail(exitFailure, "read %s: %v", config.FileName, err)
	}
	cfg, _, err := config.Load(dirs.Config)
	if err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return "", fail(exitBadConfig, "%s", matcher.Sanitize(err.Error()))
		}
		return "", fail(exitFailure, "%v", err)
	}

	// The bundled copy of config.yaml carries a work_root setting under HOME in `~`
	// form, so no absolute path of this home reaches the other machine (W-3). The
	// user's own file is never written; the secret scan, the checksums and the
	// bundle all see these bytes.
	if cfgBytes, err = EncodeConfigPaths(cfgBytes, home); err != nil {
		return "", fail(exitBadConfig, "%s", matcher.Sanitize(err.Error()))
	}

	out, err := outputPath(o.Out, now)
	if err != nil {
		return "", fail(exitFailure, "%v", err)
	}
	if !o.Force {
		// An early look, so a refusal does not cost the add-on calls; the link below
		// is what actually guarantees the file is never replaced.
		if _, lerr := os.Lstat(out); lerr == nil {
			return "", fail(exitFailure, "%s exists; not overwritten (use --force)", out)
		}
	}

	ctx := o.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	entries := []bundle.Entry{{Path: "core/config.yaml", Data: cfgBytes}}
	var offered []declared // working trees the add-ons declared and the core may pack
	seenTrees := map[string]bool{}
	sources := []secretSource{{Addon: "core", Files: []bundle.Entry{{Path: "config.yaml", Data: cfgBytes}}}}
	var manifestAddons []bundle.Addon
	exported := map[string]string{} // add-on name -> its executable, for --with-binaries
	pathEnv := getenv("PATH")

	var enabled, disabled []string
	for name, a := range cfg.Addons {
		if a.Enabled {
			enabled = append(enabled, name)
		} else {
			disabled = append(disabled, name)
		}
	}
	sort.Strings(enabled)
	sort.Strings(disabled)

	for _, name := range enabled {
		a := cfg.Addons[name]
		exe, err := addon.Resolve(name, dirs, pathEnv)
		if err != nil {
			return "", fail(exitFailure, "export: add-on %s: %s", name, matcher.Sanitize(err.Error()))
		}
		env := addon.LifecycleEnv(name, dirs, o.CorePath, o.CoreVersion, a.Settings, getenv)
		m, err := addon.LoadManifest(name, exe, dirs, env, cfg.Core.Timeout())
		if err != nil {
			return "", fail(exitFailure, "export: add-on %s: %s", name, matcher.Sanitize(err.Error()))
		}
		if !addon.HasLifecycle(m, protocol.LifecycleExport) {
			fmt.Fprintf(stderr, "export: add-on %s has no export hook; its state is not in the bundle\n", name)
			continue
		}
		res, err := addon.RunExport(exe, env, protocol.ExportRequest{Schema: 1, Home: home, Trees: o.Trees != nil, Extras: o.Extras}, addon.ExportTimeout)
		if err != nil {
			return "", fail(exitFailure, "export: add-on %s: %s", name, matcher.Sanitize(err.Error()))
		}
		if res.Schema > 1 {
			return "", fail(exitFailure, "export: add-on %s: answer schema %d is newer than this my-workspace understands; upgrade it", name, res.Schema)
		}
		for _, w := range res.Warnings {
			fmt.Fprintf(stderr, "export: %s: %s\n", name, matcher.Sanitize(w))
		}
		if o.Trees != nil {
			ok, warns := validateDecls(name, res.Trees, res.WorkRoot, home, seenTrees)
			for _, w := range warns {
				fmt.Fprintf(stderr, "export: %s\n", w)
			}
			offered = append(offered, ok...)
		}
		files := make([]string, 0, len(res.Files))
		src := secretSource{Addon: name, Refs: res.Secrets}
		for _, f := range res.Files {
			entries = append(entries, bundle.Entry{Path: path.Join("addons", name, f.Path), Data: f.Data})
			src.Files = append(src.Files, bundle.Entry{Path: f.Path, Data: f.Data})
			files = append(files, f.Path)
		}
		sources = append(sources, src)
		exported[name] = exe
		sort.Strings(files)
		manifestAddons = append(manifestAddons, bundle.Addon{
			Name:          name,
			Version:       m.Version,
			PayloadSchema: res.PayloadSchema,
			Summary:       res.Summary,
			WorkRoot:      res.WorkRoot,
			Files:         files,
			View:          res.View,
		})
	}

	// D-25: an add-on the user switched off is not run; say that its state is
	// missing, but only when it is installed (a name nobody installed is noise).
	if len(disabled) > 0 {
		installed := map[string]bool{}
		for _, f := range addon.Discover(dirs, pathEnv) {
			installed[f.Name] = true
		}
		for _, name := range disabled {
			if installed[name] {
				fmt.Fprintf(stderr, "export: add-on %s is disabled; not exported\n", name)
			}
		}
	}

	// Selection errors (an unknown id) end the export here, before anything is
	// packed or written.
	var chosen []declared
	if o.Trees != nil {
		if o.Trees.Bare && len(o.Trees.IDs) == 0 && looksLikeTreeID(o.Out, offered) {
			return "", fail(2, "export: %q looks like a tree id: write --with-trees=%s (with =); to name the bundle %s, write ./%s",
				matcher.Sanitize(o.Out), matcher.Sanitize(o.Out), matcher.Sanitize(o.Out), matcher.Sanitize(o.Out))
		}
		if chosen, err = selectTrees(offered, *o.Trees); err != nil {
			return "", err
		}
	}

	// From here until the bundle is in place, a signal stops the export and every
	// spool and the temporary bundle are removed on the way out (D-20, T-03.2-45).
	var sizes []int64
	if len(chosen) > 0 {
		var stop context.CancelFunc
		ctx, stop = notifyInterrupt(ctx)
		defer stop()
		if chosen, sizes, err = sizeAndChoose(ctx, o, chosen, dirs.Config, stderr); err != nil {
			return "", err
		}
	}
	if o.Trees != nil && len(chosen) == 0 {
		fmt.Fprintln(stderr, "export: no working trees to pack")
	}

	host, _ := os.Hostname()
	m := bundle.Manifest{
		Created:     now().UTC(),
		ToolVersion: o.CoreVersion,
		Protocol:    protocol.Version,
		Source: bundle.Source{
			User: getenv("USER"),
			Host: host,
			Home: home,
			OS:   runtime.GOOS,
			Arch: runtime.GOARCH,
		},
		Addons:  manifestAddons,
		Secrets: collectSecrets(sources),
		Shells:  hookedShells(o.CorePath, getenv),
	}
	if o.WithBinaries {
		progs, bins, err := PackBinaries(o.CorePath, exported)
		if err != nil {
			return "", fail(exitFailure, "export: %v", err)
		}
		entries = append(entries, progs...)
		m.Binaries = bins
		fmt.Fprintf(stderr, "export: packed %d programs for %s/%s\n", len(progs), bins.OS, bins.Arch)
	}
	var treeSrc []bundle.TreeSource
	if len(chosen) > 0 {
		if err := checkFreeSpace(filepath.Dir(out), sizes, len(chosen), stderr); err != nil {
			return "", err
		}
		var cleanup func()
		var treeSecrets []bundle.SecretItem
		treeSrc, treeSecrets, cleanup, err = packTrees(ctx, chosen, sizes, filepath.Dir(out), stderr)
		defer cleanup()
		if err != nil {
			if ctx.Err() != nil {
				return "", exportInterrupted()
			}
			return "", fail(exitFailure, "export: %s", matcher.Sanitize(err.Error()))
		}
		if len(treeSecrets) > 0 { // secrets inside trees are reported with the rest (D-19)
			m.Secrets = tidySecrets(append(m.Secrets.Items, treeSecrets...))
		}
	}
	if err := writeBundle(out, o.Force, o.Password, m, entries, treeSrc); err != nil {
		if len(treeSrc) > 0 && ctx.Err() != nil {
			return "", exportInterrupted()
		}
		var xe *ExitError
		if errors.As(err, &xe) {
			return "", err
		}
		if errors.Is(err, bundle.ErrTooLarge) {
			return "", fail(exitFailure, "export: %s", err)
		}
		return "", fail(exitFailure, "export: %v", err)
	}
	fmt.Fprintln(stdout, out)
	if len(treeSrc) > 0 {
		fmt.Fprintf(stderr, "export: wrote %s (%d add-ons, %d files, %d trees)\n", out, len(manifestAddons), len(entries), len(treeSrc))
	} else {
		fmt.Fprintf(stderr, "export: wrote %s (%d add-ons, %d files)\n", out, len(manifestAddons), len(entries))
	}
	reportSecrets(stderr, m.Secrets)
	return out, nil
}

// secretSource is one add-on's (or the core's) part of the bundle as the secret
// scan sees it: the files with their paths relative to the add-on's own folder,
// the bytes that are really bundled, and the references the add-on declared.
type secretSource struct {
	Addon string
	Files []bundle.Entry
	Refs  []protocol.SecretRef
}

// collectSecrets answers "which secrets does this bundle carry, and where" (D-07,
// D-08). Every file is scanned by the core's own scanner, and each add-on's
// declared references are merged with what the scan found: a reference whose
// `line N` is a line of a file with a finding is that finding (the add-on's
// subject and kind win, and the secret is counted once); a finding no reference
// claims is reported on its own, named `<file> line <n>`; a reference nothing
// confirms is still reported, because the add-on said so. Two references to one
// line (two profiles sharing a credential) are two items.
//
// The items are in the order add-on, subject, file, where, so equal state gives
// equal reports. No item holds a value.
func collectSecrets(sources []secretSource) bundle.Secrets {
	items := []bundle.SecretItem{}
	for _, src := range sources {
		byLine := map[string]map[int]int{} // file -> line -> references that claimed it
		for _, ref := range src.Refs {
			items = append(items, bundle.SecretItem{Addon: src.Addon, Subject: ref.Subject, Kind: ref.Kind, File: ref.File, Where: ref.Where})
			if n, ok := lineOfWhere(ref.Where); ok {
				if byLine[ref.File] == nil {
					byLine[ref.File] = map[int]int{}
				}
				byLine[ref.File][n]++
			}
		}
		for _, f := range src.Files {
			claimed := byLine[f.Path]
			for _, found := range secrets.Scan(f.Path, f.Data) {
				if claimed[found.Line] > 0 {
					claimed[found.Line]-- // one finding is one declared reference
					continue
				}
				items = append(items, bundle.SecretItem{
					Addon:   src.Addon,
					Subject: fmt.Sprintf("%s line %d", f.Path, found.Line),
					Kind:    found.Kind,
					File:    f.Path,
					Where:   fmt.Sprintf("line %d", found.Line),
				})
			}
		}
	}
	return tidySecrets(items)
}

// tidySecrets puts items in the order add-on, subject, file, where and counts them
// by kind.
func tidySecrets(items []bundle.SecretItem) bundle.Secrets {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch {
		case a.Addon != b.Addon:
			return a.Addon < b.Addon
		case a.Subject != b.Subject:
			return a.Subject < b.Subject
		case a.File != b.File:
			return a.File < b.File
		}
		return a.Where < b.Where
	})
	kinds := map[string]int{}
	for _, it := range items {
		kinds[it.Kind]++
	}
	return bundle.Secrets{Kinds: kinds, Items: items}
}

// lineOfWhere reads the N of a `line N` location.
func lineOfWhere(where string) (int, bool) {
	rest, ok := strings.CutPrefix(where, "line ")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n > 0
}

// reportSecrets tells the user, on w, which secrets the bundle carries: a summary
// line, then one line per item naming kind and place. It prints kinds, subjects
// and places only, never a value (MIG-02).
func reportSecrets(w io.Writer, s bundle.Secrets) {
	safe := func(text string) string { return matcher.Sanitize(secrets.Mask(text)) }
	if len(s.Items) == 0 {
		fmt.Fprintln(w, "export: bundle contains no secrets")
		return
	}
	fmt.Fprintf(w, "export: bundle contains %d secrets (%s)\n", len(s.Items), safe(subjectsLine(s.Items)))
	for _, it := range s.Items {
		fmt.Fprintf(w, "export:   %s in %s/%s %s (%s)\n", safe(it.Kind), safe(it.Addon), safe(it.File), safe(it.Where), safe(it.Subject))
	}
}

// outputPath is the absolute path of the bundle: out when given, else the default
// name in the working directory.
func outputPath(out string, now func() time.Time) (string, error) {
	if out == "" {
		out = "my-workspace-" + now().UTC().Format("20060102-150405") + bundle.Ext
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", out, err)
	}
	if strings.HasSuffix(abs, string(filepath.Separator)) {
		return "", fmt.Errorf("%s is a directory, not a file name", out)
	}
	return abs, nil
}

// writeBundle encrypts into a temporary 0600 file in the target's directory and
// puts it at out: with os.Link, which fails when out exists (no-clobber, and no
// window in which out holds a partial file), or with os.Rename when force is set.
// The temporary file is removed on every path.
func writeBundle(out string, force bool, password string, m bundle.Manifest, entries []bundle.Entry, trees []bundle.TreeSource) error {
	dir := filepath.Dir(out)
	tmp, err := os.CreateTemp(dir, ".mwbundle-*.tmp") // O_CREATE|O_EXCL, mode 0600
	if err != nil {
		return fmt.Errorf("create a temporary file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := bundle.WriteStream(tmp, password, m, entries, trees); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", out, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", out, err)
	}
	if force {
		if err := os.Rename(tmpName, out); err != nil {
			return fmt.Errorf("replace %s: %w", out, err)
		}
		return nil
	}
	if err := os.Link(tmpName, out); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fail(exitFailure, "%s exists; not overwritten (use --force)", out)
		}
		return fmt.Errorf("create %s: %w", out, err)
	}
	return nil
}

// hookedShells are the shells, among bash, zsh and fish and in that order, whose
// rc file hooks my-workspace, by a managed block or by a hand-written line, so
// an import can put the hook back (D-14). A shell whose rc file cannot be read
// or has a broken block is not listed: export never fails on a hook.
func hookedShells(corePath string, getenv func(string) string) []string {
	var shells []string
	for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
		if st, err := rchook.Detect(sh, corePath, getenv); err == nil && st.Installed {
			shells = append(shells, string(sh))
		}
	}
	return shells
}

// looksLikeTreeID reports whether the FILE argument, written after a bare
// --with-trees, is probably a tree id the user meant to give the flag: no slash, no
// bundle extension, and equal to a declared id (RESEARCH open question 6).
func looksLikeTreeID(file string, offered []declared) bool {
	if file == "" || strings.Contains(file, "/") || strings.HasSuffix(file, bundle.Ext) {
		return false
	}
	for _, d := range offered {
		if d.Decl.ID == file {
			return true
		}
	}
	return false
}

// notifyInterrupt returns ctx cancelled by SIGINT, SIGTERM or SIGHUP. A signal the
// process was started with ignored (nohup, a non-interactive background job)
// stays ignored: Notify would otherwise replace that disposition with a handler.
func notifyInterrupt(parent context.Context) (context.Context, context.CancelFunc) {
	var sigs []os.Signal
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(s) {
			sigs = append(sigs, s)
		}
	}
	if len(sigs) == 0 { // Notify with no signals would catch every one
		return context.WithCancel(parent)
	}
	return signal.NotifyContext(parent, sigs...)
}

// sizeAndChoose measures the chosen trees and, for a bare --with-trees on a
// terminal, lets the user untick some (D-18). It returns the trees still chosen
// with their sizes. Esc cancels with exit 1; a signal is exit 130.
func sizeAndChoose(ctx context.Context, o ExportOptions, chosen []declared, configDir string, stderr io.Writer) ([]declared, []int64, error) {
	noun := "repos"
	if len(chosen) == 1 {
		noun = "repo"
	}
	fmt.Fprintf(stderr, "export: measuring %d %s...\n", len(chosen), noun)
	sizes, err := measureTrees(ctx, chosen)
	if err != nil {
		return nil, nil, exportInterrupted()
	}
	if o.Trees == nil || !o.Trees.All || o.TTY == nil {
		return chosen, sizes, nil
	}
	ui, _ := config.LoadUI(configDir)
	picked, err := chooseTreesFn(o.TTY, chosen, sizes, ui.WithDefaults().Picker.Marker)
	var ie *formrun.InterruptedError
	switch {
	case err == nil:
	case errors.Is(err, formrun.ErrFormCancelled):
		return nil, nil, fail(exitFailure, "export: cancelled; nothing written")
	case errors.As(err, &ie):
		code := 130
		if s, ok := ie.Signal.(syscall.Signal); ok {
			code = 128 + int(s)
		}
		return nil, nil, fail(code, "export: interrupted (%s); nothing written", ie.Signal)
	default:
		return nil, nil, fail(exitFailure, "export: %s", matcher.Sanitize(err.Error()))
	}
	byID := make(map[string]int64, len(chosen))
	for i, d := range chosen {
		byID[d.Decl.ID] = sizes[i]
	}
	kept := make([]int64, len(picked))
	for i, d := range picked {
		kept[i] = byID[d.Decl.ID]
	}
	return picked, kept, nil
}

// checkFreeSpace refuses an export whose spools cannot fit in dir and warns when
// they fit only just (T-03.2-48). All trees are spooled before the bundle is
// written, so the check is against the sum of the selected trees, not the
// largest one. Nothing is checked when the free space cannot be told.
func checkFreeSpace(dir string, sizes []int64, n int, stderr io.Writer) error {
	free, ok := freeBytes(dir)
	if !ok {
		return nil
	}
	var sum int64
	for _, s := range sizes {
		sum += s
	}
	switch v, need := checkSpace(free, sizes); v {
	case spaceShort:
		return fail(exitFailure, "export: not enough free space in %s: %s free, at least %s needed to pack %d repos (%s of trees plus %s of room); nothing written",
			matcher.Sanitize(dir), humanSize(int64(free)), humanSize(int64(need)), n, humanSize(sum), humanSize(spaceMargin))
	case spaceTight:
		fmt.Fprintf(stderr, "export: warning: %s free in %s, the export may need up to %s; going on\n",
			humanSize(int64(free)), matcher.Sanitize(dir), humanSize(int64(need)))
	}
	return nil
}

// isTerminal reports whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// packTrees packs the chosen trees, one after the other, each into a spool file in
// dir, and returns the sources WriteStream reads. sizes[i] is the measured size of
// chosen[i] (for the progress line). All trees are spooled before the bundle is
// written because the manifest lists every size and hash first. A spool is removed
// as soon as its source has been read; the returned cleanup removes the rest and
// must run on every path (the spools hold plaintext). On an error the spools made
// so far are already removed. A cancelled ctx stops the packing and, later, the
// reading of the spools. The secret items are the files of the trees that look like
// secrets (see treeSecretItems), for the manifest.
func packTrees(ctx context.Context, chosen []declared, sizes []int64, dir string, stderr io.Writer) ([]bundle.TreeSource, []bundle.SecretItem, func(), error) {
	var spools []string
	cleanup := func() {
		for _, p := range spools {
			_ = os.Remove(p)
		}
	}
	pl := &progressLine{w: stderr, tty: isTerminal(stderr)}
	var out []bundle.TreeSource
	var items []bundle.SecretItem
	for i, d := range chosen {
		var total int64
		if i < len(sizes) {
			total = sizes[i]
		}
		pl.begin(d.Decl.ID, total)
		spool, te, notes, found, err := packTree(ctx, d.Decl.Path, dir, func(done, _ int64) { pl.update(done) })
		if err != nil {
			pl.end(0)
			cleanup()
			return nil, nil, func() {}, fmt.Errorf("pack tree %s: %w", d.Decl.ID, err)
		}
		items = append(items, treeSecretItems(d.Addon, d.Decl.ID, found)...)
		pl.end(te.Bytes)
		spools = append(spools, spool)
		te.ID = d.Decl.ID
		te.Addon = d.Addon
		te.Label = d.Decl.Label
		te.Portable = d.Decl.Portable
		te.Entry = fmt.Sprintf("trees/%04d.tar", i+1)
		fmt.Fprintf(stderr, "export: packed %s (%d files, %s)\n", matcher.Sanitize(d.Decl.ID), te.Files, humanSize(te.Bytes))
		for _, n := range notes {
			fmt.Fprintf(stderr, "export: %s: %s\n", matcher.Sanitize(d.Decl.ID), matcher.Sanitize(n))
		}
		path := spool
		out = append(out, bundle.TreeSource{Tree: te, Open: func() (io.ReadCloser, error) {
			f, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			return &ctxSpool{removeOnClose: &removeOnClose{File: f}, ctx: ctx}, nil
		}})
	}
	return out, items, cleanup, nil
}

// ctxSpool is a spool being read into the bundle: the read stops when ctx is
// cancelled, and closing removes the file.
type ctxSpool struct {
	*removeOnClose
	ctx context.Context
}

func (c *ctxSpool) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.removeOnClose.Read(p)
}

// removeOnClose deletes the file it wraps when it is closed.
type removeOnClose struct{ *os.File }

func (r *removeOnClose) Close() error {
	err := r.File.Close()
	if rerr := os.Remove(r.File.Name()); err == nil && rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		err = rerr
	}
	return err
}
