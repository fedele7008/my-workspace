package picker

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"my-workspace/pkg/protocol"
)

// Model is the Bubble Tea v2 model of the picker. It is a value type: Update
// returns the next Model.
type Model struct {
	req       protocol.PickRequest
	shown     []int // indexes into req.Items, in display order
	cursor    int
	done      bool
	cancelled bool
	chosen    string
}

// New builds the model for req, which should already be Sanitized.
func New(req protocol.PickRequest) Model {
	m := Model{req: req}
	m.shown = make([]int, len(req.Items))
	for i := range req.Items {
		m.shown[i] = i
	}
	return m
}

// Result is the chosen id, or cancelled when the user pressed Esc or Ctrl-C. An
// id of "" with cancelled false means nothing was chosen (the program ended
// without a selection).
func (m Model) Result() (id string, cancelled bool) { return m.chosen, m.cancelled }

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "enter":
		if len(m.shown) == 0 {
			return m, nil
		}
		m.chosen = m.req.Items[m.shown[m.cursor]].ID
		m.done = true
		return m, tea.Quit
	case "esc", "ctrl+c":
		m.cancelled = true
		m.done = true
		return m, tea.Quit
	case "up":
		m.cursor = max(m.cursor-1, 0)
	case "down":
		m.cursor = min(m.cursor+1, max(len(m.shown)-1, 0))
	}
	return m, nil
}

// View implements tea.Model.
func (m Model) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	var b strings.Builder
	prompt := m.req.Prompt
	if prompt == "" {
		prompt = "> "
	}
	b.WriteString(prompt + m.req.Query + "\n")
	b.WriteString("  " + strings.Join(m.req.Header, "  ") + "\n")
	for row, idx := range m.shown {
		gutter := "  "
		if row == m.cursor {
			gutter = "▸ "
		}
		b.WriteString(gutter + strings.Join(m.req.Items[idx].Cells, "  ") + "\n")
	}
	fmt.Fprintf(&b, "  %d/%d", len(m.shown), len(m.req.Items))
	return tea.NewView(b.String())
}
