package portable

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
)

// The pending store (D-17, A3) holds the data of add-ons that could not take it
// at import time: an encrypted copy of the original bundle, and an index that
// says which add-on waits for what. The index names the add-on, the bundle copy,
// the date, who made the bundle and why it waits; it never holds a value.
//
//	<state>/pending/            0700
//	<state>/pending/<hash>.mwbundle   0600, first 16 hex of the bundle's sha256
//	<state>/pending/pending.json      0600, {"version":1,"entries":[...]}
const (
	pendingDirName   = "pending"
	pendingIndexName = "pending.json"
	pendingVersion   = 1
	pendingMaxIndex  = 1 << 20
)

// pendingBundleRE is the only spelling of a kept bundle's file name, so an index
// that was edited by hand cannot point outside the pending folder.
var pendingBundleRE = regexp.MustCompile(`^[0-9a-f]{16}\.mwbundle$`)

// PendingEntry is one add-on's data waiting for `import --resume`. Bundle is the
// file name of the kept bundle inside the pending folder.
type PendingEntry struct {
	Addon   string    `json:"addon"`
	Bundle  string    `json:"bundle"`
	Created time.Time `json:"created"`
	Source  string    `json:"source"`
	Reason  string    `json:"reason"`
}

type pendingIndex struct {
	Version int            `json:"version"`
	Entries []PendingEntry `json:"entries"`
}

// PendingDir is the folder that holds the kept bundles and their index.
func PendingDir(stateDir string) string { return filepath.Join(stateDir, pendingDirName) }

// PendingIndexPath is the index file, for messages that name it.
func PendingIndexPath(stateDir string) string {
	return filepath.Join(PendingDir(stateDir), pendingIndexName)
}

// AddPending keeps the data of e.Addon for later: it copies the bundle file at
// bundlePath into the pending folder (0600, named by its hash; a copy that is
// already there is left alone) and records e in the index. e.Bundle is set here.
// An entry with the same add-on and bundle is replaced, so keeping the same data
// twice leaves one entry (and keeps the date of the first).
func AddPending(stateDir, bundlePath string, e PendingEntry) error {
	raw, err := fsutil.ReadResolved(bundlePath, bundleFileMax)
	if err != nil {
		return fmt.Errorf("read %s: %s", matcher.Sanitize(bundlePath), matcher.Sanitize(unwrapPathError(err)))
	}
	return addPending(stateDir, raw, e)
}

func addPending(stateDir string, raw []byte, e PendingEntry) error {
	if !config.ValidAddonName(e.Addon) {
		return fmt.Errorf("%q is not an add-on name", matcher.Sanitize(e.Addon))
	}
	sum := sha256.Sum256(raw)
	e.Bundle = hex.EncodeToString(sum[:8]) + bundle.Ext
	e.Created = e.Created.UTC().Truncate(time.Second)
	dir := PendingDir(stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Stat(dir); err == nil && fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return fsutil.UpdateFile(PendingIndexPath(stateDir), 0o600, pendingMaxIndex, func(old []byte) ([]byte, error) {
		idx, err := parsePendingIndex(old)
		if err != nil {
			return nil, err
		}
		// The copy goes first, inside the lock: an entry never names a file that is
		// not there, and a resume that removes unused copies cannot take this one.
		copyPath := filepath.Join(dir, e.Bundle)
		if _, err := os.Lstat(copyPath); errors.Is(err, os.ErrNotExist) {
			if err := fsutil.WriteFileAtomic(copyPath, raw, 0o600); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		replaced := false
		for i, have := range idx.Entries {
			if have.Addon == e.Addon && have.Bundle == e.Bundle {
				e.Created = have.Created
				idx.Entries[i] = e
				replaced = true
			}
		}
		if !replaced {
			idx.Entries = append(idx.Entries, e)
		}
		return encodePendingIndex(idx)
	})
}

// ListPending reads the index. A missing folder or file is no entries. The
// entries are in add-on, then bundle order.
func ListPending(stateDir string) ([]PendingEntry, error) {
	data, err := fsutil.ReadResolved(PendingIndexPath(stateDir), pendingMaxIndex)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New(matcher.Sanitize(unwrapPathError(err)))
	}
	idx, err := parsePendingIndex(data)
	if err != nil {
		return nil, err
	}
	return idx.Entries, nil
}

// parsePendingIndex decodes the index and checks every entry, so nothing read
// from it can name a file outside the pending folder or an invalid add-on.
func parsePendingIndex(data []byte) (pendingIndex, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return pendingIndex{Version: pendingVersion}, nil
	}
	var idx pendingIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return pendingIndex{}, errors.New("is not valid JSON")
	}
	if idx.Version != pendingVersion {
		return pendingIndex{}, fmt.Errorf("has version %d, which this my-workspace does not read", idx.Version)
	}
	for i, e := range idx.Entries {
		if !config.ValidAddonName(e.Addon) || !pendingBundleRE.MatchString(e.Bundle) {
			return pendingIndex{}, fmt.Errorf("entry %d is not valid", i+1)
		}
	}
	return idx, nil
}

