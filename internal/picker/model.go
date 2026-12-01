package picker

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// Options are the display settings the core takes from config.yaml's `ui:`
// section (D-22, D-23). The zero value is not usable; start from DefaultOptions.
// Colours are an ANSI number or #rrggbb, or "" for the theme's own colour.
type Options struct {
	MaxRows      int // rows of items per frame, still capped by the terminal height
	Fullscreen   bool
	PromptBottom bool
	Cursor       string // glyph of the cursor row's gutter
	Accent       string // cursor glyph colour
	Match        string // matched characters colour
	Selected     string // cursor row text colour
	Mono         bool   // no colours at all: bold, underline and reverse only
	HighContrast bool
	ASCII        bool // the ASCII symbol set (ui.symbols, D-24): section rules and hints in ASCII only
}

// DefaultOptions is the built-in look: ten rows inline, prompt on top, a "▸"
// cursor, pink (212) accent and match, the default theme.
func DefaultOptions() Options {
	return Options{MaxRows: protocol.PickVisibleRows, Cursor: "▸"}
}

// styles is the resolved look of one Model. They are plain lipgloss styles: the
// program's colour profile (taken from the terminal fd) downsamples or strips
// them, so NO_COLOR and 16-colour terminals keep working (NO_COLOR wins over
// every theme and colour). Highlight is bold so it survives a profile with no
// colour.
type styles struct {
	match    lipgloss.Style // matched characters of a row
	matchSel lipgloss.Style // matched characters of the cursor row
	cursor   lipgloss.Style // the cursor glyph
	selected lipgloss.Style // text of the cursor row
	faint    lipgloss.Style
	title    lipgloss.Style // the request's title line
	plain    lipgloss.Style
}

// newStyles resolves o: the theme gives the base look, and custom colours
// replace the theme's colours (not in mono, which has none).
func newStyles(o Options) styles {
	pick := func(custom, def string) string {
		if custom != "" {
			return custom
		}
		return def
	}
	st := styles{faint: lipgloss.NewStyle().Faint(true), title: lipgloss.NewStyle().Faint(true).Bold(true), plain: lipgloss.NewStyle()}
	switch {
	case o.Mono:
		st.match = lipgloss.NewStyle().Bold(true).Underline(true)
		st.cursor = lipgloss.NewStyle().Bold(true)
		st.selected = lipgloss.NewStyle().Reverse(true)
		st.matchSel = st.match.Reverse(true)
	case o.HighContrast:
		accent, match := pick(o.Accent, "15"), pick(o.Match, "11")
		st.match = lipgloss.NewStyle().Bold(true).Underline(true).Foreground(lipgloss.Color(match))
		st.cursor = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(accent))
		st.selected = lipgloss.NewStyle().Bold(true).Reverse(true)
		if o.Selected != "" {
			st.selected = st.selected.Foreground(lipgloss.Color(o.Selected))
		}
		st.matchSel = st.match.Reverse(true)
	default:
		accent, match := pick(o.Accent, "212"), pick(o.Match, "212")
		st.match = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(match))
		st.cursor = lipgloss.NewStyle().Foreground(lipgloss.Color(accent))
		st.selected = lipgloss.NewStyle()
		if o.Selected != "" {
			st.selected = st.selected.Foreground(lipgloss.Color(o.Selected))
		}
		st.matchSel = st.match
	}
	return st
}

// hit is one visible row: an index into the request's items and the matched rune
// offsets into that item's joined haystack.
type hit struct {
	index     int
	positions []int
}

// Kinds of drawn line in the scrolling window.
const (
	lineItem   = iota // one row of m.shown
	lineTitle         // a section's `── title ──` line
	lineHeader        // a section's own header
)

// line is one drawn line of the scrolling window: an item row (row indexes
// m.shown), or a section's title or header line.
type line struct {
	kind    int
	section int
	row     int
}

