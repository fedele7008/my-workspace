package rbtaddon

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is the links section of rbt.yaml: which review profile applies inside
// which repo (RBT-02). A link's key is the repo's effective name, its alias else its
// directory name (the repo add-on's own addressing), either exactly or as a
// path.Match pattern. The add-on never reads the repo add-on's own files: which repo
// the working directory is in comes from the repo.resolve query (currentRepo), and
// the list of registered repos from repo.list (listRepos).

// maxLinkKey caps a link key; a repo name is a short word.
const maxLinkKey = 64

// Link ties a repo (an alias or a glob) to a profile.
type Link struct{ Repo, Profile string }

// errNoSuchLink is the sentinel of "that key has no link".
var errNoSuchLink = errors.New("no such rbt profile link")

// noLink is errNoSuchLink with its own text.
type noLink struct{ msg string }

func (e *noLink) Error() string        { return e.msg }
func (e *noLink) Is(target error) bool { return target == errNoSuchLink }

// isGlob reports whether key is a pattern rather than one repo's name.
func isGlob(key string) bool { return strings.ContainsAny(key, "*?[") }

// validLinkKey refuses a key that cannot name a repo or a pattern: empty, longer
// than 64 bytes, with a "/", whitespace or a control character, or a pattern
// path.Match cannot read (it reports a bad pattern even against an empty name).
func validLinkKey(key string) error {
	switch {
	case key == "":
		return refuse("a link needs a repo name or a pattern")
	case len(key) > maxLinkKey:
		return refuse("link key %q is longer than %d bytes", matcher.Sanitize(key), maxLinkKey)
	case strings.Contains(key, "/"):
		return refuse("link key %q must not contain /: it names a repo, not a path", matcher.Sanitize(key))
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return refuse("link key %q must not contain whitespace or control characters", matcher.Sanitize(key))
		}
	}
	if _, err := path.Match(key, ""); err != nil {
		return refuse("link key %q is not a valid pattern", matcher.Sanitize(key))
	}
	return nil
}

// matchLinks finds the links for the repo called key: exact is the link whose
// repo is key byte for byte (the first in file order), globs are the pattern links
// that match it, in file order.
func matchLinks(links []Link, key string) (exact *Link, globs []Link) {
	for i, l := range links {
		if l.Repo == key {
			if exact == nil {
				exact = &links[i]
			}
			continue
		}
		if !isGlob(l.Repo) {
			continue
		}
		if ok, err := path.Match(l.Repo, key); err == nil && ok {
			globs = append(globs, l)
		}
	}
	return exact, globs
}

// decodeLink reads one element of the links sequence; the reason is non-empty
// when the element cannot be used (it stays in the file untouched).
func decodeLink(item *yamlio.Node) (Link, string) {
	_, r, ri := yamlio.MapLookup(item, "repo")
	_, pr, pi := yamlio.MapLookup(item, "profile")
	if ri < 0 || pi < 0 {
		return Link{}, "needs repo and profile"
	}
	repo, ok1 := scalarOf(r)
	prof, ok2 := scalarOf(pr)
	if !ok1 || !ok2 {
		return Link{}, "not plain values"
	}
	return Link{Repo: repo, Profile: prof}, ""
}

// linksSeq is the links sequence of the root mapping, nil when there is none (or
// it is not a list; readLinks has warned about that).
func linksSeq(root *yamlio.Node) *yamlio.Node {
	if _, v, idx := yamlio.MapLookup(root, "links"); idx >= 0 && v.Kind == yamlio.SequenceNode {
		return v
	}
	return nil
}

// ensureLinksSeq returns the links sequence in block style, creating it (or
// replacing an empty `links:`) when it is missing. A links value that is not a list
// is an error: the file is the user's and is not rewritten around it.
func ensureLinksSeq(root *yamlio.Node) (*yamlio.Node, error) {
	_, v, idx := yamlio.MapLookup(root, "links")
	switch {
	case idx < 0:
		seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
		root.Content = append(root.Content, yamlio.NewScalar("links"), seq)
		return seq, nil
	case v.Kind == yamlio.SequenceNode:
		v.Style &^= yamlio.FlowStyle
		return v, nil
	case v.Kind == yamlio.ScalarNode && v.Tag == "!!null":
		*v = yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
		return v, nil
	}
	return nil, lineErr(v, "links must be a list; fix it by hand before linking")
}

// linkItems are the usable elements of seq whose repo is key, as indexes.
func linkItems(seq *yamlio.Node, key string) []int {
	var out []int
	if seq == nil {
		return nil
	}
	for i, item := range seq.Content {
		if l, why := decodeLink(item); why == "" && l.Repo == key {
			out = append(out, i)
		}
	}
	return out
}

