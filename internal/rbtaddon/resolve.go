package rbtaddon

import (
	"errors"
	"fmt"
	"strings"

	"my-workspace/internal/matcher"
)

// envProfile is the one-call override for scripts (D-07): MW_RBT_PROFILE=NAME
// does what --profile NAME does for the call.
const envProfile = "MW_RBT_PROFILE"

// envTerminal is the per-terminal switch (D-05): `review profile use NAME` exports
// it in the live shell, so it lasts as long as that terminal and no other terminal
// sees it. It is a second variable because one variable cannot hold the two
// precedence levels the one-call override and the switch are.
const envTerminal = "MW_RBT_PROFILE_TERMINAL"

// The reasons a profile applies (or none does); they are the words in the
// "→ rbt profile work (default)" line.
const (
	whyFlag      = "--profile"
	whyEnv       = envProfile
	whyTerminal  = "this terminal"
	whyLinked    = "linked to " // + the repo's name, and " by <glob>" for a pattern link
	whyDefault   = "default"
	whyNoProfile = "--no-profile"
)

// Selection is the answer to "which profile does this call use": the profile,
// nil for none, and why.
type Selection struct {
	Profile *Profile
	Why     string
}

// profileStore is rbt.yaml of this add-on.
func (a *App) profileStore() *ProfileStore { return &ProfileStore{Path: a.Ctx.AddonConfig} }

// selectProfile picks the profile for one call, highest first: --no-profile (none),
// the one-call override (--profile NAME, -P NAME, else MW_RBT_PROFILE), this
// terminal's switch, the link of the repo the call is made in, the default
// profile, none (D-11).
//
// A name chosen at the override or the terminal level that does not exist is an
// error and never falls back to the default (Pitfall 8, T-04-21): the call could
// otherwise reach another server than the one the user asked for, and a switch
// that went stale because its profile was removed would do so silently. A default that names a missing profile is only a warning and
// counts as none. A rbt.yaml that cannot be read stops a call that asked for a
// profile by name; one that only wanted the default runs without a profile, with a
// warning, because rbt itself is low-stakes and must stay usable.
func (a *App) selectProfile(o ownFlags) (Selection, error) {
	if o.NoProfile {
		return Selection{Why: whyNoProfile}, nil
	}
	name, why := o.Profile, whyFlag
	if name == "" {
		name, why = a.Getenv(envProfile), whyEnv
	}
	if name == "" {
		name, why = a.Getenv(envTerminal), whyTerminal
	}
	file, warns, err := a.profileStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s: %s\n", a.name("rbt"), matcher.Sanitize(w))
	}
	if err != nil {
		if name != "" {
			return Selection{}, fmt.Errorf("cannot read the rbt profiles to find %s: %w", matcher.Sanitize(name), err)
		}
		fmt.Fprintf(a.Stderr, "%s: %s; running rbt without a profile\n", a.name("rbt"), matcher.Sanitize(err.Error()))
		return Selection{}, nil
	}
	if name != "" {
		p, ok := file.find(name)
		if !ok {
			if why == whyTerminal {
				return Selection{}, &missingProfile{fmt.Sprintf("this terminal's rbt profile %s no longer exists; run %s profile use --auto or %s profile use <other>",
					matcher.Sanitize(name), a.name("review"), a.name("review"))}
			}
			return Selection{}, &missingProfile{fmt.Sprintf("rbt profile %s does not exist (from %s); see %s profile ls",
				matcher.Sanitize(name), why, a.name("review"))}
		}
		return Selection{Profile: &p, Why: why}, nil
	}
	if len(file.Links) > 0 {
		sel, found, err := a.selectByLink(file)
		if err != nil || found {
			return sel, err
		}
	}
	if file.Default != "" {
		if p, ok := file.find(file.Default); ok {
			return Selection{Profile: &p, Why: whyDefault}, nil
		}
		fmt.Fprintf(a.Stderr, "%s: the default rbt profile %s does not exist; ignoring it (see %s profile ls)\n",
			a.name("rbt"), matcher.Sanitize(file.Default), a.name("review"))
	}
	return Selection{}, nil
}

// selectByLink is the repo-link level (D-12, D-13, D-14, D-15): the repo the
// working directory is in comes from the core's repo.resolve (never from the repo
// add-on's files), and its name is matched against the links. An exact link wins
// over a pattern; two patterns with no exact link refuse, because choosing between
// them would be a guess that decides which server a post goes to (T-04-26). A
// repo that cannot be determined only skips this level, with one note when there
// was a reason (D-14): rbt itself must stay usable. It is asked only when there
// are links, so a user without any pays nothing for the feature.
func (a *App) selectByLink(file File) (sel Selection, found bool, err error) {
	repo, note := a.currentRepo()
	if repo == nil {
		if note != "" {
			fmt.Fprintf(a.Stderr, "%s: rbt profile links not checked: %s\n", a.name("rbt"), matcher.Sanitize(note))
		}
		return Selection{}, false, nil
	}
	key := repoKey(repo)
	exact, globs := matchLinks(file.Links, key)
	var link Link
	var why string
	switch {
	case exact != nil:
		link, why = *exact, whyLinked+key
	case len(globs) == 1:
		link, why = globs[0], whyLinked+key+" by "+globs[0].Repo
	case len(globs) > 1:
		parts := make([]string, len(globs))
		for i, g := range globs {
			parts[i] = g.Repo + " -> " + g.Profile
		}
		return Selection{}, false, refuse("repo %s matches two rbt profile links: %s; add an exact link (%s link %s <profile>) or pass --profile",
			matcher.Sanitize(key), matcher.Sanitize(strings.Join(parts, ", ")), a.name("review"), matcher.Sanitize(key))
	default:
		return Selection{}, false, nil
	}
	p, ok := file.find(link.Profile)
	if !ok {
		return Selection{}, false, &missingProfile{fmt.Sprintf("rbt profile link %s names profile %s, which does not exist",
			matcher.Sanitize(link.Repo), matcher.Sanitize(link.Profile))}
	}
	return Selection{Profile: &p, Why: why}, true, nil
}

// selectExit is the exit code of a failed selectProfile: 2 for what the user set
// up or asked for (a name that does not exist, links that cannot be told apart), 1
// for anything else.
func selectExit(err error) int {
	var r *refusal
	if errors.Is(err, errNoSuchProfile) || errors.As(err, &r) {
		return 2
	}
	return 1
}
