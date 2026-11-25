package rbtaddon

import (
	"slices"
	"strings"
)

// This file answers one question for the wrapper (RBT-04, D-20): has the user
// already passed an option to rbt, in any spelling? rbt 0.6 is Python 2 code
// parsed by Python 2.7's argparse, whose rules are not what a string comparison
// guesses: unique prefixes of long options are options (--target-gr), --opt=value
// splits at the first =, single-dash flags bundle (-pr5 is -p and -r 5), and once
// the first free argument is seen the rest of the line belongs to the command
// (nargs=REMAINDER), options included. The port below follows
// argparse._parse_optional, _get_option_tuples and _parse_known_args of 2.7; the
// committed corpus (testdata/oracle/argparse-corpus.json, answers of the real
// parsers) is what proves it. argv is always a []string, never one joined string.

// tokenKind classifies one argv token the way rbt 0.6's argparse would after
// parsing the line for a verb.
type tokenKind int

const (
	tokOption     tokenKind = iota // an option spelling (one entry per option when a token bundles several)
	tokValue                       // the next token, consumed as an option's value
	tokPositional                  // handed to the command's free arguments
	tokTerminator                  // a bare -- that ends option parsing
	tokError                       // argparse would exit 2 at this token
)

// scanned is one classified token. Dest is the argparse dest of the option a
// tokOption or tokValue belongs to; it is empty for the other kinds.
type scanned struct {
	Index int
	Kind  tokenKind
	Dest  string
}

// The error classes of parseArgs, the names the oracle corpus uses.
const (
	errAmbiguous       = "ambiguous"
	errUnrecognized    = "unrecognized"
	errExpectedArg     = "expected-argument"
	errInvalidChoice   = "invalid-choice"
	errIgnoredExplicit = "ignored-explicit"
)

// optRef is one option spelling of a verb.
type optRef struct {
	spec *optSpec
	str  string
}

// verbParser is the option set argparse builds for one verb: every spelling of
// every option, because a prefix is matched against all of them, not only the
// ones the wrapper injects.
type verbParser struct {
	byString map[string]*optRef
	order    []string // the spellings, sorted, so iteration is deterministic
}

func parserFor(verb string) *verbParser {
	p := &verbParser{byString: map[string]*optRef{}}
	specs := verbOptions[verb]
	for i := range specs {
		spellings := slices.Concat(specs[i].Longs, specs[i].Shorts)
		for _, s := range spellings {
			p.byString[s] = &optRef{spec: &specs[i], str: s}
			p.order = append(p.order, s)
		}
	}
	slices.Sort(p.order)
	return p
}

// classified is argparse's view of one token before parsing: a free argument
// (the 'A' of its pattern string) or an option (the 'O').
type classified struct {
	opt       bool
	ref       *optRef // nil for an option spelling this verb does not have
	explicit  *string // the value attached with = or to a short flag
	ambiguous bool
}

type optTuple struct {
	ref      *optRef
	explicit *string
}

// tuples is argparse._get_option_tuples: the options a token could be an
// abbreviation or a short-flag form of. tok starts with "-" and is at least two
// bytes long.
func (p *verbParser) tuples(tok string) []optTuple {
	var out []optTuple
	if tok[1] == '-' {
		prefix, explicit := tok, (*string)(nil)
		if i := strings.IndexByte(tok, '='); i >= 0 {
			v := tok[i+1:]
			prefix, explicit = tok[:i], &v
		}
		for _, s := range p.order {
			if strings.HasPrefix(s, prefix) {
				out = append(out, optTuple{p.byString[s], explicit})
			}
		}
		return out
	}
	short, shortExplicit := tok[:2], tok[2:]
	for _, s := range p.order {
		switch {
		case s == short:
			v := shortExplicit
			out = append(out, optTuple{p.byString[s], &v})
		case strings.HasPrefix(s, tok):
			out = append(out, optTuple{p.byString[s], nil})
		}
	}
	return out
}