// Model is the Bubble Tea v2 model of the picker. It is a value type: Update
// returns the next Model, and no slice is shared between a Model and its
// successor in a way that a later Update mutates.
//
// The query is a plain string without a cursor of its own (research C1): Left
// and Right never moved inside it, so they are free to jump between sections
// together with Tab and Shift-Tab (D-13).
type Model struct {
	req       protocol.PickRequest
	sections  []protocol.PickSection // Normalize(req): one untitled section for a flat request
	sectioned bool                   // the request has Sections (titles and per-section headers are drawn)
	items     []protocol.PickItem    // every section's items, in request order
	sectionOf []int                  // per item: the index of its section
	hays      []string               // per item: matcher.Join(item.Search)
	widths    [][]int                // per section, per column: widest of the header and every item
	query     string
	noMatch   string // the pre-filled query that matched nothing, shown as a note until the user edits
	shown     []hit
	lines     []line // the scrolling window's lines for shown (see layout)
	lineOf    []int  // per row of shown: its index in lines
	cursor    int    // index into shown
	offset    int    // first drawn line of lines
	width     int    // terminal width in cells, 0 until known
	height    int    // terminal height in rows, 0 until known
	opts      Options
	st        styles

	done      bool
	cancelled bool
	chosen    string
}

// New builds the model for req with the built-in look (DefaultOptions).
func New(req protocol.PickRequest) Model { return NewWith(req, DefaultOptions()) }

// NewWith builds the model for req drawn with o. The request is sanitised again
// here, so no caller can draw a control character by forgetting to; Sanitized is
// idempotent. Out-of-range options fall back to their defaults, and the cursor
// glyph is sanitised too.
func NewWith(req protocol.PickRequest, o Options) Model {
	req = Sanitized(req)
	def := DefaultOptions()
	if o.MaxRows <= 0 {
		o.MaxRows = def.MaxRows
	}
	if !validCursor(o.Cursor) {
		o.Cursor = def.Cursor
		if o.ASCII {
			o.Cursor = ">"
		}
	}
	m := Model{req: req, query: req.Query, opts: o, st: newStyles(o)}
	m.sections = Normalize(req)
	m.sectioned = len(req.Sections) > 0
	m.widths = make([][]int, len(m.sections))
	// One flat haystack over every section (sectionOf maps an item back), so one
	// matcher.Find ranks them all.
	for s, sec := range m.sections {
		w := make([]int, len(sec.Header))
		for i, h := range sec.Header {
			w[i] = lipgloss.Width(h)
		}
		for _, it := range sec.Items {
			for i, c := range it.Cells {
				if i < len(w) {
					w[i] = max(w[i], lipgloss.Width(c))
				}
			}
			m.items = append(m.items, it)
			m.sectionOf = append(m.sectionOf, s)
			m.hays = append(m.hays, matcher.Join(it.Search))
		}
		m.widths[s] = w
	}
	m = m.refilter()
	if len(m.shown) == 0 && m.query != "" {
		// D-04: a pre-filled name that matches nothing opens over every candidate,
		// as WritePlain lists them, and says so; the query starts empty.
		m.noMatch, m.query = m.query, ""
		m = m.refilter()
	}
	return m
}

// noteWidth is the widest the no-match note may be, in cells.
const noteWidth = 80

// noMatchNote is the line shown when the pre-filled query q matched nothing:
// `no match for "<q>"`, the query cut short so the line fits noteWidth.
func noMatchNote(q string) string {
	const head, tail = "no match for \"", "\""
	room := noteWidth - lipgloss.Width(head+tail)
	return head + ansi.Truncate(q, room, "...") + tail
}

// Result is the chosen id, or cancelled when the user pressed Esc or Ctrl-C. An
// id of "" with cancelled false means nothing was chosen.
func (m Model) Result() (id string, cancelled bool) { return m.chosen, m.cancelled }

