package rbtaddon

import "slices"

// tokenKind classifies one argv token the way rbt 0.6's argparse (Python 2.7)
// would after parsing the line for a verb.
type tokenKind int

const (
	tokOption     tokenKind = iota // an option spelling (one entry per option when a token bundles several)
	tokValue                       // the next token, consumed as an option's value
	tokPositional                  // handed to the command's free arguments
	tokTerminator                  // a bare --
	tokError                       // argparse would exit 2 at this token
)

// scanned is one classified token. Dest is the argparse dest of the option a
// tokOption or tokValue belongs to.
type scanned struct {
	Index int
	Kind  tokenKind
	Dest  string
}

// scan classifies args (the tokens after the verb) exactly as argparse would.
func scan(verb string, args []string) []scanned { return nil }

// passed reports whether the user already gave the option with this dest.
func passed(verb string, args []string, dest string) bool { return false }

// optionsOf lists every option of verb.
func optionsOf(verb string) []optSpec { return verbOptions[verb] }

// optionByLong finds the option of verb with this long spelling.
func optionByLong(verb, long string) (optSpec, bool) { return optSpec{}, false }

// isRbtVerb reports whether word is one of rbt 0.6's verbs.
func isRbtVerb(word string) bool { return slices.Contains(rbtVerbs, word) }

// parseArgs is scan plus argparse's error class ("" for none).
func parseArgs(verb string, args []string) ([]scanned, string) { return nil, "" }