// classify is argparse._parse_optional.
func (p *verbParser) classify(tok string) classified {
	if tok == "" || tok[0] != '-' {
		return classified{}
	}
	if ref, ok := p.byString[tok]; ok {
		return classified{opt: true, ref: ref}
	}
	if len(tok) == 1 {
		return classified{}
	}
	if i := strings.IndexByte(tok, '='); i >= 0 {
		if ref, ok := p.byString[tok[:i]]; ok {
			v := tok[i+1:]
			return classified{opt: true, ref: ref, explicit: &v}
		}
	}
	switch ts := p.tuples(tok); {
	case len(ts) > 1:
		return classified{opt: true, ambiguous: true}
	case len(ts) == 1:
		return classified{opt: true, ref: ts[0].ref, explicit: ts[0].explicit}
	}
	// No rbt option looks like a negative number, so -5 and -1.5 are free
	// arguments (and can be the value of an option).
	if isNegativeNumber(tok) {
		return classified{}
	}
	// A token with a space is a free argument, but only after prefix matching had
	// its say: --target-groups=a b is still an option.
	if strings.Contains(tok, " ") {
		return classified{}
	}
	return classified{opt: true}
}

// isNegativeNumber is argparse's ^-\d+$|^-\d*\.\d+$ (Python's $ also accepts one
// trailing newline).
func isNegativeNumber(s string) bool {
	s = strings.TrimSuffix(s, "\n")
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	body := s[1:]
	if digits(body, 1) {
		return true
	}
	dot := strings.IndexByte(body, '.')
	return dot >= 0 && digits(body[:dot], 0) && digits(body[dot+1:], 1)
}

