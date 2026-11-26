package formrun

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

func TestFieldKeys(t *testing.T) {
	one := FieldKeys(1)
	if len(one) != 2 {
		t.Fatalf("FieldKeys(1) has %d bindings, want save and cancel", len(one))
	}
	if h := one[0].Help(); h.Desc != "save" {
		t.Errorf("FieldKeys(1)[0] = %+v, want save", h)
	}
	three := FieldKeys(3)
	if len(three) != 3 {
		t.Fatalf("FieldKeys(3) has %d bindings, want move, save and cancel", len(three))
	}
	for i, want := range []string{"move", "save", "cancel"} {
		if got := three[i].Help().Desc; got != want {
			t.Errorf("FieldKeys(3)[%d] = %q, want %q", i, got, want)
		}
	}
	if got, want := three[0].Keys(), slices.Concat(PrevKeys, NextKeys); !slices.Equal(got, want) {
		t.Errorf("move keys = %v, want %v", got, want)
	}
	if got := three[1].Keys(); !slices.Equal(got, SubmitKeys) {
		t.Errorf("save keys = %v, want %v", got, SubmitKeys)
	}
	if got := three[2].Keys(); !slices.Equal(got, CancelKeys) {
		t.Errorf("cancel keys = %v, want %v", got, CancelKeys)
	}
}

// fieldsForm is a started form over fields with a helper that focuses field i.
func fieldsForm(t *testing.T, fields ...huh.Field) (*huh.Form, func(int)) {
	t.Helper()
	f := huh.NewForm(huh.NewGroup(fields...))
	f.Init()
	idx := func() int {
		cur := f.GetFocusedField()
		for i, x := range fields {
			if x == cur {
				return i
			}
		}
		return -1
	}
	focus := func(i int) {
		t.Helper()
		for n := 0; n <= len(fields) && idx() != i; n++ {
			if idx() < i {
				f.NextField()
			} else {
				f.PrevField()
			}
		}
		if idx() != i {
			t.Fatalf("could not focus field %d", i)
		}
	}
	return f, focus
}

func indexOfField(fields []huh.Field, f huh.Field) int {
	for i, x := range fields {
		if x == f {
			return i
		}
	}
	return -1
}

