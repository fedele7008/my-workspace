// Package matcher is the fuzzy matcher shared by the repo add-on (tier 5 of the
// jump resolver) and the core picker. It is a leaf: it imports only the standard
// library and github.com/sahilm/fuzzy, so both sides can use it without reaching
// each other's internals.
package matcher

import (
	"strings"
	"unicode/utf8"

	"github.com/sahilm/fuzzy"
)

// Match is one candidate that matched the query. Positions are rune offsets into
// the haystack string, which is what a renderer needs to highlight the right
// characters after a multi-byte rune (sahilm/fuzzy reports byte offsets).
type Match struct {
	Index     int
	Positions []int
	Score     int
}

// Find ranks hays against query. A blank (empty or whitespace-only) query matches
// every candidate in input order, with no positions. Otherwise the whole query is
// one fuzzy pattern, case-folded and matched on the sanitised haystack, and the
// result is ordered best first, stable on equal scores. Positions index the
// sanitised haystack, so a caller that highlights must display the same text:
// pass haystacks built with Join.
func Find(query string, hays []string) []Match {
	if strings.TrimSpace(query) == "" {
		out := make([]Match, len(hays))
		for i := range hays {
			out[i] = Match{Index: i}
		}
		return out
	}
	clean := make([]string, len(hays))
	for i, h := range hays {
		clean[i] = Sanitize(h)
	}
	found := fuzzy.Find(Sanitize(query), clean)
	out := make([]Match, len(found))
	for i, m := range found {
		out[i] = Match{Index: m.Index, Positions: runeOffsets(clean[m.Index], m.MatchedIndexes), Score: m.Score}
	}
	return out
}

// runeOffsets converts ascending byte offsets into s to rune offsets.
func runeOffsets(s string, byteOffsets []int) []int {
	out := make([]int, len(byteOffsets))
	runes, pos := 0, 0
	for i, b := range byteOffsets {
		if b > len(s) {
			b = len(s)
		}
		if b < pos { // not expected: offsets ascend
			runes, pos = 0, 0
		}
		runes += utf8.RuneCountInString(s[pos:b])
		pos = b
		out[i] = runes
	}
	return out
}

// Join sanitises each part, drops the empty ones and joins the rest with one
// space: the haystack of one candidate.
func Join(parts []string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = Sanitize(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " ")
}

// strip reports a rune Sanitize removes: C0 controls (below 0x20), DEL, C1
// controls (0x80-0x9f), the bidirectional controls that can visually reorder a
// row (U+061C, U+200E, U+200F, U+202A-U+202E, U+2066-U+2069) and the line and
// paragraph separators U+2028 and U+2029. The zero-width joiners U+200C and
// U+200D stay: scripts and emoji sequences need them.
func strip(r rune) bool {
	switch {
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0x061c, r == 0x200e, r == 0x200f, r == 0x2028, r == 0x2029:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// Sanitize removes the characters that could drive a terminal or spoof a row
// when stored text is printed (see strip). Invalid UTF-8 becomes U+FFFD.
func Sanitize(s string) string {
	clean := true
	for _, r := range s {
		if strip(r) || r == utf8.RuneError {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == utf8.RuneError && size <= 1 {
			b.WriteRune(utf8.RuneError)
			continue
		}
		if strip(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