// digits reports whether s is ASCII digits only and at least min long.
func digits(s string, min int) bool {
	if len(s) < min {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// cluster is the walk over the options one token selects: -pr5 is p, then r with
// the attached value 5. refs are all of them in order; explicit is the value still
// attached to the last one (nil when the next token supplies it); ok is false when
// argparse would answer "ignored explicit argument".
type cluster struct {
	refs     []*optRef
	explicit *string
	ok       bool
}

func (p *verbParser) walk(c classified) cluster {
	w := cluster{ok: true}
	ref, explicit := c.ref, c.explicit
	for {
		w.refs = append(w.refs, ref)
		w.explicit = explicit
		if explicit == nil {
			return w
		}
		// a value attached to an option that takes none is the next flag of a
		// bundle, but only for single-dash spellings
		if ref.spec.Takes != takesNone || ref.str[1] == '-' {
			w.ok = ref.spec.Takes != takesNone
			return w
		}
		if *explicit == "" {
			w.ok = false
			return w
		}
		next, found := p.byString[ref.str[:1]+(*explicit)[:1]]
		if !found {
			w.ok = false
			return w
		}
		rest := (*explicit)[1:]
		ref = next
		if rest == "" {
			explicit = nil
		} else {
			explicit = &rest
		}
	}
}

// scan classifies args (the tokens after the verb) exactly as argparse would.
// Tokens before the first free argument are options and their values; from the
// first free argument on every token is positional (a bare -- is tokTerminator).
// A token argparse rejects is a tokError entry; scanning stops at an error that
// aborts the parse (ambiguity, a missing or invalid value), while unknown
// options are listed as tokError and scanning goes on, as argparse reports them
// only when the parse is over.
func scan(verb string, args []string) []scanned {
	toks, _ := parseArgs(verb, args)
	return toks
}

// parseArgs is scan plus argparse's error class ("" when the line is accepted).
func parseArgs(verb string, args []string) ([]scanned, string) {
	p := parserFor(verb)
	n := len(args)
	out := make([]scanned, 0, n)

	// argparse classifies every token up to the first -- before it parses any,
	// so an ambiguous abbreviation anywhere (even after the first free argument)
	// ends the parse.
	pattern := make([]byte, n)
	cls := make([]classified, n)
	terminator := -1
	for i := 0; i < n; i++ {
		if args[i] == "--" {
			pattern[i] = '-'
			terminator = i
			for j := i + 1; j < n; j++ {
				pattern[j] = 'A'
			}
			break
		}
		c := p.classify(args[i])
		if c.ambiguous {
			return []scanned{{Index: i, Kind: tokError}}, errAmbiguous
		}
		cls[i] = c
		pattern[i] = 'A'
		if c.opt {
			pattern[i] = 'O'
		}
	}

	maxOpt := -1
	for i := n - 1; i >= 0; i-- {
		if pattern[i] == 'O' {
			maxOpt = i
			break
		}
	}

	unknown := false
	restFrom := -1
	start := 0
	for start <= maxOpt {
		next := start
		for pattern[next] != 'O' {
			next++
		}
		if start != next {
			// free arguments precede the next option: nargs=REMAINDER takes the
			// whole rest of the line, options included
			restFrom = start
			break
		}
		stop, class := consumeOptional(p, args, pattern, cls, start, &out, &unknown)
		if class != "" {
			return out, class
		}
		start = stop
	}
	if restFrom < 0 {
		restFrom = start
	}
	for i := restFrom; i < n; i++ {
		kind := tokPositional
		if i == terminator {
			kind = tokTerminator
		}
		out = append(out, scanned{Index: i, Kind: kind})
	}
	if unknown {
		return out, errUnrecognized
	}
	return out, ""
}

// consumeOptional is the option branch of argparse's parse loop for the token at
// i. It appends the entries of the options it took and returns the index after the
// last token it used; on an error it appends one tokError entry and names the class.
func consumeOptional(p *verbParser, args []string, pattern []byte, cls []classified, i int, out *[]scanned, unknown *bool) (int, string) {
	fail := func(at int, class string) (int, string) {
		*out = append(*out, scanned{Index: at, Kind: tokError})
		return i, class
	}
	c := cls[i]
	if c.ref == nil {
		// an option spelling this verb lacks: argparse sets it aside and reports
		// "unrecognized arguments" once the parse is over
		*unknown = true
		*out = append(*out, scanned{Index: i, Kind: tokError})
		return i + 1, ""
	}
	w := p.walk(c)
	if !w.ok {
		return fail(i, errIgnoredExplicit)
	}
	last := w.refs[len(w.refs)-1]
	valueAt, stop := -1, i+1
	var value *string
	switch {
	case w.explicit != nil:
		value = w.explicit
	case last.spec.Takes == takesNone:
	default:
		nextIsA := i+1 < len(args) && pattern[i+1] == 'A'
		switch {
		case nextIsA:
			valueAt, stop = i+1, i+2
			value = &args[i+1]
		case last.spec.Takes == takesValue:
			return fail(i, errExpectedArg)
		}
	}
	if value != nil && len(last.spec.Choices) > 0 && !slices.Contains(last.spec.Choices, *value) {
		at := i
		if valueAt >= 0 {
			at = valueAt
		}
		return fail(at, errInvalidChoice)
	}
	for _, r := range w.refs {
		*out = append(*out, scanned{Index: i, Kind: tokOption, Dest: r.spec.Dest})
	}
	if valueAt >= 0 {
		*out = append(*out, scanned{Index: valueAt, Kind: tokValue, Dest: last.spec.Dest})
	}
	return stop, ""
}

// passed reports whether the user already gave the option with this dest, in any
// spelling: exact, --opt=value, a unique prefix, a short flag, or inside a bundle.
// It is deliberately wider than scan: every token up to a bare -- counts, also
// after the first free argument (where rbt itself would hand it to the command),
// because injecting a second copy next to an option the user wrote is the worse
// mistake. An ambiguous or unknown spelling is not the option.
func passed(verb string, args []string, dest string) bool {
	p := parserFor(verb)
	for _, tok := range args {
		if tok == "--" {
			return false
		}
		c := p.classify(tok)
		if !c.opt || c.ambiguous || c.ref == nil {
			continue
		}
		for _, r := range p.walk(c).refs {
			if r.spec.Dest == dest {
				return true
			}
		}
	}
	return false
}

// optionsOf lists every option of verb (nil for a word that is not an rbt verb).
func optionsOf(verb string) []optSpec { return verbOptions[verb] }

// optionByLong finds the option of verb with exactly this long spelling.
func optionByLong(verb, long string) (optSpec, bool) {
	for _, o := range verbOptions[verb] {
		if slices.Contains(o.Longs, long) {
			return o, true
		}
	}
	return optSpec{}, false
}

// isRbtVerb reports whether word is one of rbt 0.6's verbs.
func isRbtVerb(word string) bool { return slices.Contains(rbtVerbs, word) }
