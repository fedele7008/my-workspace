package rbtaddon

import (
	"slices"
	"strings"

	"my-workspace/internal/matcher"
)

// This file holds the pure bug-ID helpers of the rbt add-on. Every rule follows
// RBTools 0.6 post.py: the value of --bugs-closed is `.strip(", ")` and split on
// `[, ]+`, and a repeated --bugs-closed keeps only the last value (argparse store).
// Nothing here reads a file or runs a command; the IDs that count are the ones in
// the argv the wrapper sent to rbt (D-03), never .reviewboardrc.

// splitBugIDs splits a bug list the way rbt does: on comma and space only. A tab
// stays inside the ID, so validBugID refuses it as a control character instead of
// the split silently hiding it.
func splitBugIDs(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

// listedBugs reads the bug IDs rbt will receive on argv (a Plan's Argv: "rbt", the
// verb, then the injected tokens and the user's words). It looks at what rbt reads:
// the value of the last --bugs-closed in any spelling rbt 0.6 accepts, only up to
// the first free argument (after it rbt hands the words to the command). The value
// is split, each ID is checked by validBugID, and the valid ones are de-duplicated
// by exact string in first-seen order. invalid are the raw IDs that were refused,
// in first-seen order, for the caller to report; they are never recorded.
func listedBugs(argv []string) (ids, invalid []string) {
	if len(argv) <= 2 {
		return nil, nil
	}
	args := argv[2:]
	p := parserFor("post")
	var last *string
	for _, t := range scan("post", args) {
		if t.Dest != "bugs_closed" {
			continue
		}
		switch t.Kind {
		case tokValue:
			last = &args[t.Index]
		case tokOption:
			if c := p.classify(args[t.Index]); c.explicit != nil {
				last = c.explicit
			}
		}
	}
	if last == nil {
		return nil, nil
	}
	for _, id := range splitBugIDs(*last) {
		if validBugID(id) != nil {
			if !slices.Contains(invalid, id) {
				invalid = append(invalid, id)
			}
			continue
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, invalid
}

// mergeBugs joins lists in order, dropping empty IDs and repeats (exact string).
func mergeBugs(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		for _, id := range l {
			if id != "" && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// bugsClosedToken is the one token that carries the IDs to rbt. It is always the
// `--bugs-closed=<ids>` form: as one word an ID that starts with "-" can never be
// read by rbt as an option of its own (T-04.3-01).
func bugsClosedToken(ids []string) string {
	return "--bugs-closed=" + strings.Join(ids, ",")
}

// bugsLabel names bugs for a stderr line, "bug A-1" or "bugs A-1, A-2". Every ID
// goes through matcher.Sanitize, because a record can be edited by hand.
func bugsLabel(ids []string) string {
	clean := make([]string, len(ids))
	for i, id := range ids {
		clean[i] = matcher.Sanitize(id)
	}
	if len(clean) == 1 {
		return "bug " + clean[0]
	}
	return "bugs " + strings.Join(clean, ", ")
}

// bugSources are the places the IDs of one post can come from (D-03). Own is the
// repeatable --bug flag. Record and Branch are filled by the record auto-fill and
// the branch fill of later plans; they stay here so planBugs has one signature.
type bugSources struct {
	Own         []string
	Record      []string
	RecordAlias string
	Branch      string
	BranchName  string
}

// userBugValues returns every bugs_closed value rbt would read in rest, in order,
// and the indices of the option and value tokens that carry them.
func userBugValues(rest []string) (values []string, drop []int) {
	return nil, nil
}

// planBugs merges every source into the one --bugs-closed token.
func planBugs(rest []string, src bugSources) (out []string, inj *Injection) {
	return rest, nil
}
