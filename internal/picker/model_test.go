package picker

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"my-workspace/pkg/protocol"
)

var (
	keyEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	keyEsc   = tea.KeyPressMsg{Code: tea.KeyEscape}
	keyBksp  = tea.KeyPressMsg{Code: tea.KeyBackspace}
	keyUp    = tea.KeyPressMsg{Code: tea.KeyUp}
	keyDown  = tea.KeyPressMsg{Code: tea.KeyDown}
	keyCtrlC = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	keyCtrlN = tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}
	keyCtrlP = tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
	keyCtrlJ = tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}
	keyCtrlK = tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}
	keyCtrlZ = tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}
)

var header = []string{"alias", "project", "version", "ref", "path"}

// item builds a row the way the repo add-on does: alias, project, version, ref
// and a path that ends with the directory name; the haystack is alias, project,
// version and directory.
func item(id, alias, project, version, dir string) protocol.PickItem {
	return protocol.PickItem{
		ID:     id,
		Cells:  []string{alias, project, version, "release/" + version, "~/work/" + dir},
		Search: []string{alias, project, version, dir},
	}
}

// threeProfiles is the approved mock's data: p710 and p72 exist, old does not.
func threeProfiles() protocol.PickRequest {
	old := item("old", "old", "prod", "6.9", "prod-6.9")
	old.Dim, old.Mark = true, "✗"
	return protocol.PickRequest{Header: header, Items: []protocol.PickItem{
		item("p710", "p710", "prod", "7.10", "p710"),
		item("p72", "p72", "prod", "7.2", "prod-7.2"),
		old,
	}}
}

func send(t *testing.T, m Model, msgs ...tea.Msg) Model {
	t.Helper()
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		var ok bool
		if m, ok = next.(Model); !ok {
			t.Fatalf("Update returned %T, want picker.Model", next)
		}
	}
	return m
}

