package picker

import (
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// WritePlain writes the items that match req.Query (matcher order; request order
// for a blank query) as plain aligned columns: the header, then each item behind
// a one-cell mark column (the item's Mark, else a space), two spaces between
// columns, widths by display width, the last column unpadded. A request Title is
// printed first, on a line of its own. No escape sequences and no styling (D-13).
// req should already be Sanitized.
//
// A sectioned request prints, for each section with at least one matching item,
// the line `── <title> ──` (when the section has a title), then that section's
// header and rows with widths of its own (D-12); a section the query leaves
// empty is left out, title and header included (D-14). A flat request prints
// exactly as before sections existed.
//
// A query that matches nothing at all lists every item in request order, as a
// blank query would: an add-on pre-fills the picker with a name typed wrong
// (D-04), and without a terminal this listing is the user's only way to see what
// could have been meant.
func WritePlain(w io.Writer, req protocol.PickRequest) {
	WritePlainWith(w, req, DefaultOptions())
}

// WritePlainWith is WritePlain with the display options o; only o.ASCII is
// used: with the ASCII symbol set (D-24) a section title is drawn `-- title --`.
func WritePlainWith(w io.Writer, req protocol.PickRequest, o Options) {
	if req.Title != "" {
		fmt.Fprintln(w, req.Title)
	}
	sectioned := len(req.Sections) > 0
	secs := Normalize(req)
	query := req.Query
	if !anyMatch(secs, query) {
		query = ""
	}
	for _, sec := range secs {
		ids := visibleOrder(sec.Items, query)
		if sectioned && len(ids) == 0 {
			continue
		}
		if sec.Title != "" {
			fmt.Fprintln(w, sectionLine(sec.Title, o.ASCII))
		}
		writePlainSection(w, sec, ids)
	}
}

// sectionLine is how a section title is drawn, in the picker and in the
// listing: between box-drawing rules, or ASCII dashes with the ASCII symbol set
// (D-24), which a terminal without Unicode can draw.
func sectionLine(title string, ascii bool) string {
	if ascii {
		return "-- " + title + " --"
	}
	return "── " + title + " ──"
}

// sectionHint is the footer entry naming the section keys (D-13), in ASCII with
// the ASCII symbol set.
func sectionHint(ascii bool) string {
	if ascii {
		return "tab/<- -> section"
	}
	return "tab/←→ section"
}

// writePlainSection writes sec's header and its items ids, in that order.
func writePlainSection(w io.Writer, sec protocol.PickSection, ids []int) {
	widths := make([]int, len(sec.Header))
	for i, h := range sec.Header {
		widths[i] = lipgloss.Width(h)
	}
	for _, idx := range ids {
		for i, c := range sec.Items[idx].Cells {
			if i < len(widths) {
				widths[i] = max(widths[i], lipgloss.Width(c))
			}
		}
	}
	line := func(mark string, cells []string) {
		var b strings.Builder
		b.WriteString(mark)
		for i, wd := range widths {
			c := ""
			if i < len(cells) {
				c = cells[i]
			}
			b.WriteString("  ")
			b.WriteString(c)
			if i < len(widths)-1 {
				b.WriteString(strings.Repeat(" ", max(0, wd-lipgloss.Width(c))))
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
	line(" ", sec.Header)
	for _, idx := range ids {
		it := sec.Items[idx]
		mark := it.Mark
		if mark == "" {
			mark = " "
		}
		line(mark, it.Cells)
	}
}

// anyMatch reports whether query matches at least one item of any section.
func anyMatch(secs []protocol.PickSection, query string) bool {
	for _, sec := range secs {
		if len(visibleOrder(sec.Items, query)) > 0 {
			return true
		}
	}
	return false
}

// visibleOrder returns the indexes of items that match query, best match first,
// request order on equal scores and for a blank query.
func visibleOrder(items []protocol.PickItem, query string) []int {
	hays := make([]string, len(items))
	for i, it := range items {
		hays[i] = matcher.Join(it.Search)
	}
	found := matcher.Find(query, hays)
	out := make([]int, len(found))
	for i, m := range found {
		out[i] = m.Index
	}
	return out
}
