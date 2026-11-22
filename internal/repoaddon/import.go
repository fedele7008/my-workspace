package repoaddon

import (
	"errors"
	"path/filepath"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Import is the add-on's `__import` handler: it registers the bundle's profiles
// in this machine's repo.yaml. A profile whose checkout path is already
// registered is reported as unchanged; the others are added. Before repo.yaml is
// changed it is copied into the backup folder the core handed over, so a profile
// list that was already there can be put back by hand. An import that adds
// nothing touches nothing and makes no backup.
//
// Paths travel as the bundle holds them: `~/work` resolves against this
// machine's home, so profiles keep working under another $HOME. A parent that is
// an absolute path outside this home is kept as written and warned about. A
// profile whose alias another registered profile already uses fails the import
// (the merge rules are a later plan's).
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
	current, _, err := store.Load()
	if err != nil {
		return res, err
	}
	registered := make(map[string]bool, len(current))
	for _, p := range current {
		registered[store.identity(p)] = true
	}
	var fresh []Profile
	for _, p := range bundled {
		id := store.identity(p)
		if registered[id] {
			continue
		}
		registered[id] = true // a path listed twice in the bundle is added once
		fresh = append(fresh, p)
	}

	added := map[string]bool{}
	if len(fresh) > 0 && !req.DryRun {
		resolved, err := fsutil.ResolveForWrite(store.Path)
		if err != nil {
			return res, err
		}
		backedUp, err := addonsdk.BackupFile(req.BackupDir, resolved, "repo.yaml")
		if err != nil {
			return res, err
		}
		if backedUp {
			res.BackedUp = append(res.BackedUp, "repo.yaml")
		}
		done, err := store.Add(fresh, AddOptions{SkipRegistered: true})
		if err != nil {
			return res, err
		}
		for _, p := range done {
			added[store.identity(p)] = true
		}
	} else if req.DryRun {
		for _, p := range fresh {
			added[store.identity(p)] = true
		}
	}

	seen := map[string]bool{}
	for _, p := range bundled {
		id := store.identity(p)
		if seen[id] {
			continue
		}
		seen[id] = true
		action := "same"
		if added[id] {
			action = "add"
		}
		res.Changes = append(res.Changes, protocol.Change{Action: action, Kind: "profile", Subject: p.Name()})
	}
	return res, nil
}

// underDir reports whether path is dir or below it.
func underDir(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	return path == dir || strings.HasPrefix(path, dir+"/")
}
