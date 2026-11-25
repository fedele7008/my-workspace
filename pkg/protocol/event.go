package protocol

import "encoding/json"

// VerbEvent is the verb the core sends to an add-on that listed an event in its
// manifest's Events: `<exe> __event <event>`, with one EventRequest on stdin and
// one EventAnswer on stdout. Events are hints, delivered at most once and never
// waited for beyond core.addon_timeout: the stored state of each add-on is the
// truth, so a listener that fails or misses an event loses nothing for good.
const VerbEvent = "__event"

// Events the core knows of. The name is <sender>.<word>: the sender is the
// add-on that notifies and is never called back for its own event.
const (
	// EventRepoRenamed is sent by the repo add-on when a profile's effective name
	// (its alias, else its directory name) changes. Data is a RepoRenamed.
	EventRepoRenamed = "repo.renamed"
)

// Limits of the event contract.
const (
	// EventRequestLimit caps the request of `my-workspace notify` and the request
	// an add-on reads on __event (4 KiB).
	EventRequestLimit = 4 << 10
	// EventAnswerLimit caps the answer of one __event call (64 KiB).
	EventAnswerLimit = 64 << 10
	// EventMaxWarnings is how many warnings of one answer the core keeps.
	EventMaxWarnings = 20
)

// EventRequest is what a listener reads on stdin for __event. Schema is 1.
// Data is the sender's JSON object, passed on untouched.
type EventRequest struct {
	Schema int             `json:"schema"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
}

// EventAnswer is a listener's answer. OK false (with an optional Message) says
// the handler could not do its part; Warnings are lines for the user. The core
// prints both on stderr after removing control characters.
type EventAnswer struct {
	OK       bool     `json:"ok"`
	Message  string   `json:"message,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// RepoRenamed is the data of EventRepoRenamed: the repo's effective name before
// and after the change.
type RepoRenamed struct {
	Old string `json:"old"`
	New string `json:"new"`
}
