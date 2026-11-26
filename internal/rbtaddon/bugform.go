package rbtaddon

import (
	"errors"
	"os"

	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
)

// bugAddAnswer is what the bug add form asks and returns.
type bugAddAnswer struct {
	ID, Title, Note          string
	Under                    []string
	AskID, AskTitle, AskNote bool
}

// runBugAddForm asks the bug add questions on tty and fills in the answers.
var runBugAddForm = func(tty *os.File, title string, reqs []Request, a *bugAddAnswer) error {
	return errors.New("not implemented")
}

// bugAddFieldSet is the bug add form's fields.
type bugAddFieldSet struct {
	fields  []huh.Field
	checks  []func() error
	list    []bool
	labels  []string
	reqList *formrun.HintedList
}

func bugAddFields(reqs []Request, a *bugAddAnswer) bugAddFieldSet { return bugAddFieldSet{} }