// AddLink links key to profile and returns the profile the key was linked to
// before ("" for a new link). An existing link with the same key is rewritten in
// place. The profile must exist; the check and the write happen under one lock.
func (s *ProfileStore) AddLink(key, profile string) (previous string, err error) {
	if err := validLinkKey(key); err != nil {
		return "", err
	}
	err = s.mutate(func(m *model) (bool, error) {
		if m.find(profile) < 0 {
			return false, &missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(profile))}
		}
		if seq := linksSeq(m.root); seq != nil {
			if at := linkItems(seq, key); len(at) > 0 {
				first, _ := decodeLink(seq.Content[at[0]])
				previous = first.Profile
				changed := false
				for _, i := range at {
					changed = yamlio.MapSetScalar(seq.Content[i], "profile", profile) || changed
				}
				return changed, nil
			}
		}
		seq, err := ensureLinksSeq(m.root)
		if err != nil {
			return false, err
		}
		yamlio.SeqAppend(seq, yamlio.NewMapping("repo", key, "profile", profile))
		return true, nil
	})
	return previous, err
}

// RemoveLink removes the link whose key is exactly key (every copy of it, if a
// hand edit left two). A key with no link is errNoSuchLink.
func (s *ProfileStore) RemoveLink(key string) error {
	return s.edit(func(root *yamlio.Node) (bool, error) {
		seq := linksSeq(root)
		at := linkItems(seq, key)
		if len(at) == 0 {
			return false, &noLink{fmt.Sprintf("no rbt profile link for %s", matcher.Sanitize(key))}
		}
		for i := len(at) - 1; i >= 0; i-- {
			yamlio.SeqRemove(seq, at[i])
		}
		return true, nil
	})
}

// RenameLinkKey rewrites the exact links of the repo called from to name the repo
// to, and returns how many it rewrote. Pattern links are left alone: a rename
// does not change what a pattern means.
func (s *ProfileStore) RenameLinkKey(from, to string) (int, error) {
	if from == to || isGlob(from) {
		return 0, nil
	}
	if err := validLinkKey(to); err != nil {
		return 0, err
	}
	n := 0
	err := s.edit(func(root *yamlio.Node) (bool, error) {
		seq := linksSeq(root)
		for _, i := range linkItems(seq, from) {
			if yamlio.MapSetScalar(seq.Content[i], "repo", to) {
				n++
			}
		}
		return n > 0, nil
	})
	return n, err
}

// RemoveWithLinks deletes the profile called name, every link that names it and
// the default when it is the default, in one locked edit, and returns the links
// it removed in file order. A profile that does not exist is errNoSuchProfile and
// nothing changes.
func (s *ProfileStore) RemoveWithLinks(name string) (removed []Link, wasDefault bool, err error) {
	err = s.mutate(func(m *model) (bool, error) {
		i := m.find(name)
		if i < 0 {
			return false, &missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(name))}
		}
		yamlio.SeqRemove(m.seq, i)
		if seq := linksSeq(m.root); seq != nil {
			for j := len(seq.Content) - 1; j >= 0; j-- {
				if l, why := decodeLink(seq.Content[j]); why == "" && l.Profile == name {
					removed = append([]Link{l}, removed...)
					yamlio.SeqRemove(seq, j)
				}
			}
		}
		if m.file.Default == name {
			// Blanked, not removed: the key stays, with its comment (D-31).
			wasDefault = setDefaultNode(m.root, "")
		}
		return true, nil
	})
	return removed, wasDefault, err
}

// LinksOf lists the links that name profile, in file order.
func (s *ProfileStore) LinksOf(profile string) ([]Link, error) {
	file, _, err := s.Load()
	if err != nil {
		return nil, err
	}
	var out []Link
	for _, l := range file.Links {
		if l.Profile == profile {
			out = append(out, l)
		}
	}
	return out, nil
}

// listRepos asks the core for every registered repo (the repo.list capability) in
// the repo add-on's own order. truncated is true when the answer was cut short, so a caller
// must not conclude that a repo is missing from it. An error says why there is no
// list; addonsdk.ErrQueryUnavailable means the repo add-on is not there to ask.
func (a *App) listRepos() (repos []protocol.RepoListEntry, truncated bool, err error) {
	if a.Ctx.Core == "" {
		return nil, false, addonsdk.ErrQueryUnavailable
	}
	var resp protocol.RepoListResponse
	if err := a.Ctx.Query(protocol.CapRepoList, protocol.RepoListRequest{}, &resp); err != nil {
		return nil, false, err
	}
	return resp.Profiles, resp.Truncated, nil
}

// entryKey is the effective name of a listed repo: its alias, else its directory.
func entryKey(e protocol.RepoListEntry) string {
	if e.Alias != "" {
		return e.Alias
	}
	return e.Dir
}
