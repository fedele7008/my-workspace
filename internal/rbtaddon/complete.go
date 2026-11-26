package rbtaddon

import (
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is Tab for the rbt and review commands (SHELL-09, 03.2 D-05): rbt 0.6's
// verbs and each verb's options come from the generated table (rbtVerbs,
// verbOptions), the wrapper's verbs and flags from the verb registry, and the values
// a word can be (profiles, aliases, bug ids, repo keys, link keys) from the add-on's
// own files and the core's repo.list. Nothing here asks the network, and nothing is
// printed: whatever this writes lands in the user's prompt, so any problem reads as
// no candidates.

func init() {
	registerHook(func(_ *protocol.Manifest, h *addonsdk.Handlers) { h.Complete = Complete })
}

// Complete answers the core's `__complete <cmd-id> -- words...` for the ids rbt and
// review. words are the words after the command, the last being the word under the
// cursor ("" for a new word). Candidates are prefix-filtered, sorted by value,
// de-duplicated and safe to relay (T-04-35); an error is never returned.
func Complete(ctx addonsdk.Context, cmdID string, words []string) (ans protocol.CompleteAnswer, err error) {
	ans = protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if (cmdID != "rbt" && cmdID != "review") || len(words) == 0 {
		return ans, nil
	}
	defer func() {
		// A bug in a completer must never print into the user's prompt.
		if recover() != nil {
			ans, err = protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}, nil
		}
	}()
	ctx.CommandID = cmdID
	a := &App{Ctx: ctx, Stdout: io.Discard, Stderr: io.Discard, Home: os.Getenv("HOME"), StateDir: ctx.StateDir, Getenv: os.Getenv}
	if cmdID == "rbt" {
		return tidy(a.completeRbt(words)), nil
	}
	return tidy(a.completeReview(words)), nil
}

// tidy keeps the candidates the core would accept: a value that is not empty, has
// no control character and fits the field limit; descriptions are sanitised and
// cut. The answer is sorted by value without repeats and cut at the core's limit.
func tidy(ans protocol.CompleteAnswer) protocol.CompleteAnswer {
	out := protocol.CompleteAnswer{NoSpace: ans.NoSpace, Candidates: []protocol.CompleteCandidate{}}
	seen := map[string]bool{}
	for _, c := range ans.Candidates {
		if c.Value == "" || seen[c.Value] || matcher.Sanitize(c.Value) != c.Value || utf8.RuneCountInString(c.Value) > protocol.CompleteMaxField {
			continue
		}
		seen[c.Value] = true
		c.Description = matcher.Sanitize(c.Description)
		if utf8.RuneCountInString(c.Description) > protocol.CompleteMaxField {
			c.Description = string([]rune(c.Description)[:protocol.CompleteMaxField])
		}
		out.Candidates = append(out.Candidates, c)
	}
	sort.SliceStable(out.Candidates, func(i, j int) bool { return out.Candidates[i].Value < out.Candidates[j].Value })
	if len(out.Candidates) > protocol.CompleteMaxCandidates {
		out.Candidates = out.Candidates[:protocol.CompleteMaxCandidates]
	}
	return out
}

// cand is one candidate.
func cand(value, desc string) protocol.CompleteCandidate {
	return protocol.CompleteCandidate{Value: value, Description: desc}
}

