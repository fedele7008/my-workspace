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
// is split, each ID is checked by newBugID, and the valid ones are de-duplicated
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
		if newBugID(id) != nil {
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
// repeatable --bug flag. Record is the record auto-fill. Branch is the automatic
// hit of the profile's own patterns in the branch name (BranchName is that
// branch). Checked are the detected IDs sent besides it: the ones the user ticked
// in the pre-post checklist, and further automatic branch hits (D-24).
type bugSources struct {
	Own         []string
	Record      []string
	RecordAlias string
	Branch      string
	BranchName  string
	Checked     []string
}

// userBugValues returns every bugs_closed value rbt would read in rest (a post's
// words), in order, and the indices of the option and value tokens that carry them.
// It reads the line as rbt does: only up to the first free argument, in any spelling
// rbt 0.6 accepts. An option with no value after it is left alone, so rbt still
// refuses the line the way it does without the wrapper.
func userBugValues(rest []string) (values []string, drop []int) {
	p := parserFor("post")
	pending := -1 // index of a --bugs-closed option still waiting for its value
	for _, t := range scan("post", rest) {
		if t.Dest != "bugs_closed" {
			continue
		}
		switch t.Kind {
		case tokOption:
			pending = -1
			if c := p.classify(rest[t.Index]); c.explicit != nil {
				values = append(values, *c.explicit)
				drop = append(drop, t.Index)
			} else {
				pending = t.Index
			}
		case tokValue:
			values = append(values, rest[t.Index])
			if pending >= 0 {
				drop = append(drop, pending)
			}
			drop = append(drop, t.Index)
			pending = -1
		}
	}
	return values, drop
}

// planBugs merges every source of bug IDs into the one --bugs-closed token rbt
// gets (D-09). With no wrapper source (Own, Record, Branch and Checked all empty)
// and at most one --bugs-closed value typed by the user, the line comes back
// untouched and there is no Injection, so a call that never asks for the wrapper's
// help stays byte-identical (D-03, D-16). Two or more typed --bugs-closed values
// (any spelling) count as a source of their own: rbt would keep only the last and
// silently lose the others, so they are merged exactly as next to --bug. Otherwise
// the user's own bug tokens are removed from the line, because rbt keeps only the
// last one, and their values join the others: record IDs first, then the user's
// --bugs-closed values, then --bug, then the branch ID, then the checked detected
// IDs. Every other word keeps its order and content (T-04.3-05). rest is never
// changed.
func planBugs(rest []string, src bugSources) (out []string, inj *Injection) {
	values, drop := userBugValues(rest)
	if len(src.Own) == 0 && len(src.Record) == 0 && src.Branch == "" && len(src.Checked) == 0 && len(values) < 2 {
		return rest, nil
	}
	var user []string
	for _, v := range values {
		user = append(user, splitBugIDs(v)...)
	}
	var branch []string
	if src.Branch != "" {
		branch = []string{src.Branch}
	}
	ids := mergeBugs(src.Record, user, src.Own, branch, src.Checked)
	out = make([]string, 0, len(rest))
	for i, w := range rest {
		if !slices.Contains(drop, i) {
			out = append(out, w)
		}
	}
	var labels []string
	if len(src.Record) > 0 {
		labels = append(labels, "record "+matcher.Sanitize(src.RecordAlias))
	}
	if len(user) > 0 {
		labels = append(labels, "--bugs-closed")
	}
	if len(src.Own) > 0 {
		labels = append(labels, "--bug")
	}
	if src.Branch != "" {
		labels = append(labels, "branch "+matcher.Sanitize(src.BranchName))
	}
	if len(src.Checked) > 0 {
		labels = append(labels, "detected")
	}
	return out, &Injection{Token: bugsClosedToken(ids), Source: strings.Join(labels, " + ")}
}
