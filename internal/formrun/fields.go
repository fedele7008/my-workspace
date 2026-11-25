package formrun

import (
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// The keys of the multi-field forms.
var (
	PrevKeys   = []string{"up", "ctrl+k", "ctrl+p"}
	NextKeys   = []string{"down", "ctrl+j", "ctrl+n"}
	SubmitKeys = []string{"enter"}
	CancelKeys = []string{"esc", "ctrl+c"}
)

// FieldKeys is the hint line under a multi-field form.
func FieldKeys(fields int) []key.Binding { return nil }

// HintedInput is a huh input whose footer is FieldKeys.
type HintedInput struct {
	*huh.Input
	Fields int
}

// NewHintedInput wraps in so its footer is FieldKeys(fields).
func NewHintedInput(in *huh.Input, fields int) *HintedInput {
	return &HintedInput{Input: in, Fields: fields}
}

// Redrawn is a message that changes nothing.
type Redrawn struct{}

// FieldsFilter is the message filter of a multi-field form.
func FieldsFilter(f *huh.Form, fields []huh.Field, checks []func() error, list []bool) func(tea.Model, tea.Msg) tea.Msg {
	return func(_ tea.Model, msg tea.Msg) tea.Msg { return msg }
}