func encodePendingIndex(idx pendingIndex) ([]byte, error) {
	idx.Version = pendingVersion
	sort.SliceStable(idx.Entries, func(i, j int) bool {
		a, b := idx.Entries[i], idx.Entries[j]
		if a.Addon != b.Addon {
			return a.Addon < b.Addon
		}
		return a.Bundle < b.Bundle
	})
	if idx.Entries == nil {
		idx.Entries = []PendingEntry{}
	}
	out, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// removePending drops e from the index, and then the kept bundle copy when no
// remaining entry names it.
func removePending(stateDir string, e PendingEntry) error {
	var unused bool
	err := fsutil.UpdateFile(PendingIndexPath(stateDir), 0o600, pendingMaxIndex, func(old []byte) ([]byte, error) {
		idx, err := parsePendingIndex(old)
		if err != nil {
			return nil, err
		}
		keep := idx.Entries[:0]
		still := false
		for _, have := range idx.Entries {
			if have.Addon == e.Addon && have.Bundle == e.Bundle {
				continue
			}
			if have.Bundle == e.Bundle {
				still = true
			}
			keep = append(keep, have)
		}
		idx.Entries = keep
		unused = !still
		return encodePendingIndex(idx)
	})
	if err != nil {
		return err
	}
	if unused {
		if err := os.Remove(filepath.Join(PendingDir(stateDir), e.Bundle)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Resume applies the data that earlier imports kept aside (D-17): for each
// pending add-on that is now enabled, installed and able to import, the same
// per-add-on step as Import runs against the kept bundle, with the same flags,
// summary, backups and dry run. An applied entry is removed, and a kept bundle
// no entry needs is deleted. Add-ons that are still unavailable are listed as
// `still pending`. The password (o.Password, or o.AskPassword when that is empty)
// is asked only when something is pending, and tried on every kept bundle.
//
// An add-on that is enabled but not installed, and whose program the kept bundle
// carries, may have that program installed from the bundle, after the same
// question as Import asks (or --yes): installPrograms is the only way a kept
// program is written, so nothing of it is written or run without a yes (D-24 as
// amended, D-17). The core program is never installed here.
func Resume(o ImportOptions) (sum Summary, err error) {
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	stderr := o.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	if o.Run == nil {
		return Summary{}, fail(exitFailure, "import --resume: no runner for the add-on calls")
	}
	prefix := "import --resume: "
	if o.DryRun {
		prefix = "import --resume (dry run): "
	}
	say := func(format string, args ...any) { fmt.Fprintf(stderr, prefix+format+"\n", args...) }

	dirs, _, err := paths.Resolve(getenv)
	if err != nil {
		return Summary{}, fail(exitFailure, "%v", err)
	}
	home := getenv("HOME")
	entries, err := ListPending(dirs.State)
	if err != nil {
		return Summary{}, fail(exitFailure, "%s: %s", PendingIndexPath(dirs.State), err)
	}
	if len(entries) == 0 {
		say("nothing pending")
		return Summary{}, nil
	}

	cfg, _, err := config.Load(dirs.Config)
	if err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return Summary{}, fail(exitBadConfig, "%s", matcher.Sanitize(err.Error()))
		}
		return Summary{}, fail(exitFailure, "%v", err)
	}
	password := o.Password
	if password == "" && o.AskPassword != nil {
		if password, err = o.AskPassword(); err != nil {
			return Summary{}, err
		}
	}
	if password == "" {
		return Summary{}, fail(exitFailure, "import --resume: the bundle password is empty")
	}

	session := backup.New(dirs.State, now())
	wouldBackup := false
	defer func() {
		switch {
		case o.DryRun && wouldBackup:
			say("backups would go to %s", collapseHome(session.Dir(), home))
		case !o.DryRun && session.Used():
			sum.BackupDir = session.Dir()
			say("backups in %s", collapseHome(session.Dir(), home))
		}
	}()
	manifestDirs := dirs
	if o.DryRun {
		manifestDirs.Cache = ""
	}
	host, _ := os.Hostname()
	step := &addonStep{
		o: o, say: say, dirs: dirs, manifestDirs: manifestDirs, cfg: cfg,
		getenv: getenv, home: home, host: host, pathEnv: getenv("PATH"), session: session,
	}

	var counts reportCounts
	remaining := 0
	stillPending := func(e PendingEntry, why string) {
		remaining++
		say("still pending: %s (%s)", matcher.Sanitize(e.Addon), matcher.Sanitize(why))
	}

	// One bundle at a time, so each is opened once whatever number of add-ons
	// wait in it.
	for start := 0; start < len(entries); {
		end := start
		for end < len(entries) && entries[end].Bundle == entries[start].Bundle {
			end++
		}
		group := entries[start:end]
		start = end

		c, why := openPending(dirs.State, group[0].Bundle, password)
		if c == nil {
			say("%s: %s", group[0].Bundle, why)
			sum.Failures++
			for _, e := range group {
				stillPending(e, "its kept bundle cannot be opened")
			}
			continue
		}
		// The programs of this group's enabled, missing add-ons that the kept bundle
		// carries. They go through the same gate as Import, and nothing else of the
		// bundle (the core, other add-ons) is ever written.
		var prog programsOutcome
		if want := resumeCandidates(c, group, cfg, dirs, getenv("PATH")); len(want) > 0 {
			prog = step.installPrograms(c, func(file string) bool { return want[file] })
			if prog.failed {
				sum.Failures++
			}
		}
		for _, e := range group {
			var ba *bundle.Addon
			for i := range c.Manifest.Addons {
				if c.Manifest.Addons[i].Name == e.Addon {
					ba = &c.Manifest.Addons[i]
				}
			}
			if ba == nil {
				stillPending(e, "its kept bundle holds no data for it")
				continue
			}
			exe, env, why := step.ready(e.Addon)
			if why == reasonNotInstalled && prog.gated[e.Addon] {
				switch {
				case o.DryRun && prog.consent == consentYes:
					say("add-on %s: would take its data once its program is installed from the bundle", clean(e.Addon))
					continue
				case prog.consent == consentDryRun:
					say("add-on %s: a real import asks before it installs and runs its program; on yes the add-on takes its data, otherwise its data is kept for later", clean(e.Addon))
					continue
				case prog.held[e.Addon]:
					why = ReasonNotConfirmed
				}
			}
			if why != "" {
				stillPending(e, why)
				continue
			}
			r := step.run(e.Addon, *ba, c, exe, env)
			counts.add(r.counts)
			switch {
			case r.interrupted != 0:
				sum.Failures += counts.failures
				return sum, fail(r.interrupted, "import --resume interrupted during add-on %s", matcher.Sanitize(e.Addon))
			case r.failed:
				sum.Failed++
				stillPending(e, "its import failed")
				continue
			}
			if r.backedUp {
				wouldBackup = true
			}
			if !o.DryRun {
				if err := removePending(dirs.State, e); err != nil {
					say("%s: its entry could not be removed: %s", matcher.Sanitize(e.Addon), matcher.Sanitize(err.Error()))
					sum.Failures++
				}
			}
		}
	}
	sum.Failures += counts.failures
	if len(counts.failedNames) > 0 {
		say("failed: %s", strings.Join(counts.failedNames, ", "))
	}
	return sum, nil
}

// resumeCandidates are the program file names a resume may install from the kept
// bundle c: for each entry of the group whose add-on is enabled in cfg and cannot
// be resolved, the bundle's bin/my-workspace-<add-on> when its manifest lists it.
// The core and programs of other add-ons are never candidates.
func resumeCandidates(c *bundle.Contents, group []PendingEntry, cfg config.Config, dirs paths.Dirs, pathEnv string) map[string]bool {
	b := c.Manifest.Binaries
	if b == nil {
		return nil
	}
	listed := map[string]bool{}
	for _, f := range b.Files {
		listed[f] = true
	}
	want := map[string]bool{}
	for _, e := range group {
		if a, ok := cfg.Addons[e.Addon]; !ok || !a.Enabled {
			continue
		}
		if _, err := addon.Resolve(e.Addon, dirs, pathEnv); err == nil {
			continue
		}
		file := addon.Prefix + e.Addon
		if listed[binDir+file] {
			want[file] = true
		}
	}
	return want
}

// openPending reads and opens one kept bundle. On failure the bundle is nil and
// reason says why, without the password.
func openPending(stateDir, name, password string) (*bundle.Contents, string) {
	raw, err := fsutil.ReadResolved(filepath.Join(PendingDir(stateDir), name), bundleFileMax)
	if err != nil {
		return nil, "cannot read it: " + matcher.Sanitize(unwrapPathError(err))
	}
	c, err := bundle.Read(bytes.NewReader(raw), password)
	if err != nil {
		return nil, matcher.Sanitize(err.Error())
	}
	if len(c.Bad) > 0 {
		return nil, "it does not match its checksums"
	}
	return c, ""
}