func TestFieldsFilterInputs(t *testing.T) {
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	down := tea.KeyPressMsg{Code: tea.KeyDown}
	up := tea.KeyPressMsg{Code: tea.KeyUp}
	build := func(bad int) (*huh.Form, []huh.Field, func(int), func(tea.Model, tea.Msg) tea.Msg) {
		values := make([]string, 3)
		var fields []huh.Field
		var checks []func() error
		for i := range values {
			fields = append(fields, huh.NewInput().Title("f").Value(&values[i]))
			checks = append(checks, func() error {
				if i == bad {
					return errInvalid
				}
				return nil
			})
		}
		f, focus := fieldsForm(t, fields...)
		return f, fields, focus, FieldsFilter(f, fields, checks, make([]bool, 3))
	}

	t.Run("down moves to the next field", func(t *testing.T) {
		f, fields, focus, filter := build(-1)
		focus(0)
		if _, ok := filter(nil, down).(tea.BatchMsg); !ok {
			t.Errorf("down did not return the move batch")
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 1 {
			t.Errorf("focus = field %d, want 1", got)
		}
	})
	t.Run("up on the first field is dropped", func(t *testing.T) {
		_, _, focus, filter := build(-1)
		focus(0)
		if msg := filter(nil, up); msg != nil {
			t.Errorf("up on the first field returned %v, want it dropped", msg)
		}
	})
	t.Run("down from an invalid field becomes a Tab", func(t *testing.T) {
		f, fields, focus, filter := build(1)
		focus(1)
		msg, ok := filter(nil, down).(tea.KeyPressMsg)
		if !ok || msg.String() != "tab" {
			t.Fatalf("down returned %v, want a Tab for huh to validate", msg)
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 1 {
			t.Errorf("focus = field %d, want it kept on 1", got)
		}
	})
	t.Run("enter with every check passing submits", func(t *testing.T) {
		f, _, focus, filter := build(-1)
		focus(1)
		msg := filter(nil, enter)
		if _, ok := msg.(tea.KeyPressMsg); ok || msg == nil {
			t.Errorf("enter returned %T, want a message that ends the form", msg)
		}
		if f.State != huh.StateCompleted {
			t.Errorf("form state = %v, want completed", f.State)
		}
	})
	t.Run("enter with field 2 invalid refocuses field 2", func(t *testing.T) {
		f, fields, focus, filter := build(2)
		focus(0)
		if _, ok := filter(nil, enter).(tea.BatchMsg); !ok {
			t.Errorf("enter did not return the walk-and-Enter batch")
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 2 || f.State != huh.StateNormal {
			t.Errorf("focus = field %d, state %v; want field 2, normal", got, f.State)
		}
	})
}

type invalidErr struct{}

func (invalidErr) Error() string { return "invalid" }

var errInvalid error = invalidErr{}

func TestFieldsFilterListField(t *testing.T) {
	var name string
	var picked []string
	input := huh.NewInput().Title("name").Value(&name)
	list := huh.NewMultiSelect[string]().Title("pick").
		Options(huh.NewOption("a", "a"), huh.NewOption("b", "b")).Value(&picked)
	fields := []huh.Field{input, list}
	f, focus := fieldsForm(t, fields...)
	filter := FieldsFilter(f, fields, []func() error{func() error { return nil }, nil}, []bool{false, true})

	focus(1)
	for _, k := range []tea.KeyPressMsg{
		{Code: tea.KeyDown}, {Code: tea.KeyUp},
		{Code: 'n', Mod: tea.ModCtrl}, {Code: 'p', Mod: tea.ModCtrl},
	} {
		if got := filter(nil, k); got != tea.Msg(k) {
			t.Errorf("%s on the list field returned %v, want it unchanged", k.String(), got)
		}
	}
	shiftTab := tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	if got := filter(nil, shiftTab); got != tea.Msg(shiftTab) {
		t.Errorf("shift+tab on the list field returned %v, want it unchanged for huh to move back", got)
	}
	f.PrevField()
	if got := indexOfField(fields, f.GetFocusedField()); got != 0 {
		t.Fatalf("PrevField left focus on field %d, want the input", got)
	}
	if _, ok := filter(nil, tea.KeyPressMsg{Code: tea.KeyDown}).(tea.BatchMsg); !ok {
		t.Errorf("down on the input did not move to the list field")
	}
	if got := indexOfField(fields, f.GetFocusedField()); got != 1 {
		t.Errorf("focus = field %d, want the list field", got)
	}
	msg := filter(nil, tea.KeyPressMsg{Code: tea.KeyEnter})
	if _, ok := msg.(tea.KeyPressMsg); ok || msg == nil {
		t.Errorf("enter returned %T, want a message that ends the form", msg)
	}
	if f.State != huh.StateCompleted {
		t.Errorf("form state = %v, want completed", f.State)
	}
}

// TestFieldsFilterListKeys: inside a list field Ctrl-J and Ctrl-K leave the list
// like Tab and Shift-Tab (D-02), with the same edge and check rules as the other
// fields; the arrows and Ctrl-N/P stay with the list's own cursor.
func TestFieldsFilterListKeys(t *testing.T) {
	ctrlJ := tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}
	ctrlK := tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}
	// build makes a form whose fields are inputs except a list at position at;
	// listBad makes the list's check fail.
	build := func(n, at int, listBad bool) (*huh.Form, []huh.Field, func(int), func(tea.Model, tea.Msg) tea.Msg) {
		values := make([]string, n)
		var picked []string
		var fields []huh.Field
		checks := make([]func() error, n)
		list := make([]bool, n)
		for i := range n {
			if i == at {
				fields = append(fields, huh.NewMultiSelect[string]().Title("pick").
					Options(huh.NewOption("a", "a"), huh.NewOption("b", "b")).Value(&picked))
				list[i] = true
				checks[i] = func() error {
					if listBad {
						return errInvalid
					}
					return nil
				}
				continue
			}
			fields = append(fields, huh.NewInput().Title("f").Value(&values[i]))
		}
		f, focus := fieldsForm(t, fields...)
		return f, fields, focus, FieldsFilter(f, fields, checks, list)
	}

	t.Run("ctrl+j leaves the list for the next field", func(t *testing.T) {
		f, fields, focus, filter := build(3, 1, false)
		focus(1)
		if _, ok := filter(nil, ctrlJ).(tea.BatchMsg); !ok {
			t.Errorf("ctrl+j on the list did not return the move batch")
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 2 {
			t.Errorf("focus = field %d, want 2", got)
		}
	})
	t.Run("ctrl+k leaves the list for the previous field", func(t *testing.T) {
		f, fields, focus, filter := build(3, 1, false)
		focus(1)
		if _, ok := filter(nil, ctrlK).(tea.BatchMsg); !ok {
			t.Errorf("ctrl+k on the list did not return the move batch")
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 0 {
			t.Errorf("focus = field %d, want 0", got)
		}
	})
	t.Run("arrows and ctrl+n/p stay in the list", func(t *testing.T) {
		f, fields, focus, filter := build(3, 1, false)
		focus(1)
		for _, k := range []tea.KeyPressMsg{
			{Code: tea.KeyDown}, {Code: 'n', Mod: tea.ModCtrl},
			{Code: tea.KeyUp}, {Code: 'p', Mod: tea.ModCtrl},
		} {
			if got := filter(nil, k); got != tea.Msg(k) {
				t.Errorf("%s on the list returned %v, want it unchanged", k.String(), got)
			}
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 1 {
			t.Errorf("focus = field %d, want it kept on the list", got)
		}
	})
	t.Run("ctrl+k on a first-field list is dropped", func(t *testing.T) {
		f, fields, focus, filter := build(3, 0, false)
		focus(0)
		if msg := filter(nil, ctrlK); msg != nil {
			t.Errorf("ctrl+k on the first field returned %v, want it dropped", msg)
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 0 {
			t.Errorf("focus = field %d, want 0", got)
		}
	})
	t.Run("ctrl+j on a last-field list is dropped", func(t *testing.T) {
		f, fields, focus, filter := build(3, 2, false)
		focus(2)
		if msg := filter(nil, ctrlJ); msg != nil {
			t.Errorf("ctrl+j on the last field returned %v, want it dropped", msg)
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 2 || f.State != huh.StateNormal {
			t.Errorf("focus = field %d, state %v; want field 2, normal", got, f.State)
		}
	})
	t.Run("ctrl+j from an invalid list becomes a Tab", func(t *testing.T) {
		f, fields, focus, filter := build(3, 1, true)
		focus(1)
		msg, ok := filter(nil, ctrlJ).(tea.KeyPressMsg)
		if !ok || msg.String() != "tab" {
			t.Fatalf("ctrl+j returned %v, want a Tab for huh to validate", msg)
		}
		if got := indexOfField(fields, f.GetFocusedField()); got != 1 {
			t.Errorf("focus = field %d, want it kept on 1", got)
		}
	})
}
