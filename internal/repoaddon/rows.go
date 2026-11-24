package repoaddon

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"

	"my-workspace/internal/matcher"
)

// Column names one column of the repo lists (the picker, `repo ls`). The user
// picks which ones show, and in what order, with addons.repo.settings.columns
// (D-22, D-23).
type Column string

// AllColumns are every column, in the D-12 default order.
var AllColumns = []Column{"alias", "project", "version", "ref", "path"}

// columnNames is the list of names a warning offers.
const columnNames = "alias, project, version, ref, path"

// ParseColumns turns the columns setting into columns. Names are matched
// case-insensitively, keep the user's order and a repeated name counts once. An
// absent setting (nil) and an empty list are the same thing, the default columns
// without a warning: the tool writes `columns: []` into config.yaml so the key is
// visible, and that must not read as a mistake. A name that is not a column gives
// the default columns and one warning, so a typo never blocks a jump (D-25
// spirit); the warning quotes the user's text, so it is sanitised (T-02-13).
func ParseColumns(raw []string) ([]Column, []string) {
	const key = "addons.repo.settings.columns: "
	if len(raw) == 0 {
		return slices.Clone(AllColumns), nil
	}
	var cols []Column
	for _, name := range raw {
		c := Column(strings.ToLower(strings.TrimSpace(name)))
		if !slices.Contains(AllColumns, c) {
			return slices.Clone(AllColumns), []string{matcher.Sanitize(fmt.Sprintf("%sunknown column %s (use %s), using the default", key, name, columnNames))}
		}
		if !slices.Contains(cols, c) {
			cols = append(cols, c)
		}
	}
	return cols, nil
}

// HeaderFor is the header line of the given columns.
func HeaderFor(cols []Column) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = string(c)
	}
	return out
}

// CellsFor are the display cells of p for the given columns, in their order.
func CellsFor(p Profile, home string, cols []Column) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		switch c {
		case "alias":
			out[i] = p.Alias
		case "project":
			out[i] = p.Project
		case "version":
			out[i] = p.Version
		case "ref":
			out[i] = p.Ref
		case "path":
			out[i] = CollapseHome(p.Path(home), home)
		}
	}
	return out
}

// Header names every column, in the D-12 display order. The export bundle's view
// keeps this full set: a bundle is not a display preference.
var Header = HeaderFor(AllColumns)

// Cells are the display cells of p for every column, matching Header.
func Cells(p Profile, home string) []string { return CellsFor(p, home, AllColumns) }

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
