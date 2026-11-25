package rbtaddon

import (
	"errors"
	"fmt"
	"os"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// noteRepoOff is the note that the repo add-on is not there to ask. A caller that
// would only be repeating it on every call leaves it out.
const noteRepoOff = "the repo add-on is not enabled"

// currentRepo asks the core which registered repo contains the working directory
// (the repo.resolve capability); the rbt add-on never reads repo.yaml itself. It
// returns the repo, or nil with a note saying why there is none: nil and no note
// when the directory is simply not inside a registered repo, noteRepoOff when
// there is nobody to ask, and `repo.resolve failed: ...` for any other failure.
// An answer is context only; a caller never fails because of it.
//
// The answer is memoised on the App: the profile selection, the link offer and
// the verbs may each want it, and one call asks the core once.
func (a *App) currentRepo() (repo *protocol.RepoProfile, note string) {
	if !a.repoAsked {
		a.repo, a.repoNote = a.askRepo()
		a.repoAsked = true
	}
	return a.repo, a.repoNote
}

// askRepo is the uncached repo.resolve query behind currentRepo.
func (a *App) askRepo() (repo *protocol.RepoProfile, note string) {
	if a.Ctx.Core == "" {
		return nil, noteRepoOff
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Sprintf("repo.resolve failed: %s", matcher.Sanitize(err.Error()))
	}
	var resp protocol.RepoResolveResponse
	err = a.Ctx.Query(protocol.CapRepoResolve, protocol.RepoResolveRequest{Path: wd}, &resp)
	switch {
	case errors.Is(err, addonsdk.ErrQueryUnavailable):
		return nil, noteRepoOff
	case err != nil:
		return nil, fmt.Sprintf("repo.resolve failed: %s", matcher.Sanitize(err.Error()))
	case !resp.Found || resp.Profile == nil:
		return nil, ""
	}
	return resp.Profile, ""
}

// repoKey is the short name of a repo in a record: its alias, else its directory
// name.
func repoKey(p *protocol.RepoProfile) string {
	if p == nil {
		return ""
	}
	if p.Alias != "" {
		return p.Alias
	}
	return p.Dir
}
