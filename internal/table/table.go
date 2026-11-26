// Package table writes plain aligned columns for listings on stdout, shared by
// the core's add-ons (the repo add-on's lists, the rbt add-on's request and bug
// listings). No colour. Every cell is sanitised with matcher.Sanitize, since the
// text comes from files the user may have pasted from anywhere, and widths are
// display widths (lipgloss.Width), the same as the core picker's plain listing,
// so wide and combining characters line up.
package table

import (
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"

	"my-workspace/internal/matcher"
)

// Write writes header and rows as plain aligned columns separated by two
// spaces, behind a one-cell mark column: marks[i] is the mark of rows[i] (the
// repo add-on uses "✗" for a missing directory), a space when empty or absent.
// The last column is unpadded and trailing spaces are trimmed; a row shorter
// than the header gets empty cells, cells past the header are dropped.
func Write(w io.Writer, header []string, rows [][]string, marks []string) {
	t := prepare(header, rows)
	t.line(w, " ", t.head)
	for i, r := range t.body {
		mark := " "
		if i < len(marks) && marks[i] != "" {
			mark = matcher.Sanitize(marks[i])
		}
		t.line(w, mark, r)
	}
}

// WriteBare is Write without the mark column: the first column starts at
// column 0. The rules are otherwise the same.
func WriteBare(w io.Writer, header []string, rows [][]string) {
	t := prepare(header, rows)
	t.bare(w, t.head)
	for _, r := range t.body {
		t.bare(w, r)
	}
}

type prepared struct {
	head   []string
	body   [][]string
	widths []int
}

func clean(cells []string) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = matcher.Sanitize(c)
	}
	return out
}

func prepare(header []string, rows [][]string) prepared {
	t := prepared{head: clean(header), body: make([][]string, len(rows))}
	for i, r := range rows {
		t.body[i] = clean(r)
	}
	t.widths = make([]int, len(t.head))
	for i, c := range t.head {
		t.widths[i] = lipgloss.Width(c)
	}
	for _, r := range t.body {
		for i, c := range r {
			if i < len(t.widths) {
				t.widths[i] = max(t.widths[i], lipgloss.Width(c))
			}
		}
	}
	return t
}

// cells writes the columns of one row into b, each preceded by sep.
func (t prepared) cells(b *strings.Builder, cells []string, sep func(i int) string) {
	for i, wd := range t.widths {
		c := ""
		if i < len(cells) {
			c = cells[i]
		}
		b.WriteString(sep(i))
		b.WriteString(c)
		if i < len(t.widths)-1 {
			b.WriteString(strings.Repeat(" ", wd-lipgloss.Width(c)))
		}
	}
}

func (t prepared) line(w io.Writer, mark string, cells []string) {
	var b strings.Builder
	b.WriteString(mark)
	t.cells(&b, cells, func(int) string { return "  " })
	fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
}

func (t prepared) bare(w io.Writer, cells []string) {
	var b strings.Builder
	t.cells(&b, cells, func(i int) string {
		if i == 0 {
			return ""
		}
		return "  "
	})
	fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
}
