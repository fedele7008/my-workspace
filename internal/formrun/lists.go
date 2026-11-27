package formrun

import (
	"slices"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

// The help line under a list field must describe the bindings that really act
// (D-03). huh's own footer for a multi-select would say "/ filter" and "enter
// confirm": the filter is hidden from the forms' hints (and its Esc would cancel
// the whole form, Esc being the runner's Quit), and Enter saves the form here. So
// every list is wrapped (HintedList) with its filter switched off and a footer
// built from the same key lists FieldsFilter and huh act on.

// The keys huh v2.0.3's multi-select acts on with its filter off (keymap.go
// NewDefaultKeyMap): Toggle, Up and Down. j/k and x are huh's aliases; the hint
// names the usual keys and binds the aliases too, so the binding holds every key
// that really acts.
var (
	listToggleKeys = []string{"space", "x"}
	listMoveKeys   = []string{"up", "down", "ctrl+p", "ctrl+n", "k", "j"}
	listAllKeys    = []string{"ctrl+a"} // huh's SelectAll / SelectNone
)

// ListKeys is the hint line under a list field at position pos (0-based) of a
// form with fields fields: pick, move in the list, next field (unless the list is
// the last field), previous field (unless it is the first), save and cancel. On
// the last field FieldsFilter swallows Ctrl-J and huh's Tab does nothing, and on
// the first one the same holds for Ctrl-K and Shift-Tab, so naming them there
// would describe keys that do not act (D-03). The field-move entries hold exactly
// the keys FieldsFilter treats as leaving a list: Tab and ListNextKeys,
// Shift-Tab and ListPrevKeys.
func ListKeys(fields, pos int) []key.Binding {
	out := []key.Binding{
		key.NewBinding(key.WithKeys(listToggleKeys...), key.WithHelp("space", "pick")),
		key.NewBinding(key.WithKeys(listMoveKeys...), key.WithHelp("↑/↓ ctrl+n/p", "move in list")),
	}
	out = append(out, fieldMoves(fields, pos, "next field", "previous field")...)
	return append(out,
		key.NewBinding(key.WithKeys(SubmitKeys...), key.WithHelp("enter", "save")),
		key.NewBinding(key.WithKeys(CancelKeys...), key.WithHelp("esc", "cancel")),
	)
}

// fieldMoves are the next and previous field entries that act for a list at pos
// of fields fields, worded next and prev.
func fieldMoves(fields, pos int, next, prev string) []key.Binding {
	var out []key.Binding
	if fields > 1 && pos < fields-1 {
		out = append(out, key.NewBinding(key.WithKeys(slices.Concat([]string{"tab"}, ListNextKeys)...), key.WithHelp("tab/ctrl+j", next)))
	}
	if fields > 1 && pos > 0 {
		out = append(out, key.NewBinding(key.WithKeys(slices.Concat([]string{"shift+tab"}, ListPrevKeys)...), key.WithHelp("shift+tab/ctrl+k", prev)))
	}
	return out
}

// ShortListKeys is ListKeys for a terminal too narrow to show it in full (huh
// cuts a footer at the terminal width, so the full hint would lose `enter save`
// and `esc cancel` on 80 columns): the field moves in short words and no
// move-in-list entry (the arrows and Ctrl-N/P still act). Every entry binds the
// same keys as its ListKeys entry, and a move that does not act at pos is left
// out the same way. With one field ListKeys fits and is returned.
func ShortListKeys(fields, pos int) []key.Binding {
	if fields <= 1 {
		return ListKeys(fields, pos)
	}
	out := []key.Binding{key.NewBinding(key.WithKeys(listToggleKeys...), key.WithHelp("space", "pick"))}
	out = append(out, fieldMoves(fields, pos, "next", "prev")...)
	return append(out,
		key.NewBinding(key.WithKeys(SubmitKeys...), key.WithHelp("enter", "save")),
		key.NewBinding(key.WithKeys(CancelKeys...), key.WithHelp("esc", "cancel")),
	)
}

// HintWidth is the number of columns huh's footer needs to show bs in full.
func HintWidth(bs []key.Binding) int {
	return lipgloss.Width(help.New().ShortHelpView(bs))
}

// ChecklistKeys is the hint line of a checklist alone in its form (repo scan,
// export working trees): pick, move, select all or none (huh keeps Ctrl-A enabled
// with the filter off: SelectAll when not every row is ticked, SelectNone when
// all are), Enter with the given meaning, and cancel.
func ChecklistKeys(enter string) []key.Binding {
	return []key.Binding{
		key.NewBinding(key.WithKeys(listToggleKeys...), key.WithHelp("space", "pick")),
		key.NewBinding(key.WithKeys(listMoveKeys...), key.WithHelp("↑/↓ ctrl+n/p", "move")),
		key.NewBinding(key.WithKeys(listAllKeys...), key.WithHelp("ctrl+a", "all/none")),
		key.NewBinding(key.WithKeys(SubmitKeys...), key.WithHelp("enter", enter)),
		key.NewBinding(key.WithKeys(CancelKeys...), key.WithHelp("esc", "cancel")),
	}
}

// HintedList is a huh multi-select whose footer is Keys (ListKeys or
// ChecklistKeys) and whose hidden filter is off. Like HintedInput, it overrides
// KeyBinds and delegates everything else to the field. When Short is set and the
// form is narrower than Keys, the footer is Short instead.
type HintedList struct {
	*huh.MultiSelect[string]
	Keys  []key.Binding
	Short []key.Binding
	width int
}

// NewHintedList wraps ms, the list field at position pos (0-based) of a form
// with fields fields: its filter is switched off and its footer is
// ListKeys(fields, pos), or ShortListKeys(fields, pos) on a terminal too narrow
// for it.
func NewHintedList(ms *huh.MultiSelect[string], fields, pos int) *HintedList {
	return &HintedList{MultiSelect: noFilter(ms), Keys: ListKeys(fields, pos), Short: ShortListKeys(fields, pos)}
}

// NewChecklist wraps ms, a checklist alone in its form: its filter is switched
// off and its footer is ChecklistKeys(enter).
func NewChecklist(ms *huh.MultiSelect[string], enter string) *HintedList {
	return &HintedList{MultiSelect: noFilter(ms), Keys: ChecklistKeys(enter)}
}

// noFilter switches ms's filter off. huh disables the filter's key bindings only
// when a keymap is applied (a form does that when it is built), so one is applied
// here as well: the field is right even before, or without, its form.
func noFilter(ms *huh.MultiSelect[string]) *huh.MultiSelect[string] {
	ms.Filterable(false)
	ms.WithKeyMap(huh.NewDefaultKeyMap())
	return ms
}

// KeyBinds is the hint line of the field: Keys, or Short when the field (as wide
// as the form's footer) is too narrow for Keys.
func (h *HintedList) KeyBinds() []key.Binding {
	if h.Short != nil && h.width > 0 && HintWidth(h.Keys) > h.width {
		return h.Short
	}
	return h.Keys
}

// WithWidth sizes the multi-select and records the width for KeyBinds. huh's
// group gives its fields and its footer the same width.
func (h *HintedList) WithWidth(width int) huh.Field {
	h.MultiSelect.WithWidth(width)
	h.width = width
	return h
}

// Update delegates to the multi-select and returns the wrapper itself, so huh
// keeps the wrapper (and its hint) in the group.
func (h *HintedList) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	m, cmd := h.MultiSelect.Update(msg)
	if ms, ok := m.(*huh.MultiSelect[string]); ok {
		h.MultiSelect = ms
	}
	return h, cmd
}
