package formrun

import (
	"slices"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// The keys of the multi-field forms. FieldsFilter acts on PrevKeys, NextKeys and
// SubmitKeys; CancelKeys are the runner's Quit binding. FieldKeys draws the hint
// line from these same lists.
var (
	PrevKeys   = []string{"up", "ctrl+k", "ctrl+p"}
	NextKeys   = []string{"down", "ctrl+j", "ctrl+n"}
	SubmitKeys = []string{"enter"}
	CancelKeys = []string{"esc", "ctrl+c"}
)

// The keys that leave a list field (a multi-select) for the previous or next
// field. They are the part of PrevKeys and NextKeys that does not also move the
// list's own cursor: inside a list, Up/Down and Ctrl-P/Ctrl-N move its cursor,
// so only Ctrl-K and Ctrl-J (with Shift-Tab and Tab) move between fields (D-02).
var (
	ListPrevKeys = []string{"ctrl+k"}
	ListNextKeys = []string{"ctrl+j"}
)

// FieldKeys is the hint line under a multi-field form: move (only when there is
// more than one field), save and cancel. huh's own footer would say "enter next"
// and "shift+tab back", which are not what these forms do.
func FieldKeys(fields int) []key.Binding {
	var out []key.Binding
	if fields > 1 {
		out = append(out, key.NewBinding(key.WithKeys(slices.Concat(PrevKeys, NextKeys)...), key.WithHelp("↑/↓ ctrl+n/p ctrl+j/k", "move")))
	}
	return append(out,
		key.NewBinding(key.WithKeys(SubmitKeys...), key.WithHelp("enter", "save")),
		key.NewBinding(key.WithKeys(CancelKeys...), key.WithHelp("esc", "cancel")),
	)
}

// HintedInput is a huh input whose footer is FieldKeys. huh enables its own
// Prev/Next/Submit bindings by the field's position and never shows Quit, so its
// keymap alone cannot give a stable, true hint; the wrapper overrides KeyBinds and
// delegates everything else to the input.
type HintedInput struct {
	*huh.Input
	Fields int
}

// NewHintedInput wraps in so its footer is FieldKeys(fields).
func NewHintedInput(in *huh.Input, fields int) *HintedInput {
	return &HintedInput{Input: in, Fields: fields}
}

// KeyBinds is the hint line of the form.
func (h *HintedInput) KeyBinds() []key.Binding { return FieldKeys(h.Fields) }

// Update delegates to the input and returns the wrapper itself, so huh keeps the
// wrapper (and its hint) in the group.
func (h *HintedInput) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	m, cmd := h.Input.Update(msg)
	if in, ok := m.(*huh.Input); ok {
		h.Input = in
	}
	return h, cmd
}

// Redrawn is a message that changes nothing: it makes the event loop draw the
// form once more before the message that follows it in a sequence.
type Redrawn struct{}

