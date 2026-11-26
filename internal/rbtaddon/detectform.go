package rbtaddon

import (
	"os"

	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
)

// RED stub of the pre-post checklist.

type detectItem struct {
	ID, Label string
	Ticked    bool
}

const detectTitle = ""

var runDetectPrompt = func(tty *os.File, title string, items []detectItem) ([]string, error) {
	return detectPrompt(tty, title, items)
}

var runDetectForm = func(tty *os.File, f *huh.Form) error {
	return formrun.RunFormWith(tty, f, formrun.FormFilter(nil))
}

type detectForm struct {
	form   *huh.Form
	list   *formrun.HintedList
	labels []string
	picked *[]string
}

func buildDetectForm(title string, items []detectItem) detectForm {
	var picked []string
	ms := huh.NewMultiSelect[string]().Options(huh.NewOption("x", "x")).Value(&picked)
	list := &formrun.HintedList{MultiSelect: ms}
	return detectForm{form: huh.NewForm(huh.NewGroup(list)), list: list, picked: &picked}
}

func detectPrompt(tty *os.File, title string, items []detectItem) ([]string, error) {
	return nil, nil
}
