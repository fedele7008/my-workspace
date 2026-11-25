package rbtaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is the receiving side of the repo.renamed event (D-17). The repo
// add-on tells the core when a repo's effective name (its alias, else its
// directory name) changes; the core calls every enabled add-on whose manifest lists
// the event. A link names a repo by that same name, so the exact links of the old
// name follow the repo to the new one.
//
// The event is a hint, delivered at most once: rbt.yaml and the repo list are the
// truth. A missed event leaves a link naming a repo that is not registered, which
// `my-workspace doctor` lists as dangling and the user can fix with `review link`,
// so nothing here has to be reliable for the links to stay correct.

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Events = append(m.Events, protocol.EventRepoRenamed)
		h.Event = Event
	})
}

// linkOutcome is which profile a repo's links give it: an exact link, one pattern,
// or two or more patterns (which the wrapper refuses).
type linkOutcome struct {
	profile   string // "" when no link applies
	via       string // the key of the link that applies
	exact     bool
	ambiguous []Link // the patterns, when two or more match
}

// outcomeOf reads the links the way profile selection does (exact beats a single
// pattern; two patterns are ambiguous).
func outcomeOf(links []Link, key string) linkOutcome {
	exact, globs := matchLinks(links, key)
	switch {
	case exact != nil:
		return linkOutcome{profile: exact.Profile, via: exact.Repo, exact: true}
	case len(globs) == 1:
		return linkOutcome{profile: globs[0].Profile, via: globs[0].Repo}
	case len(globs) > 1:
		return linkOutcome{ambiguous: globs}
	}
	return linkOutcome{}
}

// linkKeys lists the keys of links, in order.
func linkKeys(links []Link) []string {
	out := make([]string, len(links))
	for i, l := range links {
		out[i] = matcher.Sanitize(l.Repo)
	}
	return out
}

// Event is the add-on's `__event` handler. repo.renamed rewrites the exact links of
// the old name (RenameLinkKey) and returns one line saying so; a pattern link is
// never rewritten, and when the rename changes which profile applies through a
// pattern the lines say that instead. A delivery whose rename is already done says
// nothing and writes nothing. Bad data, an unknown event and an rbt.yaml that
// cannot be read are errors (the core prints them as `handler failed`).
func Event(ctx addonsdk.Context, event string, data json.RawMessage) ([]string, error) {
	if event != protocol.EventRepoRenamed {
		return nil, fmt.Errorf("unknown event %q", matcher.Sanitize(event))
	}
	var rn protocol.RepoRenamed
	if err := json.Unmarshal(data, &rn); err != nil {
		return nil, errors.New("the repo.renamed data is not {\"old\":...,\"new\":...}")
	}
	for _, k := range []string{rn.Old, rn.New} {
		if isGlob(k) {
			return nil, refuse("repo.renamed: %q is a pattern, not a repo name", matcher.Sanitize(k))
		}
		if err := validLinkKey(k); err != nil {
			return nil, fmt.Errorf("repo.renamed: %w", err)
		}
	}
	if ctx.AddonConfig == "" {
		return nil, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	if rn.Old == rn.New {
		return nil, nil
	}

	store := &ProfileStore{Path: ctx.AddonConfig}
	file, _, err := store.Load()
	if err != nil {
		return nil, err
	}

	var out []string
	if exact, _ := matchLinks(file.Links, rn.Old); exact != nil {
		// Only a link whose key is the old name byte for byte; patterns stay.
		if _, err := store.RenameLinkKey(rn.Old, rn.New); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("renamed rbt profile link %s -> %s", rn.Old, rn.New))
	} else if w := patternWarning(ctx, file, rn); w != "" {
		out = append(out, w)
	}

	// A declined link offer is keyed by the repo's name; under either name it no
	// longer describes this repo. It is a convenience, so a state file that cannot be
	// written is a warning and never costs the rename.
	if err := ForgetDeclines(ctx.StateDir, []string{rn.Old, rn.New}); err != nil {
		msg := err.Error()
		if !strings.HasPrefix(msg, "state.json") {
			msg = "state.json: " + msg
		}
		out = append(out, matcher.Sanitize(msg))
	}
	return out, nil
}

// patternWarning says what the rename does to the profile the repo gets through
// patterns, "" when nothing the user would notice changes. The repo had no exact
// link under its old name; an exact link already under the new name means the
// rename was applied before (or the repo has its own link), and says nothing.
func patternWarning(ctx addonsdk.Context, file File, rn protocol.RepoRenamed) string {
	before, after := outcomeOf(file.Links, rn.Old), outcomeOf(file.Links, rn.New)
	newName := matcher.Sanitize(rn.New)
	switch {
	case after.exact:
		return ""
	case len(after.ambiguous) > 0:
		if slices.Equal(linkKeys(before.ambiguous), linkKeys(after.ambiguous)) {
			return ""
		}
		n := "two"
		if len(after.ambiguous) > 2 {
			n = strconv.Itoa(len(after.ambiguous))
		}
		return fmt.Sprintf("%s now matches %s rbt profile links: %s; add an exact link (%s link %s <profile>)",
			newName, n, strings.Join(linkKeys(after.ambiguous), ", "), ctx.CommandName("review"), newName)
	case before.profile == "" && after.profile == "":
		return ""
	case before.profile == "":
		return fmt.Sprintf("%s now matches %s (rbt profile %s)", newName, matcher.Sanitize(after.via), matcher.Sanitize(after.profile))
	case after.profile == before.profile:
		return ""
	}
	uses := "the default profile"
	switch {
	case after.profile != "":
		uses = matcher.Sanitize(after.profile)
	case file.Default == "":
		uses = "no profile"
	}
	return fmt.Sprintf("%s no longer matches %s; it now uses %s", newName, matcher.Sanitize(before.via), uses)
}
