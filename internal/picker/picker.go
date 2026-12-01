// Package picker is the core's interactive fuzzy picker (ADDON-06). It is drawn
// only by the core binary, on an explicitly opened terminal; add-ons reach it by
// executing `my-workspace pick` through addonsdk.Context.Pick.
package picker

import (
	"errors"
	"fmt"
	"os"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Validate rejects a request the picker will not draw: more than
// protocol.PickMaxItems items, a header outside 1..PickMaxColumns columns, cells
// that do not match the header, an empty or duplicate id, or a mark longer than
// one rune (the two-cell gutter must stay aligned), or a tone other than "" and
// protocol.ToneDanger. An empty item list is valid
// here; the `pick` command refuses it with its own message.
//
// A sectioned request (Sections set; Header and Items are then ignored) is
// checked section by section with the section index in every message: each
// section has its own header and its rows match it, item IDs are unique across
// all sections, and PickMaxItems counts the items of every section. A flat
// request is checked, and worded, exactly as before sections existed.
func Validate(req protocol.PickRequest) error {
	if len(req.Sections) == 0 {
		if err := checkHeader("pick request", req.Header); err != nil {
			return err
		}
		if len(req.Items) > protocol.PickMaxItems {
			return fmt.Errorf("pick request has %d items, at most %d", len(req.Items), protocol.PickMaxItems)
		}
		return checkItems("pick request", req.Header, req.Items, make(map[string]struct{}, len(req.Items)))
	}
	seen := map[string]struct{}{}
	total := 0
	for s, sec := range req.Sections {
		where := fmt.Sprintf("pick request section %d", s)
		if err := checkHeader(where, sec.Header); err != nil {
			return err
		}
		total += len(sec.Items)
		if total > protocol.PickMaxItems {
			return fmt.Errorf("%s brings the items to %d, at most %d over all sections", where, total, protocol.PickMaxItems)
		}
		if err := checkItems(where, sec.Header, sec.Items, seen); err != nil {
			return err
		}
	}
	return nil
}

// checkHeader refuses a header outside 1..PickMaxColumns columns.
func checkHeader(where string, header []string) error {
	if n := len(header); n < 1 || n > protocol.PickMaxColumns {
		return fmt.Errorf("%s header has %d columns, want 1..%d", where, n, protocol.PickMaxColumns)
	}
	return nil
}

// checkItems checks the rows under header; seen holds the ids met so far, in
// this section and the ones before it.
func checkItems(where string, header []string, items []protocol.PickItem, seen map[string]struct{}) error {
	for i, it := range items {
		if it.ID == "" {
			return fmt.Errorf("%s item %d has an empty id", where, i)
		}
		if _, dup := seen[it.ID]; dup {
			return fmt.Errorf("%s item %d repeats an id", where, i)
		}
		seen[it.ID] = struct{}{}
		if len(it.Cells) != len(header) {
			return fmt.Errorf("%s item %d has %d cells, want %d (one per header column)", where, i, len(it.Cells), len(header))
		}
		if utf8.RuneCountInString(it.Mark) > 1 {
			return fmt.Errorf("%s item %d has a mark longer than one character", where, i)
		}
		if it.Tone != "" && it.Tone != protocol.ToneDanger {
			return fmt.Errorf("%s item %d has an unknown tone %q (want %q or none)", where, i, matcher.Sanitize(it.Tone), protocol.ToneDanger)
		}
	}
	return nil
}

// Normalize returns the sections of req: its Sections, or for a flat request one
// untitled section holding its Header and Items. The slices are req's own.
func Normalize(req protocol.PickRequest) []protocol.PickSection {
	if len(req.Sections) > 0 {
		return req.Sections
	}
	return []protocol.PickSection{{Header: req.Header, Items: req.Items}}
}

// Count is the number of items over every section of req.
func Count(req protocol.PickRequest) int {
	n := 0
	for _, sec := range Normalize(req) {
		n += len(sec.Items)
	}
	return n
}

// Sanitized returns a copy of req in which every string that can be drawn or
// matched (header, cells, search parts, marks, prompt, query, title, and every
// section's title, header and rows) has passed matcher.Sanitize, so ESC and
// other control characters from repo.yaml or a remote URL never reach the
// terminal (T-02-24, T-04.4-03). IDs are data, returned verbatim, and never
// drawn. It builds a new request field by field: a field added to PickRequest
// must be copied here too (TestSanitizedKeepsEveryField fails otherwise).
func Sanitized(req protocol.PickRequest) protocol.PickRequest {
	out := protocol.PickRequest{
		Header: cleanAll(req.Header),
		Items:  cleanItems(req.Items),
		Query:  matcher.Sanitize(req.Query),
		Prompt: matcher.Sanitize(req.Prompt),
		Title:  matcher.Sanitize(req.Title),
	}
	if len(req.Sections) > 0 {
		out.Sections = make([]protocol.PickSection, len(req.Sections))
		for i, sec := range req.Sections {
			out.Sections[i] = protocol.PickSection{
				Title:  matcher.Sanitize(sec.Title),
				Header: cleanAll(sec.Header),
				Items:  cleanItems(sec.Items),
			}
		}
	}
	return out
}

// cleanAll returns a sanitised copy of in.
func cleanAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = matcher.Sanitize(s)
	}
	return out
}