func typed(s string) []tea.Msg {
	var out []tea.Msg
	for _, r := range s {
		out = append(out, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return out
}

func resize(w, h int) tea.Msg { return tea.WindowSizeMsg{Width: w, Height: h} }

// lines is the view with escape sequences removed, one entry per screen line.
func lines(m Model) []string { return strings.Split(ansi.Strip(m.View().Content), "\n") }

// rows are the item lines: everything between the header and the footer.
func rows(m Model) []string {
	l := lines(m)
	return l[2 : len(l)-1]
}

func footer(m Model) string {
	l := lines(m)
	return strings.TrimSpace(l[len(l)-1])
}

func prompt(m Model) string { return lines(m)[0] }

func cursorRow(t *testing.T, m Model) string {
	t.Helper()
	var found []string
	for _, r := range rows(m) {
		if strings.HasPrefix(r, "▸") {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want exactly one cursor row, got %d in:\n%s", len(found), strings.Join(lines(m), "\n"))
	}
	return found[0]
}

func chosen(t *testing.T, m Model) string {
	t.Helper()
	m = send(t, m, keyEnter)
	id, cancelled := m.Result()
	if cancelled {
		t.Fatal("Enter cancelled")
	}
	return id
}

// highlighted returns the characters of a rendered line that are drawn bold,
// which is how matches are marked.
func highlighted(raw string) string {
	var out strings.Builder
	bold := false
	for i := 0; i < len(raw); {
		if raw[i] == 0x1b && i+1 < len(raw) && raw[i+1] == '[' {
			j := i + 2
			for j < len(raw) && (raw[j] < 0x40 || raw[j] > 0x7e) {
				j++
			}
			if j < len(raw) && raw[j] == 'm' {
				params := strings.Split(raw[i+2:j], ";")
				if raw[i+2:j] == "" {
					bold = false
				}
				for _, p := range params {
					switch p {
					case "0", "22":
						bold = false
					case "1":
						bold = true
					}
				}
			}
			i = j + 1
			continue
		}
		if bold {
			out.WriteByte(raw[i])
		}
		i++
	}
	return out.String()
}

func TestFilter(t *testing.T) {
	m := New(threeProfiles())
	if got := footer(m); got != "3/3" {
		t.Fatalf("footer before typing = %q, want 3/3", got)
	}
	m = send(t, m, typed("7.1")...)
	if got := footer(m); got != "1/3" {
		t.Fatalf("footer after 7.1 = %q, want 1/3\n%s", got, strings.Join(lines(m), "\n"))
	}
	if r := rows(m); len(r) != 1 || !strings.Contains(r[0], "p710") {
		t.Fatalf("rows after 7.1 = %q, want the prod 7.10 row only", r)
	}
	if got := prompt(m); got != "> 7.1" {
		t.Fatalf("prompt = %q, want %q", got, "> 7.1")
	}
	m = send(t, m, keyBksp, keyBksp, keyBksp)
	if got := footer(m); got != "3/3" {
		t.Fatalf("footer after Backspace = %q, want 3/3", got)
	}
	// Backspace on an empty query is a no-op.
	m = send(t, m, keyBksp)
	if got := footer(m); got != "3/3" {
		t.Fatalf("footer after Backspace on empty = %q, want 3/3", got)
	}
	m = send(t, m, typed("zzz")...)
	if got := footer(m); got != "0/3" {
		t.Fatalf("footer after a miss = %q, want 0/3", got)
	}
	m = send(t, m, keyEnter)
	if id, cancelled := m.Result(); id != "" || cancelled {
		t.Fatalf("Enter on zero matches: Result = (%q, %v), want (\"\", false)", id, cancelled)
	}
	if strings.TrimSpace(m.View().Content) == "" {
		t.Fatal("Enter on zero matches ended the picker")
	}
}

func TestKeys(t *testing.T) {
	m := New(threeProfiles())
	if !strings.Contains(cursorRow(t, m), "p710") {
		t.Fatalf("cursor starts on %q, want the first row", cursorRow(t, m))
	}
	for _, down := range []tea.KeyPressMsg{keyDown, keyCtrlN} {
		if got := chosen(t, send(t, m, down)); got != "p72" {
			t.Errorf("%s then Enter chose %q, want p72", down.String(), got)
		}
	}
	for _, up := range []tea.KeyPressMsg{keyUp, keyCtrlP} {
		if got := chosen(t, send(t, m, keyDown, keyDown, up)); got != "p72" {
			t.Errorf("down down %s then Enter chose %q, want p72", up.String(), got)
		}
	}
	// Moves clamp at both ends.
	if got := chosen(t, send(t, m, keyUp, keyCtrlP)); got != "p710" {
		t.Errorf("up past the top chose %q, want p710", got)
	}
	if got := chosen(t, send(t, m, keyDown, keyDown, keyDown, keyCtrlN, keyCtrlN)); got != "old" {
		t.Errorf("down past the bottom chose %q, want old", got)
	}

	// D-14 (Phase 03.1): Ctrl-J moves down and Ctrl-K moves up; neither selects.
	j := send(t, m, keyCtrlN, keyCtrlJ)
	if id, cancelled := j.Result(); id != "" || cancelled || j.done {
		t.Errorf("ctrl+n, ctrl+j: Result = (%q, %v), done %v, want the picker open", id, cancelled, j.done)
	}
	if got := chosen(t, j); got != "old" {
		t.Errorf("ctrl+n, ctrl+j then Enter chose %q, want old (the third row)", got)
	}
	empty := send(t, m, typed("zzzz")...)
	e := send(t, empty, keyEnter)
	if id, cancelled := e.Result(); id != "" || cancelled || e.done {
		t.Errorf("Enter with no rows shown: Result = (%q, %v), done %v, want the picker open", id, cancelled, e.done)
	}

	// Ctrl-K moves back up and leaves the filter text alone.
	k := send(t, m, typed("p")...)
	k = send(t, k, keyCtrlN, keyCtrlN)
	third := cursorRow(t, k)
	k = send(t, k, keyCtrlK)
	if got := prompt(k); got != "> p" {
		t.Errorf("prompt after ctrl+k = %q, want %q", got, "> p")
	}
	if got := cursorRow(t, k); got == third || !strings.Contains(got, "p72") {
		t.Errorf("cursor row after ctrl+k = %q, want the second row (p72), was %q", got, third)
	}
	if got := chosen(t, k); got != "p72" {
		t.Errorf("ctrl+k then Enter chose %q, want p72", got)
	}

	// Ctrl-Z is ignored on purpose: a nil command, so neither tea.Suspend nor tea.Quit.
	z := send(t, m, typed("p")...)
	z = send(t, z, keyCtrlN)
	before, promptBefore := cursorRow(t, z), prompt(z)
	next, cmd := z.Update(keyCtrlZ)
	if cmd != nil {
		t.Errorf("ctrl+z returned a command, want nil (no suspend, no quit)")
	}
	zm, ok := next.(Model)
	if !ok {
		t.Fatalf("Update returned %T, want picker.Model", next)
	}
	if id, cancelled := zm.Result(); id != "" || cancelled {
		t.Errorf("ctrl+z: Result = (%q, %v), want (\"\", false)", id, cancelled)
	}
	if prompt(zm) != promptBefore || cursorRow(t, zm) != before {
		t.Errorf("ctrl+z changed the picker: prompt %q cursor %q, want %q %q", prompt(zm), cursorRow(t, zm), promptBefore, before)
	}
	if zm.View().Content == "" {
		t.Errorf("View is empty after ctrl+z, want the picker still drawn")
	}
	if got := chosen(t, zm); got != "p72" {
		t.Errorf("Enter after ctrl+z chose %q, want p72", got)
	}

	for _, cancel := range []tea.KeyPressMsg{keyEsc, keyCtrlC} {
		c := send(t, m, cancel)
		if id, cancelled := c.Result(); !cancelled || id != "" {
			t.Errorf("%s: Result = (%q, %v), want cancelled", cancel.String(), id, cancelled)
		}
	}
}

func TestInitialQuery(t *testing.T) {
	req := threeProfiles()
	req.Query = "p72"
	m := New(req)
	if got := prompt(m); got != "> p72" {
		t.Fatalf("prompt = %q, want %q", got, "> p72")
	}
	if r := rows(m); len(r) != 1 || !strings.Contains(r[0], "prod-7.2") {
		t.Fatalf("rows = %q, want the p72 row only", r)
	}
	if got := footer(m); got != "1/3" {
		t.Fatalf("footer = %q, want 1/3", got)
	}
	if got := chosen(t, m); got != "p72" {
		t.Fatalf("Enter chose %q, want p72", got)
	}
	req.Query, req.Prompt = "", "pick: "
	if got := prompt(New(req)); got != "pick: " {
		t.Fatalf("custom prompt = %q, want %q", got, "pick: ")
	}
}

func TestLayout(t *testing.T) {
	m := New(threeProfiles())
	// Column starts: gutter of two cells, then each column padded to the widest
	// cell of the header and all items, two spaces apart, last column unpadded.
	widths := make([]int, len(header))
	for i, h := range header {
		widths[i] = len(h)
	}
	for _, it := range m.req.Items {
		for i, c := range it.Cells {
			widths[i] = max(widths[i], len(c))
		}
	}
	offsets := make([]int, len(header))
	off := 2
	for i := range header {
		offsets[i] = off
		off += widths[i] + 2
	}
	check := func(label, line string, cells []string) {
		t.Helper()
		r := []rune(line)
		for i, c := range cells {
			if offsets[i] > len(r) || !strings.HasPrefix(string(r[offsets[i]:]), c) {
				t.Errorf("%s: column %d does not start at cell offset %d: %q", label, i, offsets[i], line)
			}
		}
	}
	l := lines(m)
	check("header", l[1], header)
	for i, it := range m.req.Items {
		check(it.ID, l[2+i], it.Cells)
	}
	if !strings.HasPrefix(l[2], "▸ ") {
		t.Errorf("cursor row = %q, want it to start with ▸", l[2])
	}
	if !strings.HasPrefix(l[3], "  ") {
		t.Errorf("plain row = %q, want a blank gutter", l[3])
	}
	if !strings.HasPrefix(l[4], "✗ ") {
		t.Errorf("missing-directory row = %q, want it to start with ✗", l[4])
	}
	if got := footer(m); got != "3/3" {
		t.Errorf("footer = %q, want 3/3", got)
	}
	// The cursor mark replaces a row's own mark.
	onOld := send(t, m, keyDown, keyDown)
	if !strings.HasPrefix(cursorRow(t, onOld), "▸ ") {
		t.Errorf("cursor row on the missing entry = %q", cursorRow(t, onOld))
	}
	// A missing row is drawn faint, and only that row.
	raw := strings.Split(m.View().Content, "\n")
	if !strings.Contains(raw[4], "\x1b[2m") && !strings.Contains(raw[4], ";2m") && !strings.Contains(raw[4], "\x1b[2;") {
		t.Errorf("missing-directory row is not faint: %q", raw[4])
	}
	if strings.Contains(raw[3], "\x1b[2m") {
		t.Errorf("plain row is faint: %q", raw[3])
	}
}

func TestLayoutWindow(t *testing.T) {
	var items []protocol.PickItem
	for i := range 15 {
		items = append(items, item(fmt.Sprintf("i%02d", i), fmt.Sprintf("i%02d", i), "prod", "1."+fmt.Sprint(i), "d"+fmt.Sprint(i)))
	}
	m := New(protocol.PickRequest{Header: header, Items: items})
	m = send(t, m, resize(120, 40))
	if got := len(rows(m)); got != 10 {
		t.Fatalf("rows with 15 items and height 40 = %d, want 10", got)
	}
	if got := footer(m); got != "15/15" {
		t.Fatalf("footer = %q, want 15/15", got)
	}
	scrolled := m
	for range 12 {
		scrolled = send(t, scrolled, keyDown)
	}
	r := rows(scrolled)
	if len(r) != 10 {
		t.Fatalf("rows after scrolling = %d, want 10", len(r))
	}
	if !strings.Contains(cursorRow(t, scrolled), "i12") {
		t.Errorf("cursor row after 12 downs = %q, want i12", cursorRow(t, scrolled))
	}
	if strings.Contains(strings.Join(r, "\n"), "i00 ") {
		t.Errorf("row i00 still visible after scrolling past the window:\n%s", strings.Join(r, "\n"))
	}
	// Scrolling back up brings the first rows back.
	back := scrolled
	for range 12 {
		back = send(t, back, keyUp)
	}
	if !strings.Contains(cursorRow(t, back), "i00") {
		t.Errorf("cursor row after scrolling back = %q, want i00", cursorRow(t, back))
	}
	// A short terminal draws fewer rows: height minus prompt, header and footer.
	short := send(t, m, resize(120, 8))
	if got := len(rows(short)); got != 5 {
		t.Errorf("rows at height 8 = %d, want 5", got)
	}
	// A very short terminal still draws one row.
	if got := len(rows(send(t, m, resize(120, 3)))); got != 1 {
		t.Errorf("rows at height 3 = %d, want 1", got)
	}
}

func TestLayoutWidth(t *testing.T) {
	req := threeProfiles()
	req.Items[0].Cells[4] = "~/a/very/long/path/that/does/not/fit/in/thirty/cells/p710"
	m := send(t, New(req), resize(30, 40))
	for i, line := range strings.Split(m.View().Content, "\n") {
		if w := lipgloss.Width(line); w > 30 {
			t.Errorf("line %d is %d cells wide, want at most 30: %q", i, w, ansi.Strip(line))
		}
	}
	// Wide enough: nothing is clipped.
	wide := send(t, New(req), resize(300, 40))
	if !strings.Contains(strings.Join(rows(wide), "\n"), "does/not/fit") {
		t.Error("a wide terminal clipped the path")
	}
}

func TestHighlight(t *testing.T) {
	req := threeProfiles()
	req.Query = "p72"
	m := New(req)
	raw := strings.Split(m.View().Content, "\n")
	if got := highlighted(raw[2]); got != "p72" {
		t.Errorf("highlighted runes of the p72 row = %q, want %q", got, "p72")
	}
	if got := highlighted(raw[0]) + highlighted(raw[1]); got != "" {
		t.Errorf("prompt and header highlight %q, want nothing", got)
	}

	// Rune offsets: a multi-byte alias in front of the match must not shift it.
	utf := protocol.PickRequest{Header: header, Items: []protocol.PickItem{item("e", "é72", "x", "y", "z")}, Query: "72"}
	raw = strings.Split(New(utf).View().Content, "\n")
	if got := highlighted(raw[2]); got != "72" {
		t.Errorf("non-ASCII alias: highlighted = %q, want %q", got, "72")
	}
	utf.Query = "é72"
	raw = strings.Split(New(utf).View().Content, "\n")
	if got := highlighted(raw[2]); got != "é72" {
		t.Errorf("non-ASCII alias, full match: highlighted = %q, want %q", got, "é72")
	}

	// A match in the directory name highlights the tail of the path cell.
	dir := protocol.PickRequest{Header: header, Items: []protocol.PickItem{item("d", "a", "b", "c", "zzzq")}, Query: "zzq"}
	raw = strings.Split(New(dir).View().Content, "\n")
	if got := highlighted(raw[2]); got != "zzq" {
		t.Errorf("dir-name match: highlighted = %q, want %q", got, "zzq")
	}
	if !strings.Contains(ansi.Strip(raw[2]), "~/work/zzzq") {
		t.Errorf("path cell changed by highlighting: %q", ansi.Strip(raw[2]))
	}
}

func TestDuplicateCells(t *testing.T) {
	a := item("a", "same", "prod", "7.2", "same")
	b := item("b", "same", "prod", "7.2", "same")
	m := New(protocol.PickRequest{Header: header, Items: []protocol.PickItem{a, b}})
	if got := len(rows(m)); got != 2 {
		t.Fatalf("rows = %d, want both duplicates shown", got)
	}
	if got := chosen(t, m); got != "a" {
		t.Errorf("first row chose %q, want a", got)
	}
	if got := chosen(t, send(t, m, keyDown)); got != "b" {
		t.Errorf("second row chose %q, want b", got)
	}
}

func TestOrderTies(t *testing.T) {
	mk := func(id, hay string) protocol.PickItem {
		return protocol.PickItem{ID: id, Cells: []string{id, "", "", "", ""}, Search: []string{hay}}
	}
	req := protocol.PickRequest{Header: header, Items: []protocol.PickItem{
		mk("x", "abc"), mk("w", "axxbxxc"), mk("y", "abc"), mk("z", "abc"),
	}}
	order := func(m Model) string {
		var ids []string
		for _, r := range rows(m) {
			ids = append(ids, strings.Fields(strings.TrimLeft(r, "▸✗ "))[0])
		}
		return strings.Join(ids, "")
	}
	m := New(req)
	if got := order(m); got != "xwyz" {
		t.Errorf("empty query order = %q, want request order xwyz", got)
	}
	m = send(t, m, typed("abc")...)
	got := order(m)
	if !strings.HasPrefix(got, "xyz") || got != "xyzw" {
		t.Errorf("order after typing abc = %q, want the three equal scores in request order first (xyz), then w", got)
	}
	// Removing the query restores the request order.
	m = send(t, m, keyBksp, keyBksp, keyBksp)
	if got := order(m); got != "xwyz" {
		t.Errorf("order after clearing the query = %q, want xwyz", got)
	}
}

func TestValidate(t *testing.T) {
	ok := func() protocol.PickRequest { return threeProfiles() }
	if err := Validate(ok()); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	many := func() protocol.PickRequest {
		r := ok()
		r.Items = nil
		for i := range protocol.PickMaxItems + 1 {
			r.Items = append(r.Items, item(fmt.Sprint("id", i), "a", "b", "c", "d"))
		}
		return r
	}
	atLimit := many()
	atLimit.Items = atLimit.Items[:protocol.PickMaxItems]
	if err := Validate(atLimit); err != nil {
		t.Errorf("exactly %d items rejected: %v", protocol.PickMaxItems, err)
	}
	cases := map[string]func(r *protocol.PickRequest){
		"too many items":     func(r *protocol.PickRequest) { *r = many() },
		"no header":          func(r *protocol.PickRequest) { r.Header = nil },
		"nine columns":       func(r *protocol.PickRequest) { r.Header = make([]string, 9) },
		"short cells":        func(r *protocol.PickRequest) { r.Items[1].Cells = r.Items[1].Cells[:2] },
		"long cells":         func(r *protocol.PickRequest) { r.Items[1].Cells = append(r.Items[1].Cells, "extra") },
		"empty id":           func(r *protocol.PickRequest) { r.Items[0].ID = "" },
		"duplicate id":       func(r *protocol.PickRequest) { r.Items[1].ID = r.Items[0].ID },
		"two-rune mark":      func(r *protocol.PickRequest) { r.Items[0].Mark = "ab" },
		"two-rune wide mark": func(r *protocol.PickRequest) { r.Items[0].Mark = "✗✗" },
		"unknown tone":       func(r *protocol.PickRequest) { r.Items[2].Tone = "loud" },
		"upper-case tone":    func(r *protocol.PickRequest) { r.Items[2].Tone = "DANGER" },
	}
	for name, mutate := range cases {
		r := ok()
		mutate(&r)
		if err := Validate(r); err == nil {
			t.Errorf("%s: Validate accepted the request", name)
		}
	}
	oneCol := protocol.PickRequest{Header: []string{"a"}, Items: []protocol.PickItem{{ID: "1", Cells: []string{"x"}}}}
	if err := Validate(oneCol); err != nil {
		t.Errorf("one column rejected: %v", err)
	}
	eight := protocol.PickRequest{Header: make([]string, 8), Items: []protocol.PickItem{{ID: "1", Cells: make([]string, 8), Mark: "✗"}}}
	if err := Validate(eight); err != nil {
		t.Errorf("eight columns and a one-rune mark rejected: %v", err)
	}
	toned := ok()
	toned.Items[0].Tone = protocol.ToneDanger
	if err := Validate(toned); err != nil {
		t.Errorf("tone %q rejected: %v", protocol.ToneDanger, err)
	}
}

func TestSanitized(t *testing.T) {
	req := threeProfiles()
	req.Header = append([]string(nil), req.Header...) // header is shared by every test
	req.Header[0] = "al\x1b[31mias"
	req.Items[0].Cells[4] = "~/w\x1b]0;pwned\x07ork"
	req.Items[0].Search[0] = "p\x1b710"
	req.Items[0].Mark = "\x1b"
	req.Prompt, req.Query = "\x1b[2J> ", "p\u009b7"
	got := Sanitized(req)
	for _, s := range append(append([]string{got.Header[0], got.Prompt, got.Query, got.Items[0].Mark}, got.Items[0].Cells...), got.Items[0].Search...) {
		if strings.ContainsAny(s, "\x1b\x07\u009b") {
			t.Errorf("control character survived Sanitized: %q", s)
		}
	}
	if got.Items[0].Cells[4] != "~/w]0;pwnedork" {
		t.Errorf("cell = %q, want only the control characters removed", got.Items[0].Cells[4])
	}
	if req.Items[0].Cells[4] == got.Items[0].Cells[4] {
		t.Error("Sanitized changed nothing, or aliased the input")
	}
	m := New(got)
	if strings.Contains(m.View().Content, "\x1b]") || strings.Contains(m.View().Content, "\x07") {
		t.Error("a sanitised request still draws a control sequence")
	}
}

func TestDoneViewEmpty(t *testing.T) {
	m := New(threeProfiles())
	if m.View().Content == "" {
		t.Fatal("a fresh picker draws nothing")
	}
	if got := send(t, m, keyEnter).View().Content; got != "" {
		t.Errorf("view after Enter = %q, want empty so the frame is erased", got)
	}
	if got := send(t, m, keyEsc).View().Content; got != "" {
		t.Errorf("view after Esc = %q, want empty", got)
	}
}

// TestCellHighlights pins the mapping from offsets in the joined haystack back to
// cells, independent of what the matcher happens to pick: offsets are runes, a
// part is shown by the first unclaimed cell that equals it or else ends with it
// (the path cell for the directory name), and offsets on a separator are dropped.
func TestCellHighlights(t *testing.T) {
	cells := []string{"p72", "prod", "7.2", "release/7.2", "~/work/prod-7.2"}
	search := []string{"p72", "prod", "7.2", "prod-7.2"}
	cases := []struct {
		name      string
		positions []int
		want      [][]int
	}{
		{"none", nil, [][]int{nil, nil, nil, nil, nil}},
		{"contiguous alias", []int{0, 1, 2}, [][]int{{0, 1, 2}, nil, nil, nil, nil}},
		{"across cells", []int{0, 1, 11}, [][]int{{0, 1}, nil, {2}, nil, nil}},
		{"separator dropped", []int{2, 3, 4}, [][]int{{2}, {0}, nil, nil, nil}},
		{"directory name highlights the path tail", []int{13, 14, 15, 16}, [][]int{nil, nil, nil, nil, {7, 8, 9, 10}}},
	}
	for _, c := range cases {
		got := cellHighlights(cells, search, c.positions)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: cellHighlights(%v) = %v, want %v", c.name, c.positions, got, c.want)
		}
	}
	// The alias equal to the directory name: the alias claims the alias cell and the
	// directory part falls through to the path cell.
	same := cellHighlights([]string{"p710", "prod", "7.10", "r", "~/work/p710"}, []string{"p710", "prod", "7.10", "p710"}, []int{15, 16})
	if fmt.Sprint(same) != fmt.Sprint([][]int{nil, nil, nil, nil, {7, 8}}) {
		t.Errorf("alias equal to dir: got %v", same)
	}
}

// IN-04: the exported entry points do not trust their caller to have run
// Validate first.
func TestRunRefusesInvalidRequest(t *testing.T) {
	// The request is refused before the terminal is touched, so a nil tty is fine.
	for name, req := range map[string]protocol.PickRequest{
		"no header":      {Items: []protocol.PickItem{{ID: "a", Cells: []string{"a"}}}},
		"short cells":    {Header: []string{"a", "b"}, Items: []protocol.PickItem{{ID: "a", Cells: []string{"a"}}}},
		"duplicate id":   {Header: []string{"a"}, Items: []protocol.PickItem{{ID: "a", Cells: []string{"a"}}, {ID: "a", Cells: []string{"b"}}}},
		"empty id":       {Header: []string{"a"}, Items: []protocol.PickItem{{Cells: []string{"a"}}}},
		"too many marks": {Header: []string{"a"}, Items: []protocol.PickItem{{ID: "a", Cells: []string{"a"}, Mark: "xy"}}},
	} {
		if id, err := Run(req, nil, nil); err == nil || id != "" {
			t.Errorf("%s: Run = %q, %v, want an error", name, id, err)
		}
	}
}

func TestJoinCellsToleratesRaggedInput(t *testing.T) {
	var m Model
	// More cells than columns and a cell wider than its column must not panic.
	got := m.joinCells([]int{1}, []string{"wide-cell", "b", "c"}, []string{"wide-cell", "b", "c"})
	if !strings.Contains(got, "wide-cell") {
		t.Errorf("joinCells = %q", got)
	}
}

// styled is the view with its escape sequences kept: lipgloss styles always emit
// them, the colour profile of the terminal downsamples or strips them later.
func styled(m Model) string { return m.View().Content }

func withOptions(o Options) Model {
	o.MaxRows = max(o.MaxRows, 0)
	return NewWith(threeProfiles(), o)
}

// TestOptions: the former constants are option defaults, and every option is read.
func TestOptions(t *testing.T) {
	if o := DefaultOptions(); o.MaxRows != protocol.PickVisibleRows || o.Cursor != "▸" {
		t.Fatalf("DefaultOptions = %+v", o)
	}
	t.Run("max rows", func(t *testing.T) {
		req := protocol.PickRequest{Header: []string{"alias"}}
		for i := range 8 {
			req.Items = append(req.Items, protocol.PickItem{ID: fmt.Sprint(i), Cells: []string{fmt.Sprint("row", i)}, Search: []string{fmt.Sprint("row", i)}})
		}
		m := NewWith(req, Options{MaxRows: 3})
		if got := len(rows(m)); got != 3 {
			t.Errorf("drew %d rows, want 3", got)
		}
		// The terminal height still caps it: prompt, header and footer take three lines.
		m = send(t, m, resize(80, 5))
		if got := len(rows(m)); got != 2 {
			t.Errorf("on a 5-row terminal drew %d rows, want 2", got)
		}
		// Scrolling follows the configured window.
		m = NewWith(req, Options{MaxRows: 3})
		m = send(t, m, keyDown, keyDown, keyDown)
		if r := rows(m); len(r) != 3 || !strings.Contains(r[2], "row3") {
			t.Errorf("after three Downs rows = %q, want a window ending at row3", r)
		}
		// An out-of-range value falls back instead of drawing nothing.
		if got := len(rows(NewWith(req, Options{MaxRows: -4}))); got != protocol.PickVisibleRows && got != 8 {
			t.Errorf("MaxRows -4 drew %d rows", got)
		}
	})
	t.Run("cursor glyph and alignment", func(t *testing.T) {
		m := withOptions(Options{Cursor: ">"})
		l := lines(m)
		if !strings.HasPrefix(l[2], "> ") || !strings.HasPrefix(l[3], "  ") {
			t.Errorf("lines = %q, want a > gutter on the cursor row only", l)
		}
		// A two-cell cursor widens the gutter of every line so columns stay aligned.
		m = withOptions(Options{Cursor: "古"})
		l = lines(m)
		if !strings.HasPrefix(l[2], "古 ") || !strings.HasPrefix(l[3], "   p72") || !strings.HasPrefix(l[1], "   alias") {
			t.Errorf("lines = %q, want a three-cell lead on header and rows", l)
		}
		// A glyph that is not one plain grapheme of 1-2 cells (here: it holds an
		// escape) falls back to the default: it never reaches the terminal.
		m = withOptions(Options{Cursor: "\x1b[31m>"})
		if strings.Contains(styled(m), "\x1b[31m>") || !strings.HasPrefix(lines(m)[2], "▸ ") {
			t.Errorf("cursor row = %q, want the default cursor", lines(m)[2])
		}
		if m = withOptions(Options{Cursor: ">>>"}); !strings.HasPrefix(lines(m)[2], "▸ ") {
			t.Errorf("a three-character cursor was not replaced: %q", lines(m)[2])
		}
	})
}

// sgr reports whether view holds an SGR sequence whose parameters contain param.
func sgr(view, param string) bool {
	for _, seq := range strings.Split(view, "\x1b[")[1:] {
		end := strings.IndexByte(seq, 'm')
		if end < 0 {
			continue
		}
		for _, p := range strings.Split(seq[:end], ";") {
			if p == param {
				return true
			}
		}
	}
	return false
}

func hasColour(view string) bool {
	return strings.Contains(view, "\x1b[38;") || strings.Contains(view, "\x1b[48;") ||
		sgr(view, "31") || sgr(view, "32") || sgr(view, "33") || sgr(view, "34") || sgr(view, "35") || sgr(view, "36") || sgr(view, "37")
}

// TestTheme: the preset and the colours change the styles; mono has no colour;
// NO_COLOR (the colour profile) strips whatever a theme draws.
func TestTheme(t *testing.T) {
	typedP := func(o Options) Model { return send(t, withOptions(o), typed("p7")...) }

	t.Run("default is the built-in pink look", func(t *testing.T) {
		v := styled(typedP(DefaultOptions()))
		if !strings.Contains(v, "38;5;212") {
			t.Errorf("default theme has no 212 colour: %q", v)
		}
		if sgr(v, "7") {
			t.Errorf("default theme reverses a row: %q", v)
		}
	})
	t.Run("custom colours replace the preset's", func(t *testing.T) {
		v := styled(typedP(Options{Accent: "33", Match: "#00ff00", Selected: "99"}))
		for _, want := range []string{"38;5;33", "38;2;0;255;0", "38;5;99"} {
			if !strings.Contains(v, want) {
				t.Errorf("view lacks %q: %q", want, v)
			}
		}
		if strings.Contains(v, "212") {
			t.Errorf("custom colours left the default 212 behind: %q", v)
		}
	})
	t.Run("mono has no colour, bolds the match and reverses the cursor row", func(t *testing.T) {
		v := styled(typedP(Options{Mono: true, Accent: "33", Match: "44", Selected: "55"}))
		if hasColour(v) {
			t.Errorf("mono view holds a colour sequence: %q", v)
		}
		if !sgr(v, "1") || !sgr(v, "4") || !sgr(v, "7") {
			t.Errorf("mono view lacks bold, underline or reverse: %q", v)
		}
	})
	t.Run("high contrast", func(t *testing.T) {
		v := styled(typedP(Options{HighContrast: true}))
		if !sgr(v, "97") || !sgr(v, "93") || !sgr(v, "7") || !sgr(v, "1") {
			t.Errorf("high-contrast view lacks its accent, match, reverse or bold: %q", v)
		}
		if strings.Contains(v, "212") {
			t.Errorf("high-contrast view holds the default colour: %q", v)
		}
		// (ANSI 15 and 11 are the bright white 97 and bright yellow 93.)
		// A custom colour still overrides the preset's.
		if v := styled(typedP(Options{HighContrast: true, Accent: "33"})); !strings.Contains(v, "38;5;33") {
			t.Errorf("custom accent lost under high-contrast: %q", v)
		}
	})
	t.Run("NO_COLOR strips every theme", func(t *testing.T) {
		for name, o := range map[string]Options{
			"default": DefaultOptions(), "mono": {Mono: true}, "high-contrast": {HighContrast: true},
			"custom": {Accent: "33", Match: "#00ff00", Selected: "99"},
		} {
			var out strings.Builder
			profile := colorprofile.Detect(nil, []string{"NO_COLOR=1", "TERM=xterm-256color"})
			if profile > colorprofile.Ascii {
				t.Fatalf("profile = %v, want NO_COLOR to give no colour", profile)
			}
			w := &colorprofile.Writer{Forward: &out, Profile: profile}
			if _, err := w.Write([]byte(styled(typedP(o)))); err != nil {
				t.Fatal(err)
			}
			if hasColour(out.String()) {
				t.Errorf("%s: NO_COLOR output holds a colour sequence: %q", name, out.String())
			}
		}
	})
}

// TestToneDraw (D-04): a danger row that is not the cursor row is drawn with a
// red foreground; the cursor row keeps its selected style; NO_COLOR (the colour
// profile) strips the red, and the row's text is unchanged.
func TestToneDraw(t *testing.T) {
	req := threeProfiles()
	req.Items[1].Tone = protocol.ToneDanger // p72, not the cursor row
	m := New(req)
	raw := strings.Split(styled(m), "\n")
	if !sgr(raw[3], "31") {
		t.Errorf("danger row is not red: %q", raw[3])
	}
	if sgr(raw[2], "31") || sgr(raw[4], "31") {
		t.Errorf("a row without tone is red: %q, %q", raw[2], raw[4])
	}

	// On the danger row the cursor's selected style wins.
	onDanger := send(t, m, keyDown)
	raw = strings.Split(styled(onDanger), "\n")
	if sgr(raw[3], "31") {
		t.Errorf("cursor row on a danger item is red, want the selected style: %q", raw[3])
	}

	// Every other line is byte for byte what the request without a tone draws,
	// and the danger row's text is unchanged.
	plain := strings.Split(styled(New(threeProfiles())), "\n")
	raw = strings.Split(styled(m), "\n")
	if len(raw) != len(plain) {
		t.Fatalf("toned view has %d lines, want %d", len(raw), len(plain))
	}
	for i := range plain {
		if i == 3 {
			if ansi.Strip(raw[i]) != ansi.Strip(plain[i]) {
				t.Errorf("danger row text = %q, want %q", ansi.Strip(raw[i]), ansi.Strip(plain[i]))
			}
			continue
		}
		if raw[i] != plain[i] {
			t.Errorf("line %d changed by a tone elsewhere:\n got %q\nwant %q", i, raw[i], plain[i])
		}
	}

	// Under NO_COLOR the profile strips the red, and the view equals the one
	// without a tone.
	noColor := func(view string) string {
		t.Helper()
		var out strings.Builder
		profile := colorprofile.Detect(nil, []string{"NO_COLOR=1", "TERM=xterm-256color"})
		w := &colorprofile.Writer{Forward: &out, Profile: profile}
		if _, err := w.Write([]byte(view)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := noColor(styled(m)); hasColour(got) {
		t.Errorf("NO_COLOR output holds a colour sequence: %q", got)
	} else if want := noColor(styled(New(threeProfiles()))); got != want {
		t.Errorf("NO_COLOR view with a tone:\n got %q\nwant %q", got, want)
	}

	// A dim danger row is both faint and red.
	req.Items[1].Dim = true
	raw = strings.Split(styled(New(req)), "\n")
	if !sgr(raw[3], "31") || !sgr(raw[3], "2") {
		t.Errorf("dim danger row is not faint and red: %q", raw[3])
	}
}

func TestFullscreen(t *testing.T) {
	if withOptions(DefaultOptions()).View().AltScreen {
		t.Error("the default layout uses the alternate screen")
	}
	m := withOptions(Options{Fullscreen: true})
	if !m.View().AltScreen {
		t.Error("Fullscreen does not request the alternate screen")
	}
	// Leaving the picker leaves the alternate screen.
	if m = send(t, m, keyEnter); m.View().AltScreen {
		t.Error("a finished fullscreen picker still holds the alternate screen")
	}
}

func TestPromptBottom(t *testing.T) {
	top := lines(withOptions(DefaultOptions()))
	bottom := lines(withOptions(Options{PromptBottom: true}))
	if len(top) != len(bottom) {
		t.Fatalf("line counts differ: %d vs %d", len(top), len(bottom))
	}
	if top[0] != bottom[len(bottom)-1] || !strings.HasPrefix(bottom[len(bottom)-1], "> ") {
		t.Errorf("bottom = %q, want the prompt on the last line", bottom)
	}
	if !strings.Contains(bottom[0], "alias") || !strings.Contains(bottom[len(bottom)-2], "3/3") {
		t.Errorf("bottom = %q, want header first and the count above the prompt", bottom)
	}
	// Typing still edits the filter and the prompt keeps the query.
	m := send(t, withOptions(Options{PromptBottom: true}), typed("p72")...)
	if l := lines(m); l[len(l)-1] != "> p72" {
		t.Errorf("last line = %q, want %q", l[len(l)-1], "> p72")
	}
}

// TestTitle (D-04, T-03.2-43): a request Title is drawn as the first line, above
// the prompt even when the prompt is at the bottom, sanitised and truncated to
// the width; it is not a row, not part of the count and not in the filter. Without
// a Title the frame is exactly as before.
func TestTitle(t *testing.T) {
	titled := func() protocol.PickRequest {
		req := threeProfiles()
		req.Title = "go2: choose a repo"
		return req
	}
	t.Run("first line, above the prompt", func(t *testing.T) {
		l := lines(send(t, New(titled()), resize(120, 40)))
		if l[0] != "go2: choose a repo" || l[1] != "> " {
			t.Errorf("first lines = %q, %q, want the title then the prompt", l[0], l[1])
		}
	})
	t.Run("above the prompt when the prompt is at the bottom", func(t *testing.T) {
		o := DefaultOptions()
		o.PromptBottom = true
		l := lines(send(t, NewWith(titled(), o), resize(120, 40)))
		if l[0] != "go2: choose a repo" || l[len(l)-1] != "> " {
			t.Errorf("lines = %q, want the title first and the prompt last", l)
		}
	})
	t.Run("not a row, not counted, not filtered", func(t *testing.T) {
		m := send(t, New(titled()), resize(120, 40))
		if got := footer(m); got != "3/3" {
			t.Errorf("footer = %q, want 3/3", got)
		}
		m = send(t, m, typed("choose")...)
		if got := footer(m); got != "0/3" {
			t.Errorf("after typing a word of the title, footer = %q, want 0/3 (the title is not in the haystack)", got)
		}
	})
	t.Run("an escape byte in the title is removed", func(t *testing.T) {
		req := titled()
		req.Title = "go2: \x1b[31mchoose\x1b[0m a repo"
		m := New(req)
		// The ESC byte is gone, so what is left is plain text: the terminal sees no
		// colour sequence of the add-on's (the picker's own styling still has ESCs).
		if strings.Contains(m.View().Content, "\x1b[31m") || strings.Contains(m.View().Content, "\x1b[0m") {
			t.Errorf("the title's escape sequence reached the frame: %q", m.View().Content)
		}
		if got := lines(m)[0]; got != "go2: [31mchoose[0m a repo" {
			t.Errorf("title line = %q, want the text with the ESC bytes removed", got)
		}
	})
	t.Run("truncated to the width", func(t *testing.T) {
		req := titled()
		req.Title = strings.Repeat("long title ", 10)
		m := send(t, New(req), resize(30, 40))
		for i, line := range strings.Split(m.View().Content, "\n") {
			if w := lipgloss.Width(line); w > 30 {
				t.Errorf("line %d is %d cells wide, want at most 30", i, w)
			}
		}
	})
	t.Run("the title takes one of the terminal's rows", func(t *testing.T) {
		with := len(lines(send(t, New(titled()), resize(120, 6))))
		without := len(lines(send(t, New(threeProfiles()), resize(120, 6))))
		if with > 6 || with != without {
			t.Errorf("height 6: %d lines with a title, %d without, want both to fill 6 (the title costs an item row)", with, without)
		}
	})
	t.Run("without a title the frame is unchanged", func(t *testing.T) {
		l := lines(send(t, New(threeProfiles()), resize(120, 40)))
		if l[0] != "> " {
			t.Errorf("first line = %q, want the prompt", l[0])
		}
	})
}

// TestWritePlainTitle (D-04): the no-terminal listing prints the title first, plain.
func TestWritePlainTitle(t *testing.T) {
	var with, without strings.Builder
	req := threeProfiles()
	WritePlain(&without, Sanitized(req))
	req.Title = "go2: choose a repo"
	WritePlain(&with, Sanitized(req))
	if got, want := with.String(), "go2: choose a repo\n"+without.String(); got != want {
		t.Errorf("with a title:\n%q\nwant\n%q", got, want)
	}
	req.Title = "a\x1b[31mb"
	var esc strings.Builder
	WritePlain(&esc, Sanitized(req))
	if strings.ContainsRune(esc.String(), '\x1b') {
		t.Errorf("escape byte in the plain listing: %q", esc.String())
	}
}

// twoSections is `review search`'s shape: two review requests, then one bug, each
// section with its own header.
func twoSections() protocol.PickRequest {
	return protocol.PickRequest{Sections: []protocol.PickSection{
		{Title: "review requests", Header: []string{"alias", "id", "server", "bugs"}, Items: []protocol.PickItem{
			{ID: "r:p72-fix", Cells: []string{"p72-fix", "#4567", "rb.test", "JIRA-1"}, Search: []string{"p72-fix", "4567", "rb.test", "JIRA-1"}},
			{ID: "r:p73-ui", Cells: []string{"p73-ui", "#4570", "rb.test", "unfiled"}, Search: []string{"p73-ui", "4570", "rb.test"}},
		}},
		{Title: "bugs", Header: []string{"bug", "requests", "title"}, Items: []protocol.PickItem{
			{ID: "b:JIRA-1", Cells: []string{"JIRA-1", "1", "login is slow"}, Search: []string{"JIRA-1", "login is slow"}},
		}},
	}}
}

// TestValidateSections (D-12, research Pitfall 1): every section is checked like
// a flat request, with the section index in the message, item IDs are unique
// across sections and PickMaxItems counts every section.
func TestValidateSections(t *testing.T) {
	if err := Validate(twoSections()); err != nil {
		t.Fatalf("valid sectioned request rejected: %v", err)
	}
	split := func(a, b int) protocol.PickRequest {
		r := twoSections()
		mk := func(prefix string, n, cols int) []protocol.PickItem {
			out := make([]protocol.PickItem, n)
			for i := range out {
				out[i] = protocol.PickItem{ID: fmt.Sprint(prefix, i), Cells: make([]string, cols)}
			}
			return out
		}
		r.Sections[0].Items = mk("r", a, 4)
		r.Sections[1].Items = mk("b", b, 3)
		return r
	}
	if err := Validate(split(5000, 5000)); err != nil {
		t.Errorf("exactly %d items over two sections rejected: %v", protocol.PickMaxItems, err)
	}
	cases := []struct {
		name    string
		mutate  func(r *protocol.PickRequest)
		section string
	}{
		{"no header", func(r *protocol.PickRequest) { r.Sections[1].Header = nil }, "section 1"},
		{"nine columns", func(r *protocol.PickRequest) { r.Sections[0].Header = make([]string, 9) }, "section 0"},
		{"wrong cell count", func(r *protocol.PickRequest) { r.Sections[1].Items[0].Cells = []string{"JIRA-1", "1"} }, "section 1"},
		{"id repeated across sections", func(r *protocol.PickRequest) { r.Sections[1].Items[0].ID = "r:p72-fix" }, "section 1"},
		{"empty id", func(r *protocol.PickRequest) { r.Sections[0].Items[1].ID = "" }, "section 0"},
		{"two-rune mark", func(r *protocol.PickRequest) { r.Sections[1].Items[0].Mark = "ab" }, "section 1"},
		{"10001 items over two sections", func(r *protocol.PickRequest) { *r = split(5001, 5000) }, "section 1"},
	}
	for _, tc := range cases {
		r := twoSections()
		tc.mutate(&r)
		err := Validate(r)
		if err == nil {
			t.Errorf("%s: Validate accepted the request", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.section) {
			t.Errorf("%s: error %q does not name %s", tc.name, err, tc.section)
		}
	}
	// A flat request is checked exactly as before, messages included.
	flat := threeProfiles()
	flat.Header = nil
	if err := Validate(flat); err == nil || err.Error() != "pick request header has 0 columns, want 1..8" {
		t.Errorf("flat request without a header: %v", err)
	}
}

// TestSanitizedKeepsEveryField (research Pitfall 1): Sanitized builds a new
// request field by field, so a field it forgets is silently dropped. Every
// exported field of PickRequest (found by reflect) set on its own must survive,
// and a request with every field set and nothing to clean comes back unchanged.
func TestSanitizedKeepsEveryField(t *testing.T) {
	full := twoSections()
	full.Header = []string{"h"}
	full.Items = []protocol.PickItem{{ID: "x", Cells: []string{"x"}, Search: []string{"x"}, Dim: true, Mark: "✗", Tone: protocol.ToneDanger}}
	full.Query, full.Prompt, full.Title = "q", ": ", "title"
	full.Sections[1].Items[0].Dim, full.Sections[1].Items[0].Mark = true, "✗"
	full.Sections[1].Items[0].Tone = protocol.ToneDanger
	fv := reflect.ValueOf(full)
	typ := fv.Type()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		if fv.Field(i).IsZero() {
			t.Fatalf("the fixture does not set PickRequest.%s: set it here, and copy it in Sanitized", f.Name)
		}
		one := reflect.New(typ).Elem()
		one.Field(i).Set(fv.Field(i))
		got := reflect.ValueOf(Sanitized(one.Interface().(protocol.PickRequest))).Field(i)
		if got.IsZero() {
			t.Errorf("Sanitized dropped PickRequest.%s", f.Name)
		}
	}
	if got := Sanitized(full); !reflect.DeepEqual(got, full) {
		t.Errorf("Sanitized changed a clean request:\n got %+v\nwant %+v", got, full)
	}

	dirty := twoSections()
	dirty.Sections[0].Title = "review\x1b[31m requests"
	dirty.Sections[0].Header = []string{"al\x1bias", "id", "server", "bugs"}
	dirty.Sections[1].Items[0].Cells[2] = "login\x1b]0;x\x07 is slow"
	dirty.Sections[1].Items[0].Search[1] = "lo\x1bgin"
	dirty.Sections[1].Items[0].Mark = "\x1b"
	got := Sanitized(dirty)
	if len(got.Sections) != 2 {
		t.Fatalf("Sanitized kept %d sections, want 2", len(got.Sections))
	}
	s0, s1 := got.Sections[0], got.Sections[1]
	for _, s := range append(append(append([]string{s0.Title, s1.Items[0].Mark}, s0.Header...), s1.Items[0].Cells...), s1.Items[0].Search...) {
		if strings.ContainsAny(s, "\x1b\x07") {
			t.Errorf("control character survived Sanitized: %q", s)
		}
	}
	if s0.Title != "review[31m requests" || s1.Items[0].ID != "b:JIRA-1" {
		t.Errorf("title %q, id %q: want only the ESC removed and the id verbatim", s0.Title, s1.Items[0].ID)
	}
	if dirty.Sections[0].Title == s0.Title {
		t.Error("Sanitized changed nothing, or aliased the input")
	}
}

// TestWritePlainSections (D-12): the no-terminal listing prints each section as
// its `── title ──` line, its own header and its rows, each with its own widths.
func TestWritePlainSections(t *testing.T) {
	var b strings.Builder
	WritePlain(&b, Sanitized(twoSections()))
	want := "── review requests ──\n" +
		"   alias    id     server   bugs\n" +
		"   p72-fix  #4567  rb.test  JIRA-1\n" +
		"   p73-ui   #4570  rb.test  unfiled\n" +
		"── bugs ──\n" +
		"   bug     requests  title\n" +
		"   JIRA-1  1         login is slow\n"
	if got := b.String(); got != want {
		t.Errorf("listing:\n%s\nwant:\n%s", got, want)
	}
	// A flat request prints as before: the title line, then the plain columns.
	var flat strings.Builder
	req := threeProfiles()
	req.Title = "go2: choose a repo"
	WritePlain(&flat, Sanitized(req))
	if !strings.HasPrefix(flat.String(), "go2: choose a repo\n   alias") || strings.Contains(flat.String(), "──") {
		t.Errorf("flat listing changed:\n%s", flat.String())
	}
}

// TestSectionsView (D-12): the drawn picker shows each section's title line and
// its own header row, with each section's rows under its title.
func TestSectionsView(t *testing.T) {
	m := send(t, New(twoSections()), resize(120, 40))
	l := lines(m)
	find := func(prefix string) int {
		t.Helper()
		for i, line := range l {
			if strings.HasPrefix(strings.TrimLeft(line, " ▸"), prefix) {
				return i
			}
		}
		t.Fatalf("no line starts with %q in:\n%s", prefix, strings.Join(l, "\n"))
		return -1
	}
	reqTitle, reqHead := find("── review requests ──"), find("alias    id     server   bugs")
	p72, p73 := find("p72-fix  #4567"), find("p73-ui   #4570")
	bugTitle, bugHead, bug := find("── bugs ──"), find("bug     requests  title"), find("JIRA-1  1")
	if order := []int{reqTitle, reqHead, p72, p73, bugTitle, bugHead, bug}; !slices.IsSorted(order) || reqTitle != 1 {
		t.Errorf("line order = %v, want title, header, rows per section after the prompt:\n%s", order, strings.Join(l, "\n"))
	}
	if !strings.HasPrefix(l[p72], "▸ ") {
		t.Errorf("cursor row = %q, want the first request", l[p72])
	}
	if got := chosen(t, m); got != "r:p72-fix" {
		t.Errorf("Enter chose %q, want r:p72-fix", got)
	}
}

// cursorLine is the one line of the stripped view that starts with
// the cursor glyph; it fails the test unless there is exactly one.
func cursorLine(t *testing.T, m Model) string {
	t.Helper()
	var found []string
	for _, l := range lines(m) {
		if strings.HasPrefix(l, "▸") {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want exactly one cursor line, got %d in:\n%s", len(found), strings.Join(lines(m), "\n"))
	}
	return found[0]
}

// indexOf is the index of the first stripped view line that, without its gutter,
// starts with prefix, or -1.
func indexOf(m Model, prefix string) int {
	for i, l := range lines(m) {
		if strings.HasPrefix(strings.TrimLeft(l, " ▸"), prefix) {
			return i
		}
	}
	return -1
}

// TestSectionsFilterHidesEmpty (D-14): a section the filter leaves without a row
// is hidden with its title and header; rows keep the matcher's rank inside a
// section and sections keep the request order.
func TestSectionsFilterHidesEmpty(t *testing.T) {
	m := send(t, New(twoSections()), resize(120, 40))
	onlyBugs := send(t, m, typed("login")...)
	if indexOf(onlyBugs, "── review requests ──") >= 0 || indexOf(onlyBugs, "alias") >= 0 {
		t.Errorf("a query only a bug matches still draws the request section:\n%s", strings.Join(lines(onlyBugs), "\n"))
	}
	if indexOf(onlyBugs, "── bugs ──") < 0 || indexOf(onlyBugs, "bug     requests  title") < 0 || !strings.Contains(cursorLine(t, onlyBugs), "JIRA-1") {
		t.Errorf("the bug section is not drawn with its row under the cursor:\n%s", strings.Join(lines(onlyBugs), "\n"))
	}
	cleared := onlyBugs
	for range len("login") {
		cleared = send(t, cleared, keyBksp)
	}
	if indexOf(cleared, "── review requests ──") < 0 || indexOf(cleared, "── bugs ──") < 0 {
		t.Errorf("clearing the query did not bring the section back:\n%s", strings.Join(lines(cleared), "\n"))
	}

	// JIRA-1 ranks the bug above p72-fix (whose haystack ends with JIRA-1), but the
	// sections keep the request order: requests first, and the cursor on its row.
	both := send(t, m, typed("JIRA-1")...)
	req, bugs := indexOf(both, "── review requests ──"), indexOf(both, "── bugs ──")
	if req < 0 || bugs < 0 || req > bugs || strings.Count(strings.Join(lines(both), "\n"), "──") != 4 {
		t.Errorf("sections out of request order, or drawn twice:\n%s", strings.Join(lines(both), "\n"))
	}
	if !strings.Contains(cursorLine(t, both), "p72-fix") {
		t.Errorf("cursor line = %q, want the first row drawn (p72-fix)", cursorLine(t, both))
	}

	// Inside a section the matcher's rank decides the order.
	ranked := protocol.PickRequest{Sections: []protocol.PickSection{
		{Title: "a", Header: []string{"name"}, Items: []protocol.PickItem{
			{ID: "1", Cells: []string{"zz-ab"}, Search: []string{"zz-ab"}},
			{ID: "2", Cells: []string{"ab"}, Search: []string{"ab"}},
		}},
		{Title: "b", Header: []string{"name"}, Items: []protocol.PickItem{
			{ID: "3", Cells: []string{"cd"}, Search: []string{"cd"}},
		}},
	}}
	r := send(t, New(ranked), resize(80, 40))
	r = send(t, r, typed("ab")...)
	if l := lines(r); indexOf(r, "ab") < 0 || indexOf(r, "ab") > indexOf(r, "zz-ab") || indexOf(r, "── b ──") >= 0 {
		t.Errorf("want ab above zz-ab and section b hidden:\n%s", strings.Join(l, "\n"))
	}
}

// fiveAndFive is two sections of five one-column rows each.
func fiveAndFive() protocol.PickRequest {
	sec := func(title, head, prefix string) protocol.PickSection {
		s := protocol.PickSection{Title: title, Header: []string{head}}
		for i := range 5 {
			id := fmt.Sprint(prefix, i)
			s.Items = append(s.Items, protocol.PickItem{ID: id, Cells: []string{id}, Search: []string{id}})
		}
		return s
	}
	return protocol.PickRequest{Sections: []protocol.PickSection{sec("review requests", "alias", "r"), sec("bugs", "bug", "b")}}
}

// TestSectionsScroll (research Pitfall 2): the window scrolls by drawn lines, so
// section titles and headers never push the cursor row off screen, and landing on
// the first row of a section brings its title and header into view.
func TestSectionsScroll(t *testing.T) {
	m := NewWith(fiveAndFive(), Options{MaxRows: 6})
	if got := len(lines(m)); got != 8 {
		t.Fatalf("%d lines with max_rows 6, want 8 (prompt, six window lines, footer):\n%s", got, strings.Join(lines(m), "\n"))
	}
	if indexOf(m, "── review requests ──") != 1 || indexOf(m, "alias") != 2 || !strings.Contains(cursorLine(t, m), "r0") {
		t.Errorf("first frame:\n%s", strings.Join(lines(m), "\n"))
	}
	for i := range 4 {
		m = send(t, m, keyDown)
		if !strings.Contains(cursorLine(t, m), fmt.Sprint("r", i+1)) || len(lines(m)) != 8 {
			t.Fatalf("after %d downs:\n%s", i+1, strings.Join(lines(m), "\n"))
		}
	}
	m = send(t, m, keyDown)
	title, head, cur := indexOf(m, "── bugs ──"), indexOf(m, "bug"), indexOf(m, "b0")
	if title < 0 || head != title+1 || cur != head+1 || !strings.Contains(cursorLine(t, m), "b0") || len(lines(m)) != 8 {
		t.Errorf("on the first bug the title and header are not drawn above it:\n%s", strings.Join(lines(m), "\n"))
	}
	m = send(t, m, keyUp)
	if !strings.Contains(cursorLine(t, m), "r4") {
		t.Errorf("back up: cursor line = %q, want r4", cursorLine(t, m))
	}
	for range 4 {
		m = send(t, m, keyUp)
	}
	if indexOf(m, "── review requests ──") != 1 || !strings.Contains(cursorLine(t, m), "r0") {
		t.Errorf("back on the first request its title is not drawn:\n%s", strings.Join(lines(m), "\n"))
	}

	// A 6-row terminal (and a 3-row one) never draws the cursor off screen or more
	// lines than it has.
	for _, height := range []int{6, 3} {
		s := send(t, New(fiveAndFive()), resize(80, height))
		for step := range 10 {
			if got := len(lines(s)); got > height {
				t.Fatalf("height %d, step %d: %d lines:\n%s", height, step, got, strings.Join(lines(s), "\n"))
			}
			want := fmt.Sprint("r", step)
			if step >= 5 {
				want = fmt.Sprint("b", step-5)
			}
			if !strings.Contains(cursorLine(t, s), want) {
				t.Fatalf("height %d, step %d: cursor line %q, want %s", height, step, cursorLine(t, s), want)
			}
			s = send(t, s, keyDown)
		}
	}
}

var (
	keyTab      = tea.KeyPressMsg{Code: tea.KeyTab}
	keyShiftTab = tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	keyLeft     = tea.KeyPressMsg{Code: tea.KeyLeft}
	keyRight    = tea.KeyPressMsg{Code: tea.KeyRight}
)

// TestSectionKeys (D-13): Tab and Right jump to the first row of the next visible
// section, Shift-Tab and Left to the previous one, wrapping around; with one
// visible section (or a flat request) they do nothing. The query has no cursor
// (research C1), so no key loses a job.
func TestSectionKeys(t *testing.T) {
	for msg, want := range map[tea.KeyPressMsg]string{keyTab: "tab", keyShiftTab: "shift+tab", keyLeft: "left", keyRight: "right"} {
		if msg.String() != want {
			t.Fatalf("key %v is %q, want %q", msg, msg.String(), want)
		}
	}
	// at is the cursor line; on reports whether the cursor row is the one whose
	// first cell is first (p72-fix's bugs cell also says JIRA-1).
	at := func(m Model) string { t.Helper(); return cursorLine(t, m) }
	on := func(m Model, first string) bool { t.Helper(); return strings.HasPrefix(at(m), "▸ "+first+" ") }
	m := send(t, New(twoSections()), resize(120, 40))
	for _, step := range []struct {
		key  tea.KeyPressMsg
		want string
	}{
		{keyTab, "JIRA-1"}, {keyTab, "p72-fix"}, {keyRight, "JIRA-1"}, {keyRight, "p72-fix"},
		{keyShiftTab, "JIRA-1"}, {keyShiftTab, "p72-fix"}, {keyLeft, "JIRA-1"}, {keyLeft, "p72-fix"},
	} {
		m = send(t, m, step.key)
		if !on(m, step.want) {
			t.Fatalf("after %s: cursor line %q, want %s", step.key, at(m), step.want)
		}
	}
	// From the second row of a section, back goes to the previous section's first
	// row (wrapping to bugs), forward to the next section's first row.
	second := send(t, m, keyDown)
	if !on(second, "p73-ui") {
		t.Fatalf("Down moves by one row: cursor line %q", at(second))
	}
	if got := at(send(t, second, keyLeft)); !strings.HasPrefix(got, "▸ JIRA-1 ") {
		t.Errorf("Left from p73-ui: %q, want JIRA-1", got)
	}
	if got := at(send(t, second, keyTab)); !strings.HasPrefix(got, "▸ JIRA-1 ") {
		t.Errorf("Tab from p73-ui: %q, want JIRA-1", got)
	}
	if got := at(send(t, send(t, m, keyTab), keyUp)); !strings.HasPrefix(got, "▸ p73-ui ") {
		t.Errorf("Up from the first bug: %q, want p73-ui", got)
	}
	// Typing still edits the query.
	if typedM := send(t, send(t, m, keyTab), typed("lo")...); prompt(typedM) != "> lo" {
		t.Errorf("prompt after Tab and typing = %q, want \"> lo\"", prompt(typedM))
	}
	// One visible section, and a flat request: the four keys leave the cursor.
	one := send(t, m, typed("login")...)
	flat := send(t, New(threeProfiles()), keyDown)
	for _, k := range []tea.KeyPressMsg{keyTab, keyRight, keyShiftTab, keyLeft} {
		if got := at(send(t, one, k)); !strings.HasPrefix(got, "▸ JIRA-1 ") {
			t.Errorf("%s with one visible section moved the cursor to %q", k, got)
		}
		if got := cursorRow(t, send(t, flat, k)); !strings.HasPrefix(got, "▸ p72 ") {
			t.Errorf("%s in a flat picker moved the cursor to %q", k, got)
		}
	}
}

// TestSectionHint (D-13): the footer names the section keys only when more than
// one section is visible; otherwise it is exactly the n/m count.
func TestSectionHint(t *testing.T) {
	m := send(t, New(twoSections()), resize(120, 40))
	if got := footer(m); got != "3/3  tab/←→ section" {
		t.Errorf("footer = %q, want %q", got, "3/3  tab/←→ section")
	}
	if got := footer(send(t, m, typed("login")...)); got != "1/3" {
		t.Errorf("footer with one visible section = %q, want 1/3", got)
	}
	if got := footer(New(threeProfiles())); got != "3/3" {
		t.Errorf("flat footer = %q, want 3/3", got)
	}
}

// TestWritePlainNoMatch: when the query matches nothing at all, the no-terminal
// listing shows every candidate (in request order) instead of a bare header, so a
// name typed wrong still lists what could have been meant; a query that matches
// something still filters.
func TestWritePlainNoMatch(t *testing.T) {
	var all, none strings.Builder
	req := threeProfiles()
	WritePlain(&all, Sanitized(req))
	req.Query = "zzzz"
	WritePlain(&none, Sanitized(req))
	if none.String() != all.String() {
		t.Errorf("flat listing for a query that matches nothing:\n%s\nwant every row:\n%s", none.String(), all.String())
	}
	var allSec, noneSec strings.Builder
	sec := twoSections()
	WritePlain(&allSec, Sanitized(sec))
	sec.Query = "zzzz"
	WritePlain(&noneSec, Sanitized(sec))
	if noneSec.String() != allSec.String() {
		t.Errorf("sectioned listing for a query that matches nothing:\n%s\nwant every section:\n%s", noneSec.String(), allSec.String())
	}
	var some strings.Builder
	req.Query = "p72"
	WritePlain(&some, Sanitized(req))
	if strings.Contains(some.String(), "p710") || !strings.Contains(some.String(), "prod-7.2") {
		t.Errorf("a query that matches still filters:\n%s", some.String())
	}
}

// TestInitialQueryNoMatch (D-04, C-WR-01): a pre-filled name that matches
// nothing opens the picker with the query cleared and every candidate shown, as
// WritePlain lists them, under one faint `no match for "<q>"` line of at most 80
// columns. Typing drops the note and filters as usual.
func TestInitialQueryNoMatch(t *testing.T) {
	req := threeProfiles()
	req.Query = "zzzz"
	m := send(t, New(req), resize(120, 40))
	l := lines(m)
	if l[0] != `no match for "zzzz"` || l[1] != "> " {
		t.Fatalf("first lines = %q, want the note then an empty prompt:\n%s", l[:2], strings.Join(l, "\n"))
	}
	if !sgr(styled(m), "2") {
		t.Errorf("the note is not faint:\n%q", styled(m))
	}
	if got := footer(m); got != "3/3" {
		t.Errorf("footer = %q, want 3/3 (every candidate)", got)
	}
	if got := chosen(t, m); got != "p710" {
		t.Errorf("Enter chose %q, want p710 (the first candidate)", got)
	}
	narrowed := send(t, m, typed("p72")...)
	if l := lines(narrowed); strings.HasPrefix(l[0], "no match") || l[0] != "> p72" || footer(narrowed) != "1/3" {
		t.Errorf("after typing, the note stays or the filter does not act:\n%s", strings.Join(l, "\n"))
	}

	// A long name keeps the note within 80 columns.
	req.Query = strings.Repeat("q", 200)
	if w := lipgloss.Width(lines(New(req))[0]); w > 80 {
		t.Errorf("note is %d columns wide, want at most 80", w)
	}
	// The note is chrome: it never makes a frame taller than the same picker
	// without it (a terminal too short for the note and a row drops the note).
	req.Query = "zzzz"
	for _, h := range []int{3, 4, 6} {
		got := lines(send(t, New(req), resize(80, h)))
		if plain := len(lines(send(t, New(threeProfiles()), resize(80, h)))); len(got) > max(h, plain) {
			t.Errorf("height %d: %d lines, the same picker without a query draws %d:\n%s", h, len(got), plain, strings.Join(got, "\n"))
		}
		if h == 6 && got[0] != `no match for "zzzz"` {
			t.Errorf("height 6 has room for the note, got %q first", got[0])
		}
	}
	// A sectioned request shows every section.
	sec := twoSections()
	sec.Query = "zzzz"
	s := send(t, New(sec), resize(120, 40))
	if indexOf(s, "── review requests ──") < 0 || indexOf(s, "── bugs ──") < 0 || footer(s) != "3/3  tab/←→ section" {
		t.Errorf("sectioned no-match frame:\n%s", strings.Join(lines(s), "\n"))
	}
	// A name that matches keeps filtering, with no note.
	req.Query = "p72"
	if l := lines(New(req)); l[0] != "> p72" {
		t.Errorf("a matching query shows %q first, want the prompt", l[0])
	}
}

// longSections is two sections of n one-column rows each.
func longSections(n int) protocol.PickRequest {
	sec := func(title, head, prefix string) protocol.PickSection {
		s := protocol.PickSection{Title: title, Header: []string{head}}
		for i := range n {
			id := fmt.Sprintf("%s%02d", prefix, i)
			s.Items = append(s.Items, protocol.PickItem{ID: id, Cells: []string{id}, Search: []string{id}})
		}
		return s
	}
	return protocol.PickRequest{Sections: []protocol.PickSection{sec("review requests", "alias", "r"), sec("bugs", "bug", "b")}}
}

// TestSectionsStickyHeader (D-12, C-WR-02): deep in a long section, that
// section's title and header stay pinned at the top of the window, so the kind
// of the cursor row and its columns are always named. The pinned lines count
// against the window, so the frame keeps its height and the cursor row stays in
// view; a short terminal gives up the pinned lines before the cursor row.
func TestSectionsStickyHeader(t *testing.T) {
	m := NewWith(longSections(20), Options{MaxRows: 6})
	for step := range 39 {
		l := lines(m)
		if len(l) != 8 {
			t.Fatalf("step %d: %d lines, want 8:\n%s", step, len(l), strings.Join(l, "\n"))
		}
		title, head, want := "── review requests ──", "alias", fmt.Sprintf("r%02d", step)
		if step >= 20 {
			title, head, want = "── bugs ──", "bug", fmt.Sprintf("b%02d", step-20)
		}
		if !strings.Contains(cursorLine(t, m), want) {
			t.Fatalf("step %d: cursor line %q, want %s", step, cursorLine(t, m), want)
		}
		// The cursor row's own section title and header are drawn above it, the
		// title directly over the header.
		cur, ti := slices.IndexFunc(l, func(s string) bool { return strings.HasPrefix(s, "▸") }), -1
		for i := cur - 1; i >= 0; i-- {
			if strings.TrimSpace(l[i]) == title {
				ti = i
				break
			}
		}
		if ti < 0 || strings.TrimSpace(l[ti+1]) != head {
			t.Fatalf("step %d: the cursor row's section is not named above it:\n%s", step, strings.Join(l, "\n"))
		}
		if n := strings.Count(strings.Join(l, "\n"), title); n != 1 {
			t.Fatalf("step %d: %q drawn %d times:\n%s", step, title, n, strings.Join(l, "\n"))
		}
		m = send(t, m, keyDown)
	}
	// Back up through the bugs into the requests: still pinned, never doubled.
	for range 30 {
		m = send(t, m, keyUp)
	}
	if l := lines(m); len(l) != 8 || indexOf(m, "── review requests ──") != 1 || indexOf(m, "alias") != 2 || !strings.Contains(cursorLine(t, m), "r09") {
		t.Errorf("after moving back up into the requests:\n%s", strings.Join(l, "\n"))
	}

	// Short terminals: never more lines than the terminal has, the cursor row
	// always drawn, and the title is kept before the header when only one fits.
	for _, height := range []int{3, 4, 5} {
		s := send(t, New(longSections(20)), resize(80, height))
		for step := range 25 {
			l := lines(s)
			if len(l) > height {
				t.Fatalf("height %d, step %d: %d lines:\n%s", height, step, len(l), strings.Join(l, "\n"))
			}
			_ = cursorLine(t, s)
			if height == 4 && step == 10 && indexOf(s, "── review requests ──") < 0 {
				t.Errorf("height 4 deep in the requests drops the title:\n%s", strings.Join(l, "\n"))
			}
			if height == 5 && step == 10 && (indexOf(s, "── review requests ──") < 0 || indexOf(s, "alias") < 0) {
				t.Errorf("height 5 deep in the requests drops the title or header:\n%s", strings.Join(l, "\n"))
			}
			s = send(t, s, keyDown)
		}
	}
}

// isASCII reports whether s holds only ASCII bytes.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// TestASCIISymbols (D-24, C-WR-05): with the ASCII symbol set, the section rules
// and the section-key footer are plain ASCII, in the picker and in the plain
// listing, so a terminal without Unicode still draws them; the Unicode set keeps
// the box-drawing look.
func TestASCIISymbols(t *testing.T) {
	m := send(t, NewWith(twoSections(), Options{ASCII: true, Cursor: ">"}), resize(120, 40))
	if indexOf(m, "-- review requests --") < 0 || indexOf(m, "-- bugs --") < 0 {
		t.Errorf("ASCII section rules missing:\n%s", strings.Join(lines(m), "\n"))
	}
	if got := footer(m); got != "3/3  tab/<- -> section" {
		t.Errorf("ASCII footer = %q, want %q", got, "3/3  tab/<- -> section")
	}
	for _, l := range lines(m) {
		if !isASCII(l) {
			t.Errorf("ASCII frame has a non-ASCII line %q", l)
		}
	}
	// Deep in a long section the pinned title is ASCII too.
	long := NewWith(longSections(20), Options{ASCII: true, Cursor: ">", MaxRows: 6})
	for range 10 {
		long = send(t, long, keyDown)
	}
	if indexOf(long, "-- review requests --") < 0 {
		t.Errorf("pinned ASCII title missing:\n%s", strings.Join(lines(long), "\n"))
	}
	// An ASCII picker with no usable cursor glyph falls back to ">", not "▸".
	if l := cursorLine0(NewWith(twoSections(), Options{ASCII: true})); !strings.HasPrefix(l, "> ") {
		t.Errorf("ASCII default cursor line = %q, want it to start with \"> \"", l)
	}

	var plain strings.Builder
	WritePlainWith(&plain, Sanitized(twoSections()), Options{ASCII: true})
	if p := plain.String(); !strings.HasPrefix(p, "-- review requests --\n") || !strings.Contains(p, "\n-- bugs --\n") || !isASCII(p) {
		t.Errorf("ASCII listing:\n%s", plain.String())
	}
	var uni strings.Builder
	WritePlainWith(&uni, Sanitized(twoSections()), Options{})
	var def strings.Builder
	WritePlain(&def, Sanitized(twoSections()))
	if !strings.Contains(uni.String(), "── bugs ──") || uni.String() != def.String() {
		t.Errorf("Unicode listing:\n%s\nWritePlain:\n%s", uni.String(), def.String())
	}
}

// cursorLine0 is the first stripped line that is not the prompt and starts with
// a cursor glyph followed by a space, or "".
func cursorLine0(m Model) string {
	for _, l := range lines(m)[1:] {
		if strings.HasPrefix(l, "> ") || strings.HasPrefix(l, "▸ ") {
			return l
		}
	}
	return ""
}