// refilter recomputes the visible rows for the current query and resets the
// cursor and window. A blank query shows every item in request order (D-12: the
// add-on's recency order); otherwise the matcher ranks, and equal scores keep the
// request order because matcher.Find is stable. In a sectioned request the hits
// are then grouped by section, rank order kept inside a section and sections in
// request order, and a section with no hit is not drawn at all (D-14).
func (m Model) refilter() Model {
	found := matcher.Find(m.query, m.hays)
	if m.sectioned {
		slices.SortStableFunc(found, func(a, b matcher.Match) int {
			return cmp.Compare(m.sectionOf[a.Index], m.sectionOf[b.Index])
		})
	}
	m.shown = make([]hit, len(found))
	for i, f := range found {
		m.shown[i] = hit{index: f.Index, positions: f.Positions}
	}
	m.lines, m.lineOf = m.layout()
	m.cursor, m.offset = 0, 0
	return m.scroll()
}

// layout lays out the scrolling window for m.shown. A flat request has one line
// per row (its header stays above the window, as before sections existed); a
// sectioned one has, for each section with a hit, its title line (when it has a
// title), its header, then its rows. lineOf maps a row of m.shown to its line.
func (m Model) layout() (lines []line, lineOf []int) {
	lines = make([]line, 0, len(m.shown)+2*len(m.sections))
	lineOf = make([]int, len(m.shown))
	prev := -1
	for row, h := range m.shown {
		s := m.sectionOf[h.index]
		if m.sectioned && s != prev {
			if m.sections[s].Title != "" {
				lines = append(lines, line{kind: lineTitle, section: s})
			}
			lines = append(lines, line{kind: lineHeader, section: s})
			prev = s
		}
		lineOf[row] = len(lines)
		lines = append(lines, line{kind: lineItem, section: s, row: row})
	}
	return lines, lineOf
}

// visibleRows is how many lines of the scrolling window one frame draws: at most
// Options.MaxRows, fewer on a short terminal, never fewer than one. For a flat
// request these are item rows, and the prompt, the header and the footer take
// three lines of the terminal (the title a fourth when the request has one). For
// a sectioned request the section titles and headers are lines of the window
// themselves, so only the prompt and the footer (and the title) are chrome.
func (m Model) visibleRows() int {
	n := m.opts.MaxRows
	if m.height > 0 {
		chrome := m.chrome()
		if m.showNote() {
			chrome++
		}
		n = min(n, max(m.height-chrome, 1))
	}
	return n
}

// chrome is the number of terminal lines a frame draws besides the scrolling
// window and the no-match note (see visibleRows).
func (m Model) chrome() int {
	chrome := 3
	if m.sectioned {
		chrome = 2
	}
	if m.req.Title != "" {
		chrome++
	}
	return chrome
}

// showNote reports whether the no-match note is drawn: there is one, and the
// terminal (when its height is known) has room for it besides the chrome and at
// least one window line; on a shorter terminal the rows win.
func (m Model) showNote() bool {
	return m.noMatch != "" && (m.height == 0 || m.height-m.chrome() > 1)
}

// sectionStarts are the rows of m.shown where a drawn section begins; a flat
// request (or a sectioned one with a single visible section) has just [0].
func (m Model) sectionStarts() []int {
	var out []int
	for i, h := range m.shown {
		if i == 0 || m.sectionOf[h.index] != m.sectionOf[m.shown[i-1].index] {
			out = append(out, i)
		}
	}
	return out
}

// jumpSection moves the cursor to the first row of the next (dir +1) or previous
// (dir -1) visible section, wrapping around. With fewer than two visible
// sections it does nothing (D-13).
func (m Model) jumpSection(dir int) Model {
	starts := m.sectionStarts()
	if len(starts) < 2 {
		return m
	}
	cur := 0
	for i, st := range starts {
		if st <= m.cursor {
			cur = i
		}
	}
	m.cursor = starts[(cur+dir+len(starts))%len(starts)]
	return m.scroll()
}

