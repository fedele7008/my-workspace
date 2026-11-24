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
// one rune (the two-cell gutter must stay aligned). An empty item list is valid
// here; the `pick` command refuses it with its own message.
func Validate(req protocol.PickRequest) error {
	if n := len(req.Header); n < 1 || n > protocol.PickMaxColumns {
		return fmt.Errorf("pick request header has %d columns, want 1..%d", n, protocol.PickMaxColumns)
	}
	if len(req.Items) > protocol.PickMaxItems {
		return fmt.Errorf("pick request has %d items, at most %d", len(req.Items), protocol.PickMaxItems)
	}
	seen := make(map[string]struct{}, len(req.Items))
	for i, it := range req.Items {
		if it.ID == "" {
			return fmt.Errorf("pick request item %d has an empty id", i)
		}
		if _, dup := seen[it.ID]; dup {
			return fmt.Errorf("pick request item %d repeats an id", i)
		}
		seen[it.ID] = struct{}{}
		if len(it.Cells) != len(req.Header) {
			return fmt.Errorf("pick request item %d has %d cells, want %d (one per header column)", i, len(it.Cells), len(req.Header))
		}
		if utf8.RuneCountInString(it.Mark) > 1 {
			return fmt.Errorf("pick request item %d has a mark longer than one character", i)
		}
	}
	return nil
}

// Sanitized returns a copy of req in which every string that can be drawn or
// matched (header, cells, search parts, marks, prompt, query, title) has passed
// matcher.Sanitize, so ESC and other control characters from repo.yaml or a
// remote URL never reach the terminal (T-02-24). IDs are data, returned
// verbatim, and never drawn.
func Sanitized(req protocol.PickRequest) protocol.PickRequest {
	clean := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = matcher.Sanitize(s)
		}
		return out
	}
	out := protocol.PickRequest{
		Header: clean(req.Header),
		Items:  make([]protocol.PickItem, len(req.Items)),
		Query:  matcher.Sanitize(req.Query),
		Prompt: matcher.Sanitize(req.Prompt),
		Title:  matcher.Sanitize(req.Title),
	}
	for i, it := range req.Items {
		out.Items[i] = protocol.PickItem{
			ID:     it.ID,
			Cells:  clean(it.Cells),
			Search: clean(it.Search),
			Dim:    it.Dim,
			Mark:   matcher.Sanitize(it.Mark),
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
