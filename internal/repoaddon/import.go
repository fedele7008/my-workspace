package repoaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Import is the add-on's `__import` handler: it merges the bundle's profiles
// into this machine's repo.yaml with existing-wins (Store.Merge, D-13). A profile
// whose checkout path is already registered is unchanged when it is equal and
// kept as the user has it when it differs (the differing fields are named); a new
// path is added, without its alias when another profile has that alias; one that
// fails the profile checks is skipped with the reason. Before repo.yaml is
// changed it is copied into the backup folder the core handed over, so a profile
// list that was already there can be put back by hand (D-16). An import that adds
// nothing touches nothing and makes no backup.
//
// Paths travel as the bundle holds them: `~/work` resolves against this
// machine's home, so profiles keep working under another $HOME. A parent that is
// an absolute path outside this home is kept as written and warned about. A
// profile is never lost to an alias clash.
func Import(ctx addonsdk.Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
	res := protocol.ImportResult{Schema: 1, Changes: []protocol.Change{}}
	var data []byte
	found := false
	for _, f := range req.Files {
		if f.Path == "repo.yaml" {
			data, found = f.Data, true
		}
	}
	if !found {
		return res, nil
	}
	home := req.Target.Home
	if home == "" || !filepath.IsAbs(home) {
		return res, errors.New("import request carries no absolute target home directory")
	}
	if ctx.AddonConfig == "" {
		return res, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}

	st, err := parse(data)
	if err != nil {
		return res, err
	}
	es, warns := st.entries(home)
	res.Warnings = append(res.Warnings, warns...)
	bundled := profilesOf(es)
	for _, p := range bundled {
		if filepath.IsAbs(p.Parent) && !underDir(p.Parent, home) {
			res.Warnings = append(res.Warnings, "absolute path kept: "+p.Parent)
		}
	}

	store := &Store{Path: ctx.AddonConfig, Home: home}
	merged, err := store.Merge(bundled, MergeOptions{
		DryRun: req.DryRun,
		Backup: func() error {
			resolved, err := fsutil.ResolveForWrite(store.Path)
			if err != nil {
				return err
			}
			backedUp, err := addonsdk.BackupFile(req.BackupDir, resolved, "repo.yaml")
			if err != nil {
				return err
			}
			if backedUp {
				res.BackedUp = append(res.BackedUp, "repo.yaml")
			}
			return nil
		},
	})
	if err != nil {
		return res, err
	}
	if req.DryRun && len(merged.Added)+len(merged.AliasDropped) > 0 {
		// backed_up says what a real run would copy first: repo.yaml, when there is one.
		if _, err := os.Lstat(store.Path); err == nil {
			res.BackedUp = append(res.BackedUp, "repo.yaml")
		}
	}

	// One change per checkout, in the bundle's order: a path listed twice in the
	// bundle is reported once, by the first listing.
	byID := map[string]protocol.Change{}
	put := func(p Profile, ch protocol.Change) {
		id := store.identity(p)
		if _, dup := byID[id]; !dup {
			ch.Kind, ch.Subject = "profile", p.Name()
			byID[id] = ch
		}
	}
	for _, p := range merged.Added {
		put(p, protocol.Change{Action: "add"})
	}
	for i, p := range merged.AliasDropped {
		lost := merged.AliasLost[i]
		put(p, protocol.Change{Action: "add", Note: "alias " + lost.Alias + " is used by " + lost.UsedBy + "; added without an alias"})
	}
	for _, p := range merged.Same {
		put(p, protocol.Change{Action: "same"})
	}
	for _, k := range merged.Kept {
		put(k.Profile, protocol.Change{Action: "keep", Note: "kept your profile; differs in " + strings.Join(k.Fields, ", ")})
	}
	for _, sk := range merged.Skipped {
		put(sk.Profile, protocol.Change{Action: "skip", Note: sk.Reason})
	}
	seen := map[string]bool{}
	for _, p := range bundled {
		id := store.identity(p)
		if seen[id] {
			continue
		}
		seen[id] = true
		if ch, ok := byID[id]; ok {
			res.Changes = append(res.Changes, ch)
		}
	}
	return res, nil
}

// underDir reports whether path is dir or below it.
func underDir(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	return path == dir || strings.HasPrefix(path, dir+"/")
}