func (m Model) move(delta int) Model {
	if len(m.shown) == 0 {
		return m
	}
	m.cursor = min(max(m.cursor+delta, 0), len(m.shown)-1)
	return m.scroll()
}

// scroll keeps the cursor row inside the visible window, counting drawn lines
// (research Pitfall 2). When the cursor is on the first row of a section, the
// window starts no lower than that section's title line, so its title and header
// come into view with it, as far as the window is tall enough: the cursor row
// itself always wins. A window that starts inside a section has that section's
// title and header pinned above it (see pinned), and they take lines of the
// window, so the offset moves down until the cursor row fits below them.
func (m Model) scroll() Model {
	if len(m.shown) == 0 {
		m.offset = 0
		return m
	}
	vis := m.visibleRows()
	cur := m.lineOf[m.cursor]
	top := cur
	for top > 0 && m.lines[top-1].kind != lineItem {
		top--
	}
	if top < m.offset {
		m.offset = max(top, cur-vis+1)
	}
	if cur >= m.offset+vis {
		m.offset = cur - vis + 1
	}
	m.offset = max(m.offset, 0)
	// Ends by offset == cur at the latest: pinned leaves at least one line.
	for cur >= m.offset+vis-len(m.pinned(m.offset, vis)) {
		m.offset++
	}
	return m
}

// pinned are the lines drawn above a window of room lines that starts at line
// offset (C-WR-02): when the window starts inside a section, that section's
// title (if it has one and the window starts below it) and its header (if the
// window starts on a row), so the kind and the columns of every drawn row stay
// named however far the user scrolls (D-12). They never take the last line of
// the window, which belongs to the cursor row: with room for one pinned line the
// title is kept, being what tells the sections apart. A flat request pins
// nothing; its header is chrome.
func (m Model) pinned(offset, room int) []line {
	if !m.sectioned || offset <= 0 || offset >= len(m.lines) {
		return nil
	}
	ln := m.lines[offset]
	var out []line
	if ln.kind != lineTitle && m.sections[ln.section].Title != "" {
		out = append(out, line{kind: lineTitle, section: ln.section})
	}
	if ln.kind == lineItem {
		out = append(out, line{kind: lineHeader, section: ln.section})
	}
	return out[:min(len(out), max(room-1, 0))]
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m.scroll(), nil
	case tea.PasteMsg:
		text := strings.NewReplacer("\r", "", "\n", " ").Replace(msg.Content)
		return m.typeText(text), nil
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

// key handles the D-14 keys (amended in Phase 03.1, FB-12): Enter selects, Esc
// and Ctrl-C cancel, Up/Ctrl-P/Ctrl-K move up, Down/Ctrl-N/Ctrl-J move down,
// Backspace and printable text edit the filter. Tab and Right jump to the next
// section, Shift-Tab and Left to the previous one (Phase 04.4, D-13). Ctrl-C arrives as a key, not
// SIGINT, because the terminal is in raw mode. Ctrl-J moves down (this amends
// 02-14, where it selected). An Enter typed ahead while the terminal was still
// cooked can be queued as LF (zsh's line editor keeps ICRNL on at the prompt);
// pendingReader in picker.go turns exactly those already-queued LF bytes into
// CR, so only an LF typed after raw mode reaches the model as ctrl+j.
func (m Model) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		if len(m.shown) == 0 {
			return m, nil
		}
		m.chosen = m.items[m.shown[m.cursor].index].ID
		m.done = true
		return m, tea.Quit
	case "esc", "ctrl+c":
		m.cancelled = true
		m.done = true
		return m, tea.Quit
	case "ctrl+z":
		// Ignored on purpose. Raw mode turns ISIG off, so Ctrl-Z arrives here as a
		// key; returning tea.Suspend would stop core run, the add-on and the picker
		// together (they share the shell job's process group), and the generated
		// shell function cannot apply the jump after `fg` (bash and fish carry on
		// with the function and delete its directive file, zsh runs the rest in a
		// subshell). See docs/dev/architecture.md, "The picker".
		return m, nil
	case "up", "ctrl+p", "ctrl+k":
		return m.move(-1), nil
	case "down", "ctrl+n", "ctrl+j":
		return m.move(1), nil
	case "tab", "right":
		return m.jumpSection(+1), nil
	case "shift+tab", "left":
		return m.jumpSection(-1), nil
	case "backspace":
		if m.query == "" {
			return m, nil
		}
		_, size := utf8.DecodeLastRuneInString(m.query)
		m.query = m.query[:len(m.query)-size]
		m.noMatch = ""
		return m.refilter(), nil
	}
	if msg.Text != "" && msg.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
		return m.typeText(msg.Text), nil
	}
	return m, nil
}

