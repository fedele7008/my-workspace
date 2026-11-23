package doctor

import (
	"encoding/json"
	"fmt"
	"io"
)

// Marks of the three statuses.
const (
	markOK    = "✓"
	markWarn  = "!"
	markError = "✗"
)

// SGR sequences for the marks, used only when color is true.
const (
	sgrGreen  = "\x1b[32m"
	sgrYellow = "\x1b[33m"
	sgrRed    = "\x1b[31m"
	sgrReset  = "\x1b[0m"
)

func mark(s Status, color bool) string {
	m, c := markOK, sgrGreen
	switch s {
	case Warn:
		m, c = markWarn, sgrYellow
	case Error:
		m, c = markError, sgrRed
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
		fmt.Fprintf(w, "  %s %s\n", mark(c.Status, color), c.Message)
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
