package doctor

import (
	"encoding/json"
	"fmt"
	"io"

	"my-workspace/internal/config"
)

// Marks are the three status marks of one symbol set.
type Marks struct{ OK, Warn, Error string }

// unicodeMarks is the default set, used by RenderText.
var unicodeMarks = Marks{OK: "✓", Warn: "!", Error: "✗"}

// MarksFrom takes the status marks from a resolved symbol set (ui.symbols and
// the locale, D-24).
func MarksFrom(s config.Symbols) Marks {
	return Marks{OK: s.OK, Warn: s.Warn, Error: s.Error}
}

// SGR sequences for the marks, used only when color is true.
const (
	sgrGreen  = "\x1b[32m"
	sgrYellow = "\x1b[33m"
	sgrRed    = "\x1b[31m"
	sgrReset  = "\x1b[0m"
)

func mark(s Status, color bool, marks Marks) string {
	m, c := marks.OK, sgrGreen
	switch s {
	case Warn:
		m, c = marks.Warn, sgrYellow
	case Error:
		m, c = marks.Error, sgrRed
	}
	if !color {
		return m
	}
	return c + m + sgrReset
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// RenderText writes the checklist: a heading per section in check order, one
// line per check with its mark, a `fix:` line under every warning and error, and
// the totals line. Only the mark is coloured, and only when color is true.
func RenderText(w io.Writer, cs []Check, color bool) {
	RenderTextWith(w, cs, color, unicodeMarks)
}

// RenderTextWith is RenderText with the marks taken from m, so the report
// follows the user's ui.symbols setting and the locale.
func RenderTextWith(w io.Writer, cs []Check, color bool, m Marks) {
	var ok, warn, errs int
	last := ""
	for i, c := range cs {
		if i == 0 || c.Section != last {
			if i > 0 {
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, c.Section)
			last = c.Section
		}
		fmt.Fprintf(w, "  %s %s\n", mark(c.Status, color, m), c.Message)
		switch c.Status {
		case OK:
			ok++
		case Warn:
			warn++
		case Error:
			errs++
		}
		if c.Status != OK {
			fmt.Fprintf(w, "    fix: %s\n", c.Fix)
		}
	}
	if len(cs) > 0 {
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "%d ok, %d %s, %d %s\n", ok, warn, plural(warn, "warning", "warnings"), errs, plural(errs, "error", "errors"))
}

// RenderJSON writes the checks as one JSON array (an empty report is `[]`), one
// object per check with the keys id, section, status, message, fix and addon;
// fix and addon are omitted when empty. Run has already sanitised the strings.
func RenderJSON(w io.Writer, cs []Check) error {
	if cs == nil {
		cs = []Check{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(cs)
}