func (m Model) typeText(text string) Model {
	text = matcher.Sanitize(text)
	if text == "" {
		return m
	}
	m.query += text
	m.noMatch = ""
	return m.refilter()
}

// View implements tea.Model. Once the picker is done the view is empty, so the
// renderer erases the inline frame on exit.
func (m Model) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	prompt := m.req.Prompt
	if prompt == "" {
		prompt = "> "
	}
	promptLine := prompt + m.query
	lead := strings.Repeat(" ", m.gutterWidth()+1)
	var out []string
	// The title (D-04, T-03.2-43) is its own faint line above everything else,
	// sanitised with the rest of the request; it is never a row or in the filter.
	if m.req.Title != "" {
		out = append(out, m.st.title.Render(m.req.Title))
	}
	// A pre-filled name that matched nothing (D-04) is named on a faint line of
	// its own until the user edits the query (and when the terminal has room).
	if m.showNote() {
		out = append(out, m.st.faint.Render(noMatchNote(m.noMatch)))
	}
	if !m.opts.PromptBottom {
		out = append(out, promptLine)
	}

	head := func(s int) string {
		h := m.sections[s].Header
		cells := make([]string, len(h))
		for i, c := range h {
			cells[i] = m.st.faint.Render(c)
		}
		return lead + m.joinCells(m.widths[s], cells, h)
	}
	if !m.sectioned {
		out = append(out, head(0))
	}

	// The window: item rows and, in a sectioned request, each visible section's
	// title line and its own header before its rows (D-12). A window that starts
	// inside a section has that section's title and header pinned on top.
	draw := func(ln line) {
		switch ln.kind {
		case lineTitle:
			out = append(out, m.st.title.Render(sectionLine(m.sections[ln.section].Title, m.opts.ASCII)))
		case lineHeader:
			out = append(out, head(ln.section))
		default:
			out = append(out, m.row(ln.row))
		}
	}
	vis := m.visibleRows()
	pin := m.pinned(m.offset, vis)
	for _, ln := range pin {
		draw(ln)
	}
	end := min(m.offset+vis-len(pin), len(m.lines))
	for _, ln := range m.lines[min(m.offset, end):end] {
		draw(ln)
	}
	// The footer counts the rows, and names the section keys only while more than
	// one section is visible (D-13).
	foot := fmt.Sprintf("%d/%d", len(m.shown), len(m.items))
	if len(m.sectionStarts()) > 1 {
		foot += "  " + sectionHint(m.opts.ASCII)
	}
	out = append(out, lead+m.st.faint.Render(foot))
	if m.opts.PromptBottom {
		out = append(out, promptLine)
	}

	if m.width > 0 {
		for i, line := range out {
			out[i] = ansi.Truncate(line, m.width, "")
		}
	}
	v := tea.NewView(strings.Join(out, "\n"))
	v.AltScreen = m.opts.Fullscreen
	return v
}

