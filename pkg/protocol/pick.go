package protocol

// The pick contract: an add-on asks the core to draw a fuzzy picker and return
// the id of the chosen item. The core runs it as the hidden subcommand
// `my-workspace pick`: the request is JSON on stdin, the answer is a PickResult
// JSON line on stdout, and every pixel of UI is drawn on an explicitly opened
// /dev/tty, never on stdout or stderr-as-UI, so a shell function that captures
// stdout (x="$(rj)") never sees the picker.
//
// Exit codes of `pick`: 0 chosen (PickResult on stdout), PickExitCancelled the
// user pressed Esc or Ctrl-C (nothing on stdout), PickExitNoTTY there is no
// controlling terminal (the items matching Query are listed as plain aligned
// columns on stderr, nothing on stdout), 1 any other failure (invalid request,
// nothing to pick). Fields may be added compatibly; unknown fields are ignored.
// A field that changes what is drawn (Sections) is refused by a core that
// predates it, never silently dropped: core and add-ons ship in one release.

// PickRequest is what an add-on asks the core to let the user choose from.
type PickRequest struct {
	// Header names the columns, 1..PickMaxColumns of them.
	Header []string `json:"header"`
	// Items are the candidates, in the order shown while the query is empty.
	Items []PickItem `json:"items"`
	// Query pre-fills the filter.
	Query string `json:"query,omitempty"`
	// Prompt precedes the query on the first line; "> " when empty.
	Prompt string `json:"prompt,omitempty"`
	// Title is one optional line drawn above the prompt (and printed first in the
	// no-terminal listing). The core sanitises it. Add-ons put the user's own
	// command name in it (Context.CommandName), never the manifest default.
	Title string `json:"title,omitempty"`
	// Sections, when non-empty, replace Header and Items (both are then ignored):
	// the picker draws one block per section, a `── <title> ──` line, the
	// section's own header and its rows, and hides a section the filter leaves
	// empty. Each section has its own header of 1..PickMaxColumns columns; item
	// IDs are unique across all sections; PickMaxItems counts the items of every
	// section. A core that predates Sections reads such a request as one without
	// a header and refuses it (no fallback is built: core and add-ons ship
	// together).
	Sections []PickSection `json:"sections,omitempty"`
}

// PickSection is one titled group of rows in a PickRequest.
type PickSection struct {
	// Title is drawn as `── <title> ──` above the section; the core sanitises it.
	Title string `json:"title"`
	// Header names this section's columns, 1..PickMaxColumns of them.
	Header []string `json:"header"`
	// Items are this section's rows, each with one cell per Header column.
	Items []PickItem `json:"items"`
}

// PickItem is one candidate row.
type PickItem struct {
	// ID is returned verbatim when the item is chosen; it must be non-empty and
	// unique within the request.
	ID string `json:"id"`
	// Cells are the display cells, one per Header column.
	Cells []string `json:"cells"`
	// Search are the haystack parts the filter matches against, joined by a space.
	Search []string `json:"search"`
	// Dim draws the row faint (a missing directory, for example).
	Dim bool `json:"dim,omitempty"`
	// Mark is at most one rune shown in the gutter in front of the row.
	Mark string `json:"mark,omitempty"`
	// Tone is "" (drawn as before) or ToneDanger (the row is drawn in a warning
	// colour, red, unless it is the cursor row, which keeps the selected look).
	// The core refuses any other value. Colour is a hint only: NO_COLOR and the
	// no-terminal listing draw text, so put the meaning in a cell too (kc's
	// PROD column). A core that predates Tone ignores it.
	Tone string `json:"tone,omitempty"`
}

// ToneDanger is the PickItem.Tone of a row that needs care before Enter (a
// production cluster, for example).
const ToneDanger = "danger"

// PickResult is the single JSON line `pick` writes on stdout when an item is chosen.
type PickResult struct {
	ID string `json:"id"`
}

// Pick exit codes and limits.
const (
	// PickExitNoTTY: no controlling terminal; the candidates were listed on stderr.
	// It is 75 (EX_TEMPFAIL), deliberately not 2: 2 is what cobra usage errors and
	// an add-on's own usage errors exit with, and a Go panic exits 2, so a caller
	// could not tell "no terminal" from a crash (WR-06).
	PickExitNoTTY = 75
	// PickExitCancelled: the user cancelled (Esc or Ctrl-C), the 128+SIGINT convention.
	PickExitCancelled = 130
	// PickMaxItems caps the number of items in a request.
	PickMaxItems = 10000
	// PickMaxBytes caps the request body read from stdin.
	PickMaxBytes = 4 << 20
	// PickMaxColumns caps the header width.
	PickMaxColumns = 8
	// PickVisibleRows is the most rows drawn in one frame.
	PickVisibleRows = 10
)
