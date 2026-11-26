package formrun

import (
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// RED scaffold: the names exist so the tests compile; the behaviour follows.

func ListKeys(fields int) []key.Binding { return nil }

func ChecklistKeys(enter string) []key.Binding { return nil }

type HintedList struct {
	*huh.MultiSelect[string]
	Keys []key.Binding
}

func NewHintedList(ms *huh.MultiSelect[string], fields int) *HintedList {
	return &HintedList{MultiSelect: ms}
}

func NewChecklist(ms *huh.MultiSelect[string], enter string) *HintedList {
	return &HintedList{MultiSelect: ms}
}

func (h *HintedList) KeyBinds() []key.Binding { return h.Keys }

func (h *HintedList) Update(msg tea.Msg) (huh.Model, tea.Cmd) { return h.MultiSelect.Update(msg) }
