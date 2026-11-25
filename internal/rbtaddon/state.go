package rbtaddon

import (
	"errors"
	"time"
)

// State is the add-on's machine-local memory (D-16): the repos where the user said
// no to the link offer.
type State struct {
	Version       int                  `json:"version"`
	DeclinedLinks map[string]time.Time `json:"declined_links"`
}

var errTodo = errors.New("not implemented")

// statePath is <stateDir>/rbt/state.json.
func statePath(stateDir string) string { return "" }

// LoadState reads the state file.
func LoadState(stateDir string) (State, error) { return State{}, nil }

// DeclineLink records that the offer for the repo called key was declined at now.
func DeclineLink(stateDir, key string, now time.Time) error { return errTodo }

// ForgetDeclines drops the declined offers of keys.
func ForgetDeclines(stateDir string, keys []string) error { return errTodo }
