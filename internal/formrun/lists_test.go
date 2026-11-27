package formrun

import (
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

type helpPair struct{ key, desc string }

func helps(bs []key.Binding) []helpPair {
	out := make([]helpPair, len(bs))
	for i, b := range bs {
		out[i] = helpPair{b.Help().Key, b.Help().Desc}
	}
	return out
}

func TestListKeys(t *testing.T) {
	four := ListKeys(4, 1)
	// C-IN-07: Ctrl-A (huh's SelectAll / SelectNone, which FieldsFilter lets
	// through) is named too.
	want := []helpPair{
		{"space", "pick"},
		{"↑/↓ ctrl+n/p", "move in list"},
		{"ctrl+a", "all/none"},
		{"tab/ctrl+j", "next field"},
		{"shift+tab/ctrl+k", "previous field"},
		{"enter", "save"},
		{"esc", "cancel"},
	}
	if got := helps(four); !slices.Equal(got, want) {
		t.Fatalf("ListKeys(4, 1) = %v, want %v", got, want)
	}
	if got := four[2].Keys(); !slices.Equal(got, listAllKeys) {
		t.Errorf("all/none keys = %v, want %v", got, listAllKeys)
	}
	if got, want := four[3].Keys(), slices.Concat([]string{"tab"}, ListNextKeys); !slices.Equal(got, want) {
		t.Errorf("next-field keys = %v, want %v", got, want)
	}
	if got, want := four[4].Keys(), slices.Concat([]string{"shift+tab"}, ListPrevKeys); !slices.Equal(got, want) {
		t.Errorf("previous-field keys = %v, want %v", got, want)
	}
	if got := four[5].Keys(); !slices.Equal(got, SubmitKeys) {
		t.Errorf("save keys = %v, want %v", got, SubmitKeys)
	}
	if got := four[6].Keys(); !slices.Equal(got, CancelKeys) {
		t.Errorf("cancel keys = %v, want %v", got, CancelKeys)
	}
	// The keys that move in the list are none of the keys that leave it.
	for _, k := range four[1].Keys() {
		if slices.Contains(ListNextKeys, k) || slices.Contains(ListPrevKeys, k) {
			t.Errorf("move-in-list binding holds %q, which leaves the list", k)
		}
	}
	one := ListKeys(1, 0)
	wantOne := []helpPair{want[0], want[1], want[2], want[5], want[6]}
	if got := helps(one); !slices.Equal(got, wantOne) {
		t.Errorf("ListKeys(1, 0) = %v, want %v", got, wantOne)
	}
	// C-WR-03 (D-03): the first field has no previous field and the last no next
	// one (FieldsFilter swallows those keys there), so the hint leaves them out.
	if got, w := helps(ListKeys(4, 0)), []helpPair{want[0], want[1], want[2], want[3], want[5], want[6]}; !slices.Equal(got, w) {
		t.Errorf("ListKeys(4, 0) = %v, want %v", got, w)
	}
	if got, w := helps(ListKeys(4, 3)), []helpPair{want[0], want[1], want[2], want[4], want[5], want[6]}; !slices.Equal(got, w) {
		t.Errorf("ListKeys(4, 3) = %v, want %v", got, w)
	}
	for pos, w := range map[int][]helpPair{
		0: {{"space", "pick"}, {"tab/ctrl+j", "next"}, {"enter", "save"}, {"esc", "cancel"}},
		1: {{"space", "pick"}, {"tab/ctrl+j", "next"}, {"shift+tab/ctrl+k", "prev"}, {"enter", "save"}, {"esc", "cancel"}},
		3: {{"space", "pick"}, {"shift+tab/ctrl+k", "prev"}, {"enter", "save"}, {"esc", "cancel"}},
	} {
		if got := helps(ShortListKeys(4, pos)); !slices.Equal(got, w) {
			t.Errorf("ShortListKeys(4, %d) = %v, want %v", pos, got, w)
		}
	}
}

// enabledKeys is every key of the bindings huh itself lists, and keeps enabled,
// for a filter-off multi-select alone in a form (as the checklists are).
func enabledKeys(t *testing.T) []string {
	t.Helper()
	var v []string
	ms := huh.NewMultiSelect[string]().Title("t").
		Options(huh.NewOption("a", "a"), huh.NewOption("b", "b")).Value(&v).Filterable(false)
	f := huh.NewForm(huh.NewGroup(ms))
	f.Init()
	var out []string
	for _, b := range ms.KeyBinds() {
		if b.Enabled() {
			out = append(out, b.Keys()...)
		}
	}
	return out
}

func TestChecklistKeys(t *testing.T) {
	ck := ChecklistKeys("register")
	if len(ck) < 2 {
		t.Fatalf("ChecklistKeys has %d bindings, want at least enter and esc", len(ck))
	}
	if got := helps(ck[len(ck)-2:]); !slices.Equal(got, []helpPair{{"enter", "register"}, {"esc", "cancel"}}) {
		t.Errorf("ChecklistKeys ends with %v, want enter register, esc cancel", got)
	}
	if got := ck[len(ck)-1].Keys(); !slices.Equal(got, CancelKeys) {
		t.Errorf("cancel keys = %v, want %v", got, CancelKeys)
	}
	var listed []string
	for _, b := range ck {
		listed = append(listed, b.Keys()...)
	}
	enabled := enabledKeys(t)
	if slices.Contains(enabled, "/") {
		t.Fatalf("huh keeps the / filter enabled with Filterable(false): %v", enabled)
	}
	for _, k := range enabled {
		if !slices.Contains(listed, k) {
			t.Errorf("huh acts on %q but the hint does not list it (hint keys %v)", k, listed)
		}
	}
	for _, k := range listed {
		if !slices.Contains(enabled, k) && !slices.Contains(CancelKeys, k) {
			t.Errorf("the hint lists %q, which does nothing (huh keys %v)", k, enabled)
		}
	}
	if got := helps(ck[:2]); !slices.Equal(got, []helpPair{{"space", "pick"}, {"↑/↓ ctrl+n/p", "move"}}) {
		t.Errorf("ChecklistKeys starts with %v, want space pick, ↑/↓ ctrl+n/p move", got)
	}
}

func TestHintedListNoFilter(t *testing.T) {
	slash := tea.KeyPressMsg{Code: '/', Text: "/"}
	space := tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	cases := []struct {
		name string
		wrap func(*huh.MultiSelect[string]) *HintedList
		keys []key.Binding
	}{
		{"NewHintedList", func(ms *huh.MultiSelect[string]) *HintedList { return NewHintedList(ms, 3, 1) }, ListKeys(3, 1)},
		{"NewChecklist", func(ms *huh.MultiSelect[string]) *HintedList { return NewChecklist(ms, "export") }, ChecklistKeys("export")},
	}
	for _, c := range cases {
		for _, inForm := range []bool{true, false} {
			name := c.name + "/alone"
			if inForm {
				name = c.name + "/in a form"
			}
			t.Run(name, func(t *testing.T) {
				var v []string
				ms := huh.NewMultiSelect[string]().Title("t").
					Options(huh.NewOption("a", "a"), huh.NewOption("b", "b")).Value(&v)
				w := c.wrap(ms)
				if inForm {
					huh.NewForm(huh.NewGroup(w)).Init()
				}
				w.Focus()
				m, _ := w.Update(slash)
				if m != huh.Model(w) {
					t.Errorf("Update returned %T, want the wrapper", m)
				}
				if len(v) != 0 {
					t.Errorf("/ changed the value to %v", v)
				}
				// With the filter open Space would not toggle; it must.
				w.Update(space)
				if !slices.Equal(v, []string{"a"}) {
					t.Errorf("space after / left the value %v, want [a]: the / filter opened", v)
				}
				if got, want := helps(w.KeyBinds()), helps(c.keys); !slices.Equal(got, want) {
					t.Errorf("KeyBinds = %v, want %v", got, want)
				}
				for _, b := range w.MultiSelect.KeyBinds() {
					if b.Enabled() && slices.Contains(b.Keys(), "/") {
						t.Errorf("huh's own keymap keeps %v enabled", b.Keys())
					}
				}
			})
		}
	}
}

// TestHintedListNarrow: on a terminal too narrow for the full list hint (80
// columns), a list in a multi-field form shows ShortListKeys, which still ends
// with `enter save` and `esc cancel` instead of losing them to huh's ellipsis;
// on a wide terminal it shows the full ListKeys.
func TestHintedListNarrow(t *testing.T) {
	short := ShortListKeys(4, 1)
	if w := HintWidth(short); w == 0 || w > 78 {
		t.Errorf("ShortListKeys(4, 1) is %d columns wide, want 1..78", w)
	}
	if w := HintWidth(ListKeys(4, 1)); w <= 80 {
		t.Errorf("ListKeys(4, 1) is %d columns wide; the test assumes it does not fit 80", w)
	}
	got := helps(short)
	for _, want := range []helpPair{{"space", "pick"}, {"tab/ctrl+j", "next"}, {"shift+tab/ctrl+k", "prev"}, {"enter", "save"}, {"esc", "cancel"}} {
		if !slices.Contains(got, want) {
			t.Errorf("ShortListKeys(4, 1) = %v, lacks %v", got, want)
		}
	}
	full := helps(ListKeys(4, 1))
	// Every key the short hint names is a key the full hint binds to the same act.
	for _, b := range short {
		var bound bool
		for _, f := range ListKeys(4, 1) {
			if slices.Equal(f.Keys(), b.Keys()) {
				bound = true
			}
		}
		if !bound {
			t.Errorf("short entry %v binds %v, which no ListKeys entry binds", b.Help(), b.Keys())
		}
	}
	// One field: the short hint is the full one without Ctrl-A, which fits 80.
	one := helps(ShortListKeys(1, 0))
	if w := HintWidth(ShortListKeys(1, 0)); w > 78 || !slices.Equal(one, []helpPair{{"space", "pick"}, {"↑/↓ ctrl+n/p", "move in list"}, {"enter", "save"}, {"esc", "cancel"}}) {
		t.Errorf("ShortListKeys(1, 0) = %v (%d columns), want ListKeys(1, 0) without ctrl+a within 78", one, w)
	}
	// Ctrl-A is named only while it fits (C-IN-07): between the widths of the
	// full hint with and without it, the hint drops just that entry.
	var mid []helpPair
	for _, p := range full {
		if p.key != "ctrl+a" {
			mid = append(mid, p)
		}
	}

	for _, c := range []struct {
		width int
		want  []helpPair
	}{{80, got}, {130, mid}, {200, full}} {
		var v []string
		var s string
		ms := huh.NewMultiSelect[string]().Title("t").Options(huh.NewOption("a", "a")).Value(&v)
		w := NewHintedList(ms, 4, 1)
		f := huh.NewForm(huh.NewGroup(w, huh.NewInput().Title("i").Value(&s)))
		f.Init()
		f.Update(tea.WindowSizeMsg{Width: c.width, Height: 40})
		if h := helps(w.KeyBinds()); !slices.Equal(h, c.want) {
			t.Errorf("width %d: KeyBinds = %v, want %v", c.width, h, c.want)
		}
		// The footer huh draws for the focused list keeps save and cancel.
		if view := ansi.Strip(f.View()); !strings.Contains(view, "enter save") || !strings.Contains(view, "esc cancel") {
			t.Errorf("width %d: the footer lost save or cancel:\n%s", c.width, view)
		}
	}
}
