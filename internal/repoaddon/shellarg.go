package repoaddon

import (
	"strings"
	"unicode"

	"my-workspace/internal/matcher"
)

// unprintableArg stands in for an argument that has characters the terminal text
// is cleaned of (control characters, bidi controls, invalid UTF-8). They cannot be
// shown, so the command could not be pasted as shown: the "<...>" placeholder is
// not a valid word, like the other placeholders of the hints, and the user fills
// it in.
const unprintableArg = "<name with unprintable characters>"

// ShellArg writes s as one word of a command the user is told to paste (doctor
// fixes, the repair lines of mv and relocate), valid in bash, zsh and fish alike:
// the add-on does not know the user's shell, and these hints are printed once for
// all of them.
//
// A word of plain characters is left as it is. A leading "~" or "~/" stays
// unquoted so the shell still expands it; the rest of the path is quoted when
// needed. Anything else goes in single quotes, where only two characters need
// care and both are written the same way in all three shells: "'" becomes
// quote, backslash, quote, quote (close, a literal quote outside quotes, reopen),
// and "\" is written outside the single quotes as "\\" in double quotes, because
// fish reads a backslash inside single quotes as an escape and POSIX shells do
// not. A bare \\ there would read the same, but fish 3.1 then takes the reopening
// quote for an escaped one while it looks for command substitutions, and a "(" or
// ")" after it fails the whole line with "Mismatched parenthesis". No
// character reaches a shell unquoted unless it is a letter, digit, one of
// _@+:,./- or a printable non-ASCII character, so a folder named `a;b`, `$(x)` or
// `my project` stays one inert word.
func ShellArg(s string) string {
	if matcher.Sanitize(s) != s {
		return unprintableArg
	}
	if s == "~" {
		return s
	}
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		if rest == "" {
			return s
		}
		return "~/" + shellWord(rest)
	}
	return shellWord(s)
}

// shellWord is s as one word with no tilde expansion, quoted when it has to be.
func shellWord(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plainArgRune(r) }) < 0 {
		return s
	}
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'':
			b.WriteString(`'\''`)
		case '\\':
			b.WriteString(`'"\\"'`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// plainArgRune reports a rune that needs no quoting in any of the three shells.
func plainArgRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case strings.ContainsRune("_@+:,./-", r):
		return true
	case r > unicode.MaxASCII:
		return unicode.IsPrint(r) && !unicode.IsSpace(r)
	}
	return false
}