// FieldsFilter is the Bubble Tea message filter of the full-screen multi-field
// forms. It keeps FormFilter's rules and adds the form keys:
//
//   - Down, Ctrl-J and Ctrl-N go to the next field, Up, Ctrl-K and Ctrl-P to the
//     previous one. The text input never sees them, so Ctrl-K cannot kill the
//     rest of a prefilled value (movement wins over kill-line). Leaving a field
//     downward is checked like huh's Tab: an invalid field keeps the focus and
//     shows its error. Down on the last field and Up on the first do nothing:
//     huh would submit on a Tab at the end.
//   - Enter submits from any field, but only when every field passes its rule;
//     otherwise focus goes to the first invalid field and its error is shown, and
//     nothing is submitted.
//   - Inside a list field (list[i] true: a multi-select) Up/Down and Ctrl-N/P
//     move its own cursor and reach it unchanged, and Space toggles. Ctrl-J/K
//     (ListNextKeys, ListPrevKeys), Tab and Shift-Tab move between fields, with
//     the same edge and check rules as above (D-02).
//
// Esc and Ctrl-C are huh's Quit binding (see runBody). fields are the inputs of f
// in order; checks[i] returns field i's current validation error (a nil func, or
// one that returns nil, is a field with no rule); list marks the list fields. The
// filter runs on the program's event loop before Update, so it may move focus
// itself without racing the form.
func FieldsFilter(f *huh.Form, fields []huh.Field, checks []func() error, list []bool) func(tea.Model, tea.Msg) tea.Msg {
	base := FormFilter(nil)
	focused := func() int {
		cur := f.GetFocusedField()
		for i, fl := range fields {
			if fl == cur {
				return i
			}
		}
		return -1
	}
	check := func(i int) error {
		if i < 0 || i >= len(checks) || checks[i] == nil {
			return nil
		}
		return checks[i]()
	}
	isList := func(i int) bool { return i >= 0 && i < len(list) && list[i] }
	return func(m tea.Model, msg tea.Msg) tea.Msg {
		msg = base(m, msg)
		k, ok := msg.(tea.KeyPressMsg)
		if !ok {
			return msg
		}
		switch name := k.String(); {
		case slices.Contains(PrevKeys, name):
			cur := focused()
			if isList(cur) && !slices.Contains(ListPrevKeys, name) {
				return msg
			}
			if cur == 0 {
				return nil
			}
			if cur < 0 {
				return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
			}
			return moveFocus(f.PrevField)
		case slices.Contains(NextKeys, name):
			cur := focused()
			if isList(cur) && !slices.Contains(ListNextKeys, name) {
				return msg
			}
			if cur == len(fields)-1 {
				return nil
			}
			if cur < 0 || check(cur) != nil {
				// huh's own Tab: it checks the field it leaves and shows the error.
				return tea.KeyPressMsg{Code: tea.KeyTab}
			}
			return moveFocus(f.NextField)
		case slices.Contains(SubmitKeys, name):
			first := -1
			for i := range fields {
				if check(i) != nil {
					first = i
					break
				}
			}
			if first < 0 {
				return submitForm(f)
			}
			cur := focused()
			if cur < 0 || cur == first {
				return msg // huh validates the field and shows its error
			}
			// Move to the first invalid field, then press Enter there so huh
			// validates it and draws the error. The moves are made here, at once,
			// not as queued keys: a queued key would be read by the field that is
			// still focused.
			var cmds []tea.Cmd
			for n := 0; cur != first && n < len(fields); n++ {
				if cur < first {
					cmds = append(cmds, f.NextField())
				} else {
					cmds = append(cmds, f.PrevField())
				}
				cur = focused()
			}
			cmds = append(cmds, func() tea.Msg { return tea.KeyPressMsg{Code: tea.KeyEnter} })
			return tea.BatchMsg(cmds)
		}
		return msg
	}
}

// moveFocus moves the focus of a form with step, which is f.NextField or f.PrevField,
// at once, and returns the message that gets the commands step produced run and
// the form drawn. The move is made here, on the event loop, and not by queueing
// a Tab: a queued Tab moves focus only when huh's follow-up message arrives, so
// a key typed right after it would still land in the field that was left.
func moveFocus(step func() tea.Cmd) tea.Msg {
	redraw := func() tea.Msg { return Redrawn{} }
	return tea.BatchMsg{step(), redraw}
}

// submitForm submits f the way huh does when Enter is pressed on its last field,
// so the form's last frame is erased from the terminal, and returns the message
// that ends the program. If huh refuses (a field still carries an error) the
// program is ended without the erase: the values were already checked.
func submitForm(f *huh.Form) tea.Msg {
	cmd := f.NextGroup()
	if f.State != huh.StateCompleted || cmd == nil {
		return tea.QuitMsg{}
	}
	// A sequence is delivered in order and each message is processed, with its
	// redraw, before the next is read: the blank view is drawn, then Quit.
	return tea.Sequence(func() tea.Msg { return Redrawn{} }, cmd)()
}
