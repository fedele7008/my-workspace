package addonsdk

import (
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/pkg/protocol"
)

// ValueFunc offers the candidates for one value: a flag's argument or a
// positional argument. prefix is the text typed so far; an implementation
// returns only candidates that start with it (the core filters again, so a
// superset is harmless but wasteful). A candidate is data: it is never
// evaluated by any shell.
type ValueFunc func(prefix string) []protocol.CompleteCandidate

// ArgSpec describes what the words of one command can be, so CompleteArgs can
// answer a Tab for any add-on's sub-command without that add-on parsing the
// command line itself (D-10).
type ArgSpec struct {
	// Spec is the command's CommandSpec: its flag set says which words are flags
	// and which flags take a value, and FlagCandidates lists them.
	Spec CommandSpec
	// FlagValues maps a flag name (without dashes) to the completer of its value.
	// A flag that takes a value and has no entry completes nothing.
	FlagValues map[string]ValueFunc
	// Positional completes the positional argument number index (0-based, flags
	// and their values not counted) starting with prefix. Nil completes nothing.
	Positional func(index int, prefix string) []protocol.CompleteCandidate
	// NoSpace reports, for the word being completed, that the shell must not add
	// a space after a sole match. Nil means: no space exactly when the answer is
	// not empty and every candidate ends in "/" (a folder that continues).
	NoSpace func(prefix string) bool
}

// CompleteArgs answers one Tab for a command's arguments. words are the words
// after the sub-command, the last being the word under the cursor ("" for a new
// word):
//
//   - the previous word is a flag that takes a value: that flag's FlagValues
//     entry completes it (the value may start with "-");
//   - the current word starts with "-": the flags of the Spec with their help
//     lines, plus --help;
//   - the current word is a --flag=value form: nothing (the shell splits words
//     at "=" differently in each dialect, so the value is not completed);
//   - otherwise Positional(index, prefix), where index counts the positional
//     words before the current one.
//
// After a bare "--" every word is positional.
func CompleteArgs(a ArgSpec, words []string) protocol.CompleteAnswer {
	ans := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if len(words) == 0 {
		return ans
	}
	cur := words[len(words)-1]
	index, pending, ended := 0, "", false
	for _, w := range words[:len(words)-1] {
		switch {
		case pending != "":
			pending = ""
		case ended:
			index++
		case w == "--":
			ended = true
		case strings.HasPrefix(w, "--"):
			name, _, hasValue := strings.Cut(w[2:], "=")
			if f := a.Spec.lookup(name); f != nil && !hasValue && f.NoOptDefVal == "" {
				pending = f.Name
			}
		case len(w) > 1 && w[0] == '-':
			pending = a.Spec.shorthandPending(w[1:])
		default:
			index++
		}
	}

	var cands []protocol.CompleteCandidate
	switch {
	case pending != "":
		if fn := a.FlagValues[pending]; fn != nil {
			cands = fn(cur)
		}
	case ended:
		if a.Positional != nil {
			cands = a.Positional(index, cur)
		}
	case strings.HasPrefix(cur, "-"):
		if strings.HasPrefix(cur, "--") && strings.Contains(cur, "=") {
			return ans
		}
		cands = a.Spec.FlagCandidates(cur)
	default:
		if a.Positional != nil {
			cands = a.Positional(index, cur)
		}
	}
	if len(cands) == 0 {
		return ans
	}
	ans.Candidates = cands
	if a.NoSpace != nil {
		ans.NoSpace = a.NoSpace(cur)
	} else {
		ans.NoSpace = true
		for _, c := range cands {
			if !strings.HasSuffix(c.Value, "/") {
				ans.NoSpace = false
				break
			}
		}
	}
	return ans
}

// lookup is the flag named name, or nil.
func (s CommandSpec) lookup(name string) *pflag.Flag {
	if s.Flags == nil {
		return nil
	}
	return s.Flags.Lookup(name)
}

// shorthandPending reads the letters after a single "-" and returns the name of
// the flag that is still waiting for its value, or "". A letter that takes a
// value ends the cluster: letters after it are its value, so only a value-taking
// last letter leaves the next word as that value.
func (s CommandSpec) shorthandPending(letters string) string {
	if s.Flags == nil {
		return ""
	}
	for i := 0; i < len(letters); i++ {
		f := s.Flags.ShorthandLookup(letters[i : i+1])
		if f == nil || f.NoOptDefVal != "" {
			continue
		}
		if i == len(letters)-1 {
			return f.Name
		}
		return ""
	}
	return ""
}
