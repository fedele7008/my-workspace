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
func WritePlain(w io.Writer, req protocol.PickRequest) {
	ids := visibleOrder(req)
	widths := make([]int, len(req.Header))
	for i, h := range req.Header {
		widths[i] = lipgloss.Width(h)
	}
	for _, idx := range ids {
		for i, c := range req.Items[idx].Cells {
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
	if req.Title != "" {
		fmt.Fprintln(w, req.Title)
	}
	line(" ", req.Header)
	for _, idx := range ids {
		it := req.Items[idx]
		mark := it.Mark
		if mark == "" {
			mark = " "
		}
		line(mark, it.Cells)
	}
}

// visibleOrder returns the indexes of req.Items that match req.Query, best match
// first, request order on equal scores and for a blank query.
func visibleOrder(req protocol.PickRequest) []int {
	hays := make([]string, len(req.Items))
	for i, it := range req.Items {
		hays[i] = matcher.Join(it.Search)
	}
	found := matcher.Find(req.Query, hays)
	out := make([]int, len(found))
	for i, m := range found {
		out[i] = m.Index
	}
	return out
}
