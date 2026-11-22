package repoaddon

import (
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"

	"my-workspace/internal/matcher"
)

// Header names the candidate columns, in the D-12 display order.
var Header = []string{"alias", "project", "version", "ref", "path"}

// Cells are the display cells of p, matching Header.
func Cells(p Profile, home string) []string {
	return []string{p.Alias, p.Project, p.Version, p.Ref, CollapseHome(p.Path(home), home)}
}

// Haystack is the text a fuzzy query is matched against (D-07 item 5): the
// non-empty ones of alias, project, version and directory name.
func Haystack(p Profile) []string {
	var parts []string
	for _, s := range []string{p.Alias, p.Project, p.Version, p.Dir} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return parts
}

// Missing reports whether the profile's directory is absent (or not a
// directory), so listings can mark it.
func Missing(p Profile, home string) bool {
	fi, err := os.Stat(p.Path(home))
	return err != nil || !fi.IsDir()
}

// WriteTable writes header and rows as plain aligned columns separated by two
// spaces, with a leading mark column: marks[i] is the mark of rows[i] ("✗" for a
// missing directory), a space when empty or absent. Widths are display widths (lipgloss.Width), the same as the core picker's plain listing, so wide and combining characters line up. Every
// cell is sanitised, since the text comes from files the user may have pasted
// from anywhere (T-02-13). No colour.
func WriteTable(w io.Writer, header []string, rows [][]string, marks []string) {
	clean := func(cells []string) []string {
		out := make([]string, len(cells))
		for i, c := range cells {
			out[i] = matcher.Sanitize(c)
		}
		return out
	}
	head := clean(header)
	body := make([][]string, len(rows))
	for i, r := range rows {
		body[i] = clean(r)
	}
	widths := make([]int, len(head))
	for i, c := range head {
		widths[i] = lipgloss.Width(c)
	}
	for _, r := range body {
		for i, c := range r {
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
				b.WriteString(strings.Repeat(" ", wd-lipgloss.Width(c)))
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
	line(" ", head)
	for i, r := range body {
		mark := " "
		if i < len(marks) && marks[i] != "" {
			mark = matcher.Sanitize(marks[i])
		}
		line(mark, r)
	}
}