// withPrefix keeps the candidates whose value starts with prefix.
func withPrefix(cs []protocol.CompleteCandidate, prefix string) []protocol.CompleteCandidate {
	var out []protocol.CompleteCandidate
	for _, c := range cs {
		if strings.HasPrefix(c.Value, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func answer(cs []protocol.CompleteCandidate) protocol.CompleteAnswer {
	return protocol.CompleteAnswer{Candidates: cs}
}

// ownFlagCandidates are the wrapper's own flags that stand before the verb as well
// as after it (D-04).
func ownFlagCandidates() []protocol.CompleteCandidate {
	return []protocol.CompleteCandidate{
		cand("--profile", "use this rbt profile for this call"),
		cand("-P", "use this rbt profile for this call"),
		cand("--no-profile", "add no profile options to this call"),
		cand("--dry-run", "show the rbt command line and run nothing"),
	}
}

// bugFlagCandidates are the bug flags: they work only after the verb post and for
// update, so they are offered nowhere else (D-17, D-09).
func bugFlagCandidates() []protocol.CompleteCandidate {
	return []protocol.CompleteCandidate{
		cand("--bug", "file the post under this bug (repeat or use commas)"),
		cand("--no-bugs", "no bug IDs from the saved record or the branch"),
	}
}

// isProfileFlag reports whether w is the flag whose next word is a profile name.
func isProfileFlag(w string) bool { return w == "--profile" || w == "-P" }

// completeRbt completes the wrapper's words: own flags may stand before the verb,
// then comes an rbt verb or a wrapper verb.
func (a *App) completeRbt(words []string) protocol.CompleteAnswer {
	head, cur := words[:len(words)-1], words[len(words)-1]
	i := 0
scan:
	for i < len(head) {
		w := head[i]
		switch {
		case w == "--dry-run" || w == "--no-profile":
			i++
		case isProfileFlag(w):
			if i+1 >= len(head) {
				return answer(a.profileNames(cur))
			}
			i += 2
		case strings.HasPrefix(w, "--profile=") || (strings.HasPrefix(w, "-P") && len(w) > 2):
			i++
		default:
			break scan
		}
	}
	if i == len(head) {
		if strings.HasPrefix(cur, "-") {
			return answer(withPrefix(ownFlagCandidates(), cur))
		}
		cs := withPrefix(subcommandCandidates(), cur)
		for _, v := range rbtVerbs {
			if strings.HasPrefix(v, cur) {
				cs = append(cs, cand(v, "rbt command"))
			}
		}
		return answer(cs)
	}
	verb, after := head[i], append(slices.Clone(head[i+1:]), cur)
	if sc, ok := findSubcommand(verb); ok {
		return a.completeVerb(sc, after)
	}
	if isRbtVerb(verb) {
		return a.completeRbtVerb(verb, after, nil)
	}
	return answer(nil)
}

// completeRbtVerb completes the words after an rbt verb: the verb's 0.6 options
// (long and short spellings) and the wrapper's own flags for a word that starts
// with "-", the profile names after --profile. skip lists the option dests that
// are not offered. A free argument (a revision, a file) completes nothing.
func (a *App) completeRbtVerb(verb string, words []string, skip []string) protocol.CompleteAnswer {
	cur := words[len(words)-1]
	if len(words) >= 2 && isProfileFlag(words[len(words)-2]) {
		return answer(a.profileNames(cur))
	}
	if verb == "post" && len(words) >= 2 && words[len(words)-2] == "--bug" {
		return answer(a.plainBugIDs(cur))
	}
	if !strings.HasPrefix(cur, "-") || strings.Contains(cur, "=") {
		return answer(nil)
	}
	cs := withPrefix(ownFlagCandidates(), cur)
	if verb == "post" {
		cs = append(cs, withPrefix(bugFlagCandidates(), cur)...)
	}
	for _, o := range verbOptions[verb] {
		if slices.Contains(skip, o.Dest) {
			continue
		}
		for _, s := range slices.Concat(o.Longs, o.Shorts) {
			if strings.HasPrefix(s, cur) {
				cs = append(cs, cand(s, "rbt "+verb+" option"))
			}
		}
	}
	return answer(cs)
}

// completeReview completes the verbs command: the verb, then that verb's words.
func (a *App) completeReview(words []string) protocol.CompleteAnswer {
	cur := words[len(words)-1]
	if len(words) == 1 {
		if strings.HasPrefix(cur, "-") {
			return answer(withPrefix([]protocol.CompleteCandidate{
				cand("-h", "show the verbs"), cand("--help", "show the verbs"),
			}, cur))
		}
		return answer(withPrefix(subcommandCandidates(), cur))
	}
	if sc, ok := findSubcommand(words[0]); ok {
		return a.completeVerb(sc, words[1:])
	}
	return answer(nil)
}

// subcommandCandidates are the wrapper's verbs (every name), each described by its
// summary.
func subcommandCandidates() []protocol.CompleteCandidate {
	var cs []protocol.CompleteCandidate
	for _, sc := range subcommands {
		for _, n := range sc.names {
			cs = append(cs, cand(n, sc.summaryText()))
		}
	}
	return cs
}

// completeVerb completes the words after one wrapper verb, the same under review
// and under the rbt wrapper.
func (a *App) completeVerb(sc subcommand, words []string) protocol.CompleteAnswer {
	switch sc.names[0] {
	case "update":
		return a.completeUpdate(words)
	case "profile", "alias", "bug":
		return a.completeGroup(sc.names[0], words)
	case "link":
		return addonsdk.CompleteArgs(addonsdk.ArgSpec{
			Spec: linkSpec(),
			Positional: func(index int, prefix string) []protocol.CompleteCandidate {
				switch index {
				case 0:
					ls := withPrefix([]protocol.CompleteCandidate{cand("ls", "list the links")}, prefix)
					return slices.Concat(ls, a.repoKeys(prefix), a.profileNames(prefix))
				case 1:
					if firstArg(words) == "ls" { // link ls takes nothing more (D-10)
						return nil
					}
					return a.profileNames(prefix)
				}
				return nil
			},
		}, words)
	case "unlink":
		return addonsdk.CompleteArgs(addonsdk.ArgSpec{
			Spec: unlinkSpec(),
			Positional: func(index int, prefix string) []protocol.CompleteCandidate {
				if index == 0 {
					return a.linkKeys(prefix)
				}
				return nil
			},
		}, words)
	case "search":
		return addonsdk.CompleteArgs(addonsdk.ArgSpec{Spec: searchSpec(&searchOptions{})}, words)
	}
	return answer(nil)
}

// completeUpdate completes `update <alias or bug> [own flags] [rbt post options]`:
// own flags (the bug pair too) may stand before the target, the target comes first,
// and after it the words are rbt post's options (update sets -r itself, so -r and
// -u are not offered). The target is an alias or a bug id.
func (a *App) completeUpdate(words []string) protocol.CompleteAnswer {
	head, cur := words[:len(words)-1], words[len(words)-1]
	i := 0
	var value func(string) []protocol.CompleteCandidate // set when the last word is a flag's value
	for i < len(head) {
		switch w := head[i]; {
		case w == "--dry-run" || w == "--no-profile" || w == "--no-bugs":
			i++
		case isProfileFlag(w):
			i += 2
			value = a.profileNames
		case w == "--bug":
			i += 2
			value = a.plainBugIDs
		case strings.HasPrefix(w, "--profile=") || (strings.HasPrefix(w, "-P") && len(w) > 2) || strings.HasPrefix(w, "--bug="):
			i++
		default:
			return a.completeRbtVerb("post", words, []string{"rid", "update"})
		}
	}
	if i > len(head) { // the last word is the value of --profile or --bug
		return answer(value(cur))
	}
	if strings.HasPrefix(cur, "-") {
		return answer(withPrefix(slices.Concat(ownFlagCandidates(), bugFlagCandidates()), cur))
	}
	return answer(dedupe(slices.Concat(a.aliasNames(cur), a.bugIDs(cur))))
}

// firstArg is the first word before the cursor that is not a flag, "" when none.
func firstArg(words []string) string {
	for _, w := range words[:len(words)-1] {
		if !strings.HasPrefix(w, "-") {
			return w
		}
	}
	return ""
}

// dedupe keeps the first candidate of each value, so an alias that is also a bug id
// is offered once, as the alias.
func dedupe(cs []protocol.CompleteCandidate) []protocol.CompleteCandidate {
	seen := map[string]bool{}
	var out []protocol.CompleteCandidate
	for _, c := range cs {
		if !seen[c.Value] {
			seen[c.Value] = true
			out = append(out, c)
		}
	}
	return out
}

// groupSubs are the sub-verbs of each verb group with a one-line description.
var groupSubs = map[string][][2]string{
	"profile": {{"add", "create a profile"}, {"ls", "list the profiles"}, {"use", "switch this terminal to a profile"}, {"edit", "change a profile"}, {"rm", "remove a profile"}},
	"alias":   {{"add", "name a review request"}, {"ls", "list the aliases"}, {"edit", "rename an alias or change its bugs"}, {"rm", "forget an alias"}},
	"bug":     {{"add", "record a bug"}, {"ls", "list the bugs"}, {"show", "list the requests filed under a bug"}, {"edit", "change a bug's title or note"}, {"rm", "remove a bug"}},
}

// noFlags is the spec of a sub-verb that has no flags of its own.
func noFlags(name string) addonsdk.CommandSpec {
	return addonsdk.CommandSpec{Sub: name, Flags: pflag.NewFlagSet(name, pflag.ContinueOnError)}
}

// completeGroup completes `profile`, `alias` and `bug`: the sub-verb, then the
// sub-verb's flags and the values of its words.
func (a *App) completeGroup(group string, words []string) protocol.CompleteAnswer {
	cur := words[len(words)-1]
	if len(words) == 1 {
		if strings.HasPrefix(cur, "-") {
			return answer(withPrefix([]protocol.CompleteCandidate{
				cand("-h", "show the sub-verbs"), cand("--help", "show the sub-verbs"),
			}, cur))
		}
		var cs []protocol.CompleteCandidate
		for _, s := range groupSubs[group] {
			cs = append(cs, cand(s[0], s[1]))
		}
		return answer(withPrefix(cs, cur))
	}
	sub := words[0]
	spec := noFlags(group + " " + sub)
	var positional func(int, string) []protocol.CompleteCandidate
	flagValues := map[string]addonsdk.ValueFunc{}
	first := func(fn func(string) []protocol.CompleteCandidate) func(int, string) []protocol.CompleteCandidate {
		return func(index int, prefix string) []protocol.CompleteCandidate {
			if index == 0 {
				return fn(prefix)
			}
			return nil
		}
	}
	switch group + " " + sub {
	case "profile add":
		spec = addSpec(&addOptions{})
		flagValues["bug-detect"] = onOffValues
	case "profile use":
		spec, positional = useSpec(new(bool), new(bool)), first(a.profileNames)
	case "profile edit":
		spec, positional = editSpec(&addOptions{}, &editFlags{}), first(a.profileNames)
		flagValues["bug-detect"] = onOffValues
	case "profile rm":
		spec, positional = profileRmSpec(new(bool)), first(a.profileNames)
	case "alias add":
		spec = aliasAddSpec(&aliasAddOptions{})
		flagValues["bug"] = a.bugIDs
	case "alias edit":
		spec, positional = aliasEditSpec(&aliasEditOptions{}), first(a.aliasNames)
		flagValues["bug"], flagValues["drop-bug"] = a.bugIDs, a.bugIDs
	case "alias rm":
		positional = first(a.aliasNames)
	case "bug add":
		spec = bugAddSpec(&bugFields{})
	case "bug edit":
		spec, positional = bugEditSpec(&bugFields{}), first(a.bugIDs)
	case "bug show", "bug rm":
		positional = first(a.bugIDs)
	case "profile ls", "alias ls", "bug ls":
	default:
		return answer(nil)
	}
	return addonsdk.CompleteArgs(addonsdk.ArgSpec{Spec: spec, FlagValues: flagValues, Positional: positional}, words[1:])
}

// onOffValues are the values of --bug-detect.
func onOffValues(prefix string) []protocol.CompleteCandidate {
	return withPrefix([]protocol.CompleteCandidate{
		cand("on", "look for bug IDs on a new post"), cand("off", "do not look for bug IDs"),
	}, prefix)
}

// profileNames are the profiles of rbt.yaml starting with prefix, each described by
// its server. A file that cannot be read gives none.
func (a *App) profileNames(prefix string) []protocol.CompleteCandidate {
	file, _, err := a.profileStore().Load()
	if err != nil {
		return nil
	}
	var cs []protocol.CompleteCandidate
	for _, p := range file.Profiles {
		cs = append(cs, cand(p.Name, p.Server))
	}
	return withPrefix(cs, prefix)
}

// linkKeys are the repo keys (names and patterns) that have a link, each described
// by the profile it names.
func (a *App) linkKeys(prefix string) []protocol.CompleteCandidate {
	file, _, err := a.profileStore().Load()
	if err != nil {
		return nil
	}
	var cs []protocol.CompleteCandidate
	for _, l := range file.Links {
		cs = append(cs, cand(l.Repo, "linked to "+l.Profile))
	}
	return withPrefix(cs, prefix)
}

// Kind prefixes a name may carry to force what it names (D-15).
const (
	aliasPrefix = kindAlias + ":"
	bugPrefix   = kindBug + ":"
)

// withKind is the plain candidates starting with cur and, when cur starts with
// the kind prefix or is a non-empty start of it, the prefixed forms too. An empty
// word gets the plain names only, so the usual list stays short (D-15). The
// prefixed values go through the same tidy as the plain ones.
func withKind(cs []protocol.CompleteCandidate, kind, cur string) []protocol.CompleteCandidate {
	out := withPrefix(cs, cur)
	if cur == "" || (!strings.HasPrefix(cur, kind) && !strings.HasPrefix(kind, cur)) {
		return out
	}
	for _, c := range cs {
		if v := kind + c.Value; strings.HasPrefix(v, cur) {
			out = append(out, cand(v, c.Description))
		}
	}
	return out
}

// aliasNames are the review request aliases starting with prefix, each described
// by the request's id and server, with the alias: forms by withKind's rule.
func (a *App) aliasNames(prefix string) []protocol.CompleteCandidate {
	recs, _, err := a.recordStore().Load()
	if err != nil {
		return nil
	}
	var cs []protocol.CompleteCandidate
	for _, q := range recs.Requests {
		cs = append(cs, cand(q.Alias, "#"+strconv.Itoa(q.ID)+" "+q.Server))
	}
	return withKind(cs, aliasPrefix, prefix)
}

// bugIDs are the bug ids starting with prefix, each described by its title, with
// the bug: forms by withKind's rule.
func (a *App) bugIDs(prefix string) []protocol.CompleteCandidate {
	return withKind(a.recordedBugs(), bugPrefix, prefix)
}

// plainBugIDs are the bug ids starting with prefix without the bug: forms: the
// value of the wrapper's own --bug, which rbt gets as it is and where a prefixed
// ID is refused (newBugID).
func (a *App) plainBugIDs(prefix string) []protocol.CompleteCandidate {
	return withPrefix(a.recordedBugs(), prefix)
}

// recordedBugs are every recorded bug id, each described by its title. A file
// that cannot be read gives none.
func (a *App) recordedBugs() []protocol.CompleteCandidate {
	recs, _, err := a.recordStore().Load()
	if err != nil {
		return nil
	}
	var cs []protocol.CompleteCandidate
	for _, b := range recs.Bugs {
		cs = append(cs, cand(b.ID, b.Title))
	}
	return cs
}

// repoKeys are the registered repos' effective names (alias, else directory)
// starting with prefix, from the core's repo.list. Without the repo add-on, or when
// the question fails, there are none; the core's own messages are not shown, since
// they would land in the prompt.
func (a *App) repoKeys(prefix string) []protocol.CompleteCandidate {
	if null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		old := os.Stderr
		os.Stderr = null
		defer func() { os.Stderr = old; null.Close() }()
	}
	repos, _, err := a.listRepos()
	if err != nil {
		return nil
	}
	var cs []protocol.CompleteCandidate
	for _, r := range repos {
		desc := strings.TrimSpace(r.Project + " " + r.Version)
		cs = append(cs, cand(entryKey(r), desc))
	}
	return withPrefix(cs, prefix)
}
