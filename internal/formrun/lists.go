package formrun

import (
	"slices"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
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

// ListKeys is the hint line under a list field of a multi-field form: pick, move
// in the list, next and previous field (only when there is more than one field),
// save and cancel. The field-move entries hold exactly the keys FieldsFilter
// treats as leaving a list: Tab and ListNextKeys, Shift-Tab and ListPrevKeys.
func ListKeys(fields int) []key.Binding {
	out := []key.Binding{
		key.NewBinding(key.WithKeys(listToggleKeys...), key.WithHelp("space", "pick")),
		key.NewBinding(key.WithKeys(listMoveKeys...), key.WithHelp("↑/↓ ctrl+n/p", "move in list")),
	}
	if fields > 1 {
		out = append(out,
			key.NewBinding(key.WithKeys(slices.Concat([]string{"tab"}, ListNextKeys)...), key.WithHelp("tab/ctrl+j", "next field")),
			key.NewBinding(key.WithKeys(slices.Concat([]string{"shift+tab"}, ListPrevKeys)...), key.WithHelp("shift+tab/ctrl+k", "previous field")),
		)
	}
	return append(out,
		key.NewBinding(key.WithKeys(SubmitKeys...), key.WithHelp("enter", "save")),
		key.NewBinding(key.WithKeys(CancelKeys...), key.WithHelp("esc", "cancel")),
	)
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
// KeyBinds and delegates everything else to the field.
type HintedList struct {
	*huh.MultiSelect[string]
	Keys []key.Binding
}

// NewHintedList wraps ms, a list field of a form with fields fields: its filter
// is switched off and its footer is ListKeys(fields).
func NewHintedList(ms *huh.MultiSelect[string], fields int) *HintedList {
	return &HintedList{MultiSelect: noFilter(ms), Keys: ListKeys(fields)}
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

// KeyBinds is the hint line of the field.
func (h *HintedList) KeyBinds() []key.Binding { return h.Keys }

// Update delegates to the multi-select and returns the wrapper itself, so huh
// keeps the wrapper (and its hint) in the group.
func (h *HintedList) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	m, cmd := h.MultiSelect.Update(msg)
	if ms, ok := m.(*huh.MultiSelect[string]); ok {
		h.MultiSelect = ms
	}
	return h, cmd
}

// RED scaffold (replaced in the GREEN commit).
func ShortListKeys(int) []key.Binding { return nil }

func HintWidth([]key.Binding) int { return 0 }