// cleanItems returns a sanitised copy of items; ids stay verbatim.
func cleanItems(items []protocol.PickItem) []protocol.PickItem {
	out := make([]protocol.PickItem, len(items))
	for i, it := range items {
		out[i] = protocol.PickItem{
			ID:     it.ID,
			Cells:  cleanAll(it.Cells),
			Search: cleanAll(it.Search),
			Dim:    it.Dim,
			Mark:   matcher.Sanitize(it.Mark),
			Tone:   it.Tone,
		}
	}
	return out
}

// Run draws the picker for req on tty and returns the chosen id, or
// addonsdk.ErrCancelled when the user cancelled. It opens nothing itself: tty is
// the terminal the caller opened, and the colour profile comes from that fd (so a
// captured stdout never decides it) and from environ (NO_COLOR, TERM). The
// picker renders inline, without the alternate screen, and erases itself on exit.
// An invalid request (see Validate) is refused before anything is drawn.
//
// Before Bubble Tea starts, Run switches tty to raw mode itself and counts the
// bytes already queued (rawPending), so the input wrapper (pendingReader) can
// turn an LF typed ahead, while the terminal was cooked, into Enter; an LF that
// arrives later is Ctrl-J. Bubble Tea then saves and restores our raw state, and
// the deferred restore puts the original mode back last. If the count cannot be
// read the picker still works and every LF is Ctrl-J.
//
// A terminal that hangs up while the picker is open ends it with an error
// ("picker: terminal hung up"), never with a choice or a cancel.
func Run(req protocol.PickRequest, tty *os.File, environ []string) (string, error) {
	return RunWith(req, tty, environ, DefaultOptions())
}

// RunWith is Run drawn with the display options o (config.yaml's `ui:`). With
// Options.Fullscreen the picker uses the alternate screen, which the terminal
// restores on exit; otherwise it renders inline as Run describes. NO_COLOR in
// environ wins over every theme and colour.
func RunWith(req protocol.PickRequest, tty *os.File, environ []string, o Options) (string, error) {
	if err := Validate(req); err != nil {
		return "", err
	}
	profile := colorprofile.Detect(tty, environ)
	restore, pending, err := rawPending(tty)
	if err != nil {
		return "", fmt.Errorf("picker: %w", err)
	}
	defer restore()
	in := &pendingReader{f: tty, left: pending}
	p := tea.NewProgram(NewWith(req, o), tea.WithInput(in), tea.WithOutput(tty), tea.WithColorProfile(profile))
	final, err := p.Run()
	if err != nil {
		if errors.Is(err, errHungUp) {
			return "", fmt.Errorf("picker: %w", errHungUp)
		}
		return "", fmt.Errorf("picker: %w", err)
	}
	m, ok := final.(Model)
	if !ok {
		return "", errors.New("picker: unexpected final model")
	}
	id, cancelled := m.Result()
	if cancelled {
		return "", addonsdk.ErrCancelled
	}
	return id, nil
}
