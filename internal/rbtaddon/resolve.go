package rbtaddon

import (
	"fmt"

	"my-workspace/internal/matcher"
)

// envProfile is the one-call override for scripts (D-07): MW_RBT_PROFILE=NAME
// does what --profile NAME does for the call.
const envProfile = "MW_RBT_PROFILE"

// The reasons a profile applies (or none does); they are the words in the
// "→ rbt profile work (default)" line.
const (
	whyFlag      = "--profile"
	whyEnv       = envProfile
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
// the one-call override (--profile NAME, -P NAME, else MW_RBT_PROFILE), the
// default profile, none (D-11 levels 1, 4 and 5; the terminal switch and the repo
// links join in later plans).
//
// An override that names a profile that does not exist is an error and never falls
// back to the default: the call could otherwise reach another server than the one
// the user asked for. A default that names a missing profile is only a warning and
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
			return Selection{}, &missingProfile{fmt.Sprintf("rbt profile %s does not exist (from %s); see %s profile ls",
				matcher.Sanitize(name), why, a.name("review"))}
		}
		return Selection{Profile: &p, Why: why}, nil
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
