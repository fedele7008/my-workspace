package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
)

// This file is the form of `bug add` without an ID (D-06): on a terminal it asks
// for the bug's ID, title and note (the ones not given on the command line), then
// offers the saved review requests to file the new bug under. That list is the
// only picker that takes several picks (D-09); zero ticks saves the bug unfiled.

// bugAddAnswer is what the bug add form asks and what it returns: the ID, title
// and note typed, the aliases of the requests ticked, and which of the three
// inputs are shown (a flag given on the command line skips its input).
type bugAddAnswer struct {
	ID, Title, Note          string
	Under                    []string
	AskID, AskTitle, AskNote bool
}

// runBugAddForm asks the bug add questions on tty and fills in the answers. Host
// tests replace it so no test touches a developer's terminal.
var runBugAddForm = func(tty *os.File, title string, reqs []Request, a *bugAddAnswer) error {
	return bugAddForm(tty, title, reqs, a)
}

// bugAddID reads the ID field: white space around it is dropped and a bug: prefix
// stripped (D-15), and what is left must be a valid new bug ID (newBugID). An
// alias: prefix is the wrong kind and is refused.
func bugAddID(s string) (string, error) {
	id, kind := parseKindPrefix(strings.TrimSpace(s))
	if kind == kindAlias {
		return "", refuse("bug add takes a bug ID, but %s names an alias", matcher.Sanitize(strings.TrimSpace(s)))
	}
	if err := newBugID(id); err != nil {
		return "", err
	}
	return id, nil
}

// bugAddFieldSet is the bug add form's fields in the order they are asked, with
// what FieldsFilter needs (a check and a list flag per field), the labels of the
// request list's options and the list itself (nil without saved requests).
type bugAddFieldSet struct {
	fields  []huh.Field
	checks  []func() error
	list    []bool
	labels  []string
	reqList *formrun.HintedList
}

// requestLabels are the request list's option labels, one per request in the
// order given, in the columns of `alias ls`: alias, #id, its bugs or `unfiled`,
// padded so the columns line up.
func requestLabels(reqs []Request) []string {
	aliasW, idW := 0, 0
	cells := make([][3]string, len(reqs))
	for i, q := range reqs {
		bugs := "unfiled"
		if len(q.Bugs) > 0 {
			bugs = strings.Join(q.Bugs, ", ")
		}
		cells[i] = [3]string{matcher.Sanitize(q.Alias), "#" + strconv.Itoa(q.ID), matcher.Sanitize(bugs)}
		aliasW = max(aliasW, len(cells[i][0]))
		idW = max(idW, len(cells[i][1]))
	}
	out := make([]string, len(reqs))
	for i, c := range cells {
		out[i] = strings.TrimRight(fmt.Sprintf("%-*s  %-*s  %s", aliasW, c[0], idW, c[1], c[2]), " ")
	}
	return out
}

// bugAddFields builds the bug add form: the inputs a asks for (ID, then title,
// then note), each with its check (bugAddID for the ID, checkValue for the
// others), then, when there are saved requests, a list of them in the order given
// whose ticks are a.Under. The list has the shared list footer and keys
// (formrun.NewHintedList: no / filter, Ctrl-J/K leave it, D-02, D-03).
func bugAddFields(reqs []Request, a *bugAddAnswer) bugAddFieldSet {
	type input struct {
		title    string
		value    *string
		validate func(string) error
	}
	var inputs []input
	if a.AskID {
		inputs = append(inputs, input{"bug ID", &a.ID, func(s string) error { _, err := bugAddID(s); return err }})
	}
	if a.AskTitle {
		inputs = append(inputs, input{"title (optional)", &a.Title, func(s string) error { return checkValue("title", s) }})
	}
	if a.AskNote {
		inputs = append(inputs, input{"note (optional)", &a.Note, func(s string) error { return checkValue("note", s) }})
	}
	total := len(inputs)
	if len(reqs) > 0 {
		total++
	}
	var set bugAddFieldSet
	for _, in := range inputs {
		field := formrun.NewHintedInput(huh.NewInput().Title(in.title).Value(in.value).Validate(in.validate), total)
		set.fields = append(set.fields, field)
		set.checks = append(set.checks, func() error { return in.validate(*in.value) })
		set.list = append(set.list, false)
	}
	if len(reqs) > 0 {
		set.labels = requestLabels(reqs)
		opts := make([]huh.Option[string], len(reqs))
		for i, q := range reqs {
			opts[i] = huh.NewOption(set.labels[i], q.Alias)
		}
		const title = "file it under review requests (space picks; none leaves it unfiled)"
		// The height is explicit, as in the save form: huh v2.0.3 subtracts the
		// title from an options-only height and would draw one row too few.
		sel := huh.NewMultiSelect[string]().Title(title).Options(opts...).Value(&a.Under).
			Height(min(len(opts), 8) + 1)
		set.reqList = formrun.NewHintedList(sel, total, len(set.fields))
		set.fields = append(set.fields, set.reqList)
		set.checks = append(set.checks, nil)
		set.list = append(set.list, true)
	}
	return set
}

// bugAddForm asks on tty for the fields bugAddFields builds and stores the answers
// in a. Enter saves from any field once every field is valid; Esc and Ctrl-C
// cancel (formrun.ErrFormCancelled), and so does an interrupting signal.
func bugAddForm(tty *os.File, title string, reqs []Request, a *bugAddAnswer) error {
	set := bugAddFields(reqs, a)
	if formrun.IsAccessible() {
		// Accessible mode draws no group title; say what the form is for.
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(set.fields...).Title(title))
	err := formrun.RunFormWith(tty, form, formrun.FieldsFilter(form, set.fields, set.checks, set.list))
	var interrupted *formrun.InterruptedError
	if errors.As(err, &interrupted) {
		return formrun.ErrFormCancelled
	}
	return err
}
