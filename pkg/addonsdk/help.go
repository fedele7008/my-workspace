package addonsdk

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"my-workspace/pkg/protocol"
)

// CommandSpec is the one definition of a sub-command: its usage line, summary,
// examples and flag set. From it the SDK produces the help text (-h, --help or
// the word help as the only argument), the three-line usage error and the flag
// completion candidates, so an add-on writes each sub-command's description once
// and every add-on explains itself the same way.
//
// Flags is the pflag.FlagSet the handler reads its values from; Parse runs it.
// Every flag should carry a one-line description (its usage string): that line
// is the help text and the completion description.
//
// Text the spec prints (Summary, Usage, Examples, flag descriptions) is fixed
// source text. The only caller-influenced text is the parse error, which carries
// what the user typed; UsageError strips control characters from it before it
// reaches a terminal.
type CommandSpec struct {
	// Sub is the sub-command word ("add"); empty for a command without
	// sub-commands. It follows the command's own name in messages: "rp add".
	Sub string
	// Summary is the one-line description printed under the usage line.
	Summary string
	// Usage is the usage text after the command's name: it starts with Sub when
	// Sub is set ("add [--path DIR] ...", "clone <url> [<ref>] ..."). The
	// <placeholder> in it that matches the number of arguments given names the
	// argument reported as missing.
	Usage string
	// Examples are 1 to 3 real invocations after the command's name.
	Examples []string
	Flags    *pflag.FlagSet
	// MinArgs and MaxArgs bound the positional arguments; MaxArgs -1 is
	// unlimited.
	MinArgs, MaxArgs int
}

// HelpRequested reports whether args is exactly the word help: the third way to
// ask for help, next to -h and --help. help beside other arguments is data (a
// URL, an alias), never a help request.
func HelpRequested(args []string) bool {
	return len(args) == 1 && args[0] == "help"
}

// displayName is the command's name as the user typed it, with Sub when set.
func (s CommandSpec) displayName(ctx Context, cmdID string) string {
	name := ctx.CommandName(cmdID)
	if s.Sub != "" {
		name += " " + s.Sub
	}
	return name
}

// Parse runs the flag set over args. done reports that the call is over and the
// handler must return code: help was printed (code 0, on stdout) or the
// arguments were wrong (code 2, three lines on stderr, stdout untouched). When
// done is false the handler continues with rest, the positional arguments.
func (s CommandSpec) Parse(ctx Context, cmdID string, args []string, stdout, stderr io.Writer) (rest []string, code int, done bool) {
	if HelpRequested(args) {
		s.WriteHelp(stdout, ctx, cmdID)
		return nil, 0, true
	}
	s.Flags.SetOutput(io.Discard)
	s.Flags.Usage = func() {}
	if err := s.Flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			s.WriteHelp(stdout, ctx, cmdID)
			return nil, 0, true
		}
		return nil, s.UsageError(stderr, ctx, cmdID, err), true
	}
	rest = s.Flags.Args()
	if len(rest) < s.MinArgs {
		return nil, s.UsageError(stderr, ctx, cmdID, errors.New("missing "+s.placeholder(len(rest)))), true
	}
	if s.MaxArgs >= 0 && len(rest) > s.MaxArgs {
		noun := "arguments"
		if s.MaxArgs == 1 {
			noun = "argument"
		}
		err := fmt.Errorf("takes at most %d %s, received %d", s.MaxArgs, noun, len(rest))
		return nil, s.UsageError(stderr, ctx, cmdID, err), true
	}
	return rest, 0, false
}

// placeholder is the (n+1)-th <name> of Usage: the argument reported as missing
// when n positional arguments were given. With fewer placeholders than that it is
// the last one found; without any, a generic phrase.
func (s CommandSpec) placeholder(n int) string {
	found := ""
	for _, f := range strings.Fields(s.Usage) {
		if strings.HasPrefix(f, "<") {
			found = strings.TrimRight(f, "]")
			if n == 0 {
				return found
			}
			n--
		}
	}
	if found != "" {
		return found
	}
	return "an argument"
}

// WriteHelp prints the help: the usage line, the summary, every flag with its
// description, and the examples, all in the user's own command names.
func (s CommandSpec) WriteHelp(w io.Writer, ctx Context, cmdID string) {
	name := ctx.CommandName(cmdID)
	display := s.displayName(ctx, cmdID)
	fmt.Fprintf(w, "usage: %s %s\n", name, s.Usage)
	if s.Summary != "" {
		fmt.Fprintf(w, "%s\n", s.Summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "flags:")
	if s.Flags != nil {
		fmt.Fprint(w, s.Flags.FlagUsages())
	}
	fmt.Fprintln(w, "  -h, --help   show this help")
	if len(s.Examples) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "examples:")
		for _, ex := range s.Examples {
			fmt.Fprintf(w, "  %s %s\n", name, ex)
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "`%s help` (help as the only argument) also shows this help\n", display)
}

// UsageError prints the usage mistake err as exactly three lines on w (stderr):
// "<name>: <err>", "usage: <name> <usage>" and "run '<name> -h' for help", and
// returns 2. Control characters in err (it may echo what the user typed) are
// removed first.
func (s CommandSpec) UsageError(w io.Writer, ctx Context, cmdID string, err error) int {
	name := ctx.CommandName(cmdID)
	display := s.displayName(ctx, cmdID)
	fmt.Fprintf(w, "%s: %s\n", display, cleanText(err.Error()))
	fmt.Fprintf(w, "usage: %s %s\n", name, s.Usage)
	fmt.Fprintf(w, "run '%s -h' for help\n", display)
	return 2
}

// FlagCandidates lists the flags whose spelling starts with prefix, as
// completion candidates: --flag (and -x for a shorthand) with the first line of
// the flag's description, then --help. A hidden flag is not offered.
func (s CommandSpec) FlagCandidates(prefix string) []protocol.CompleteCandidate {
	var out []protocol.CompleteCandidate
	add := func(value, desc string) {
		if strings.HasPrefix(value, prefix) {
			out = append(out, protocol.CompleteCandidate{Value: value, Description: desc})
		}
	}
	if s.Flags != nil {
		var flags []*pflag.Flag
		s.Flags.VisitAll(func(f *pflag.Flag) {
			if !f.Hidden {
				flags = append(flags, f)
			}
		})
		sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
		for _, f := range flags {
			desc, _, _ := strings.Cut(f.Usage, "\n")
			add("--"+f.Name, desc)
			if f.Shorthand != "" {
				add("-"+f.Shorthand, desc)
			}
		}
	}
	add("--help", "show this help")
	return out
}

// cleanText removes the characters that could drive a terminal (C0 and C1
// controls, DEL) and turns invalid UTF-8 into U+FFFD.
func cleanText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == utf8.RuneError && size <= 1:
			b.WriteRune(utf8.RuneError)
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
