package repoaddon

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// cloneRows is n scan rows under /h/w, named c1..cn.
func cloneRows(n int) []scanRow {
	rows := make([]scanRow, n)
	for i := range rows {
		rows[i].Path = filepath.Join("/h", "w", fmt.Sprintf("c%d", i+1))
		rows[i].Project = "p"
	}
	return rows
}

// sizedForm builds the scan multi-select and drives it the way the program does:
// every window-size message goes through formFilter(fit) before Update.
func sizedForm(t *testing.T, n int) (view func() string, size func(w, h int), update func(tea.Msg)) {
	t.Helper()
	var chosen []string
	form, fit := cloneSelectForm(cloneRows(n), "/h", &chosen)
	_ = form.Init() // its command is not run: Group.Init focuses the field itself
	filter := formFilter(fit)
	update = func(msg tea.Msg) {
		if msg = filter(nil, msg); msg != nil {
			form.Update(msg)
		}
	}
	size = func(w, h int) { update(tea.WindowSizeMsg{Width: w, Height: h}) }
	view = func() string { return ansi.Strip(form.View()) }
	return view, size, update
}

func wantRows(t *testing.T, view string, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		row := fmt.Sprintf("~/w/c%d", i)
		if got := strings.Count(view, row); got != 1 {
			t.Errorf("%q drawn %d times, want once:\n%s", row, got, view)
		}
	}
}

// TestCloneSelectView pins G-02-2: every option row renders (huh v2.0.3 drew N-1
// rows, and none for one option, when no height was set), also where the title
// wraps, when the terminal is shorter than the list, and after it grows back.
func TestCloneSelectView(t *testing.T) {
	for _, n := range []int{1, 2, 5} {
		for _, width := range []int{100, 18} {
			t.Run(fmt.Sprintf("N=%d/width=%d", n, width), func(t *testing.T) {
				view, size, _ := sizedForm(t, n)
				size(width, 30)
				v := view()
				wantRows(t, v, n)
				if width == 18 && strings.Contains(v, cloneSelectTitle) {
					t.Errorf("the title is on one line at width %d, so the narrow case does not wrap it:\n%s", width, v)
				}
			})
		}
	}

	t.Run("short terminal scrolls to the last option", func(t *testing.T) {
		view, size, update := sizedForm(t, 10)
		size(100, 8)
		for range 9 {
			update(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		if v := view(); !strings.Contains(v, "~/w/c10") {
			t.Errorf("the tenth option is not drawn after nine Down keys:\n%s", v)
		}
	})

	t.Run("regrow", func(t *testing.T) {
		view, size, _ := sizedForm(t, 5)
		size(100, 4)
		size(100, 30)
		wantRows(t, view(), 5)
	})
}

// TestFormFilter: the filter reports the width of a resize to its hook, passes
// every message on unchanged, and drops Ctrl-Z (ignored on purpose, UAT G-02-1).
func TestFormFilter(t *testing.T) {
	f := formFilter(nil)
	same := []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyEnter},
		tea.KeyPressMsg{Code: tea.KeyEscape},
		tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl},
		tea.KeyPressMsg{Code: tea.KeyDown},
		tea.KeyPressMsg{Code: 'x', Text: "x"},
	}
	for _, m := range same {
		if got := f(nil, m); got != m {
			t.Errorf("%v came back as %v, want unchanged", m, got)
		}
	}
	if got := f(nil, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}); got != nil {
		t.Errorf("ctrl+z came back as %v, want it dropped (nil)", got)
	}

	var widths []int
	f = formFilter(func(w int) { widths = append(widths, w) })
	ws := tea.WindowSizeMsg{Width: 77, Height: 9}
	if got := f(nil, ws); got != ws {
		t.Errorf("a window-size message came back as %v, want unchanged", got)
	}
	if len(widths) != 1 || widths[0] != 77 {
		t.Errorf("hook calls = %v, want [77]", widths)
	}
	if got := formFilter(nil)(nil, ws); got != ws {
		t.Errorf("with a nil hook a window-size message came back as %v", got)
	}
}