// validCursor reports whether c is one grapheme of 1 or 2 cells with no control
// character: the config layer checks the same rule, and the picker re-checks it
// so no caller can draw an escape sequence or misalign the rows by passing a
// bad glyph (idempotent defence, like Sanitized).
func validCursor(c string) bool {
	if c == "" || matcher.Sanitize(c) != c {
		return false
	}
	cluster, w := ansi.FirstGraphemeCluster(c, ansi.GraphemeWidth)
	return cluster == c && w >= 1 && w <= 2
}

// gutterWidth is the width of the cursor column: the cursor glyph's width, at
// least one cell. Rows without the cursor are padded to it.
func (m Model) gutterWidth() int { return max(lipgloss.Width(m.opts.Cursor), 1) }

// joinCells pads each rendered cell to its column width in widths (measured on
// the plain text), joins them with two spaces and leaves the last column
// unpadded.
func (m Model) joinCells(widths []int, rendered, plain []string) string {
	var b strings.Builder
	for i, r := range rendered {
		if i > 0 {
			b.WriteString("  ")
		}
		b.WriteString(r)
		if i < len(rendered)-1 && i < len(widths) && i < len(plain) {
			b.WriteString(strings.Repeat(" ", max(0, widths[i]-lipgloss.Width(plain[i]))))
		}
	}
	return b.String()
}

// row renders visible row number row of m.shown: a two-cell gutter (the cursor
// mark, else the item's own mark, else blank), then the highlighted cells.
func (m Model) row(row int) string {
	h := m.shown[row]
	it := m.items[h.index]
	base, matchStyle := m.st.plain, m.st.match
	if row == m.cursor {
		base, matchStyle = m.st.selected, m.st.matchSel
	}
	if it.Tone == protocol.ToneDanger && row != m.cursor {
		// Red through the lipgloss style, so the colour profile (NO_COLOR, a
		// terminal without colour) strips it like every other colour.
		base = base.Foreground(lipgloss.Red)
	}
	if it.Dim {
		base = base.Faint(true)
	}

	gutter := strings.Repeat(" ", m.gutterWidth())
	switch {
	case row == m.cursor:
		gutter = m.st.cursor.Render(m.opts.Cursor)
	case it.Mark != "":
		gutter = base.Render(it.Mark) + strings.Repeat(" ", max(0, m.gutterWidth()-lipgloss.Width(it.Mark)))
	}

	marked := cellHighlights(it.Cells, it.Search, h.positions)
	cells := make([]string, len(it.Cells))
	for i, c := range it.Cells {
		if len(marked[i]) > 0 {
			cells[i] = lipgloss.StyleRunes(c, marked[i], matchStyle, base)
		} else {
			cells[i] = base.Render(c)
		}
	}
	return gutter + " " + m.joinCells(m.widths[m.sectionOf[h.index]], cells, it.Cells)
}

// cellHighlights maps matched rune offsets in the joined haystack back to the
// cells that display them. Each non-empty search part is shown by the first
// unclaimed cell that equals it, or else ends with it (the path cell ends with
// the directory name); offsets that fall on a part's separator or on a part no
// cell shows are dropped.
func cellHighlights(cells, search []string, positions []int) [][]int {
	out := make([][]int, len(cells))
	if len(positions) == 0 {
		return out
	}
	claimed := make([]bool, len(cells))
	off := 0
	for _, part := range search {
		part = matcher.Sanitize(part)
		if part == "" {
			continue
		}
		n := utf8.RuneCountInString(part)
		cell, shift := -1, 0
		for j, c := range cells {
			if !claimed[j] && c == part {
				cell = j
				break
			}
		}
		if cell < 0 {
			for j, c := range cells {
				if !claimed[j] && strings.HasSuffix(c, part) {
					cell, shift = j, utf8.RuneCountInString(c)-n
					break
				}
			}
		}
		if cell >= 0 {
			claimed[cell] = true
			for _, p := range positions {
				if p >= off && p < off+n {
					out[cell] = append(out[cell], p-off+shift)
				}
			}
		}
		off += n + 1
	}
	return out
}
