package rbtaddon

// Names the user types or picks. A command that takes an existing alias or bug
// resolves what was typed here: an exact name runs at once; a missing name, one
// that matches nothing or one that matches several opens the core picker, the
// typed text pre-filled (D-04). An optional alias: or bug: prefix decides the
// kind, and is stripped wherever a name is typed (D-15). Removing asks y/N on a
// terminal, whether the name was typed or picked (D-08).

import (
	"fmt"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// The kinds of names a prefix can force (D-15). complete.go builds its prefixes
// from these, so the strings live in one place.
const (
	kindAlias = "alias"
	kindBug   = "bug"
)

// parseKindPrefix strips exactly one leading lower-case "alias:" or "bug:" and
// returns the rest and the kind it forces; without one the kind is "". Only the
// exact lower-case forms count, so "JIRA:1" and "Bug:X" are names, and
// "bug:bug:X" is the bug "bug:X" (an old record from before new IDs refused the
// prefixes; Pitfall 12).
func parseKindPrefix(s string) (rest, kind string) {
	for _, k := range []string{kindAlias, kindBug} {
		if r, ok := strings.CutPrefix(s, k+":"); ok {
			return r, k
		}
	}
	return s, ""
}

// kindNoun is how a kind is named in a sentence.
func kindNoun(kind string) string {
	if kind == kindAlias {
		return "an alias"
	}
	return "a bug ID"
}

// nameArg reads a typed name of an existing record: a whole search result line is
// reduced to its first field (aliasArg), then kindArg strips the kind prefix.
// kind is the forced kind, "" for a plain name. A prefix of a kind outside
// accept is an error naming both, e.g. "bug show takes a bug ID, but alias:x
// names an alias"; the caller reports it as a usage error (exit 2).
func (a *App) nameArg(verb, arg string, accept ...string) (name, kind string, err error) {
	return a.kindArg(verb, aliasArg(arg), accept...)
}

// kindArg is nameArg without the search-line reduction, for a value that is
// validated whole afterwards (a new alias, a --bug value): a tab in it must still
// be refused, never cut off.
func (a *App) kindArg(verb, s string, accept ...string) (name, kind string, err error) {
	name, kind = parseKindPrefix(s)
	if kind == "" {
		return name, "", nil
	}
	for _, k := range accept {
		if k == kind {
			return name, kind, nil
		}
	}
	takes := make([]string, len(accept))
	for i, k := range accept {
		takes[i] = kindNoun(k)
	}
	return "", "", fmt.Errorf("%s takes %s, but %s names %s", verb, strings.Join(takes, " or "), matcher.Sanitize(s), kindNoun(kind))
}

// candidate is one name a picker can return: ID is the picker item's id (r:<alias>,
// b:<ID>), Key the name itself, Kind its kind and Row the picker row.
type candidate struct {
	ID, Key, Kind string
	Row           protocol.PickItem
}

// pickSpec is what resolveName asks about. Verb names the command in messages
// (`alias rm`), Title is the picker's title line, Noun what a missed name is not
// (`no <Noun> <typed>`). A flat picker sends Header and the candidates' rows; a
// sectioned one sends Sections (whose rows are the candidates' rows) instead.
// Cands are every candidate, and the only answers accepted. Empty is the hint
// printed, with exit 1, when there is nothing to pick from.
type pickSpec struct {
	Verb, Title, Noun string
	Header            []string
	Sections          []protocol.PickSection
	Cands             []candidate
	Empty             string
}

// resolveName finds the candidate typed names (D-04): typed is the name already
// read by nameArg, "" when none was given. exact looks a name up; a hit is
// returned at once (picked false). Otherwise the core picker opens over every
// candidate with typed as its query, and its answer is looked up in the
// candidates by id; any other answer is refused with exit 1 (T-04.4-14). code is
// the exit code when ok is false: 130 cancelled, 75 no terminal (the core has
// listed the candidates), 1 for nothing to pick from or any other failure.
func (a *App) resolveName(sp pickSpec, typed string, exact func(string) (candidate, bool)) (c candidate, picked bool, code int, ok bool) {
	name := a.name(a.cmdID())
	if typed != "" {
		if c, found := exact(typed); found {
			return c, false, 0, true
		}
		if sp.Noun != "" {
			fmt.Fprintf(a.Stderr, "no %s %s\n", sp.Noun, matcher.Sanitize(typed))
		}
	}
	if len(sp.Cands) == 0 {
		fmt.Fprintf(a.Stderr, "%s %s: %s\n", name, sp.Verb, sp.Empty)
		return candidate{}, false, 1, false
	}
	byID := make(map[string]candidate, len(sp.Cands))
	for _, c := range sp.Cands {
		if _, dup := byID[c.ID]; !dup {
			byID[c.ID] = c
		}
	}
	req := protocol.PickRequest{Title: sp.Title, Prompt: "> ", Query: typed}
	total := 0
	if len(sp.Sections) > 0 {
		req.Sections, total = capSections(sp.Sections, protocol.PickMaxItems)
	} else {
		seen := map[string]bool{}
		for _, c := range sp.Cands {
			if !seen[c.Row.ID] {
				seen[c.Row.ID] = true
				req.Items = append(req.Items, c.Row)
			}
		}
		total = len(req.Items)
		if total > protocol.PickMaxItems {
			req.Items = req.Items[:protocol.PickMaxItems]
		}
		req.Header = sp.Header
	}
	if total > protocol.PickMaxItems {
		fmt.Fprintf(a.Stderr, "%s %s: showing the first %d of %d\n", name, sp.Verb, protocol.PickMaxItems, total)
	}
	id, code, ok := a.pickIn(sp.Verb, req)
	if !ok {
		return candidate{}, false, code, false
	}
	if c, found := byID[id]; found {
		return c, true, 0, true
	}
	fmt.Fprintf(a.Stderr, "%s %s: the picker returned an unknown choice\n", name, sp.Verb)
	return candidate{}, false, 1, false
}

// confirmRemove asks prompt (`remove ... [y/N]`) before a removal (D-08). On a
// terminal only y or yes proceeds; any other answer, or an error asking, is a no
// (never a yes) and prints `nothing removed`, exit 0. Without a terminal a typed
// name proceeds without asking, as before, so scripts keep working; a picked one
// never does (exit 75).
func (a *App) confirmRemove(prompt string, picked bool) (proceed bool, code int) {
	tty, err := openTTY()
	if err != nil {
		if picked {
			return false, protocol.PickExitNoTTY
		}
		return true, 0
	}
	tty.Close()
	if yes, err := confirmTTY(matcher.Sanitize(prompt)); err != nil || !yes {
		fmt.Fprintln(a.Stderr, "nothing removed")
		return false, 0
	}
	return true, 0
}
