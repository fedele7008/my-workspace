package repoaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Query answers the capabilities the manifest lists in Provides.
//
// repo.resolve: the request carries an absolute path and the answer names the
// registered profile that contains it (REPO-08, ADDON-05).
//
// repo.list: the request is `{}` and the answer lists every registered profile
// in repo.yaml order, without its remote (D-13, D-15, D-17).
func Query(ctx addonsdk.Context, capability string, req json.RawMessage) (any, error) {
	switch capability {
	case protocol.CapRepoResolve:
		return queryResolve(ctx, req)
	case protocol.CapRepoList:
		return queryList(ctx, req)
	}
	return nil, fmt.Errorf("unknown capability %q", capability)
}

// listReserve is the room kept below protocol.QueryLimit for the answer's own
// framing, so the core's cap on an answer is never the one that cuts it.
const listReserve = 256

// queryList answers repo.list. It stops before the marshalled answer would pass
// protocol.QueryLimit and says so with truncated:true, so the consumer gets whole
// entries only and is told when the list is short.
func queryList(ctx addonsdk.Context, req json.RawMessage) (any, error) {
	var r protocol.RepoListRequest
	if err := json.Unmarshal(req, &r); err != nil {
		return nil, fmt.Errorf("bad request: %w", err)
	}
	a, err := newApp(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	profiles, _, err := a.Store.Load()
	if err != nil {
		return nil, err
	}
	// The bytes of `{"profiles":[],"truncated":true}`, then one entry and one
	// comma at a time.
	size := len(`{"profiles":[],"truncated":true}`)
	resp := protocol.RepoListResponse{Profiles: make([]protocol.RepoListEntry, 0, len(profiles))}
	for _, p := range profiles {
		e := protocol.RepoListEntry{Alias: p.Alias, Dir: p.Dir, Project: p.Project, Version: p.Version, Path: p.Path(a.Home)}
		b, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		if size+len(b)+1 > protocol.QueryLimit-listReserve {
			resp.Truncated = true
			break
		}
		size += len(b) + 1
		resp.Profiles = append(resp.Profiles, e)
	}
	return resp, nil
}

// queryResolve answers repo.resolve.
func queryResolve(ctx addonsdk.Context, req json.RawMessage) (any, error) {
	var r protocol.RepoResolveRequest
	if err := json.Unmarshal(req, &r); err != nil {
		return nil, fmt.Errorf("bad request: %w", err)
	}
	switch {
	case r.Path == "":
		return nil, errors.New("request has no path")
	case !filepath.IsAbs(r.Path):
		return nil, fmt.Errorf("path %q is not absolute", r.Path)
	}
	a, err := newApp(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	profiles, _, err := a.Store.Load()
	if err != nil {
		return nil, err
	}
	p, sub, ok := ResolvePath(profiles, a.Home, r.Path)
	if !ok {
		return protocol.RepoResolveResponse{Found: false}, nil
	}
	return protocol.RepoResolveResponse{
		Found: true,
		Profile: &protocol.RepoProfile{
			Alias:   p.Alias,
			Project: p.Project,
			Version: p.Version,
			Parent:  p.Parent,
			Dir:     p.Dir,
			Path:    p.Path(a.Home),
			Remote:  RedactURL(p.Remote), // the answer goes to other add-ons: never the password (WR-02)
			Ref:     p.Ref,
			RefType: p.RefType,
		},
		Subpath: sub,
	}, nil
}

// ResolvePath finds the registered profile whose directory contains path
// (absolute) and returns it with the slash-separated subpath of path below it,
// "" at the repository root. Both sides are compared with symlinks resolved, so
// a directory reached through a symlinked parent still matches, and containment
// is decided at path-component boundaries (a path under prod-7.20 is not inside
// prod-7.2). With nested profiles the deepest one wins; two profiles on one
// directory resolve to the first in file order.
func ResolvePath(profiles []Profile, home, path string) (Profile, string, bool) {
	target := canonical(path)
	var (
		best    Profile
		bestDir string
		bestSub string
		found   bool
	)
	for _, p := range profiles {
		dir := canonical(p.Path(home))
		rel, ok := within(dir, target)
		if !ok || (found && len(dir) <= len(bestDir)) {
			continue
		}
		best, bestDir, bestSub, found = p, dir, rel, true
	}
	return best, bestSub, found
}

// within reports whether target is dir or below it, and the slash-separated
// path of target below dir ("" for dir itself). filepath.Rel works on
// components, so a sibling that merely shares a name prefix is outside.
func within(dir, target string) (string, bool) {
	rel, err := filepath.Rel(dir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return filepath.ToSlash(rel), true
}

// canonical cleans p and resolves its symlinks. A path that does not exist is
// resolved through its deepest existing ancestor, so a missing directory below a
// symlinked parent still lines up with an existing path below the same parent;
// with nothing existing it is just filepath.Clean.
func canonical(p string) string {
	p = filepath.Clean(p)
	var tail []string
	for cur := p; ; {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real
		} else if !errors.Is(err, os.ErrNotExist) {
			return p
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
