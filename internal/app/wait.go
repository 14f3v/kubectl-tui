package app

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/14f3v/kubectl-tui/internal/msg"
	"github.com/14f3v/kubectl-tui/internal/view"
)

// waitState is the dialog over a slow action, which cancel stops.
type waitState struct {
	title  string
	text   string
	cancel context.CancelFunc
}

// waitDone delivers what a view.WaitRequest's Run returned.
type waitDone struct {
	of     *waitState
	result tea.Msg
}

func (m *Model) startWait(req view.WaitRequest) (tea.Model, tea.Cmd) {
	m.cancelWait()
	ctx, cancel := context.WithCancel(context.Background())
	w := &waitState{title: req.Title, text: req.Text, cancel: cancel}
	m.wait = w
	return m, func() tea.Msg {
		defer cancel()
		return waitDone{of: w, result: req.Run(ctx)}
	}
}

// cancelWait closes the dialog, if one is up, and stops the action behind it.
func (m *Model) cancelWait() {
	if m.wait != nil {
		m.wait.cancel()
		m.wait = nil
	}
}

func (m *Model) handleWaitKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "q", "ctrl+c":
		m.cancelWait()
	}
	return m, nil
}

func (m *Model) onWaitDone(t waitDone) (tea.Model, tea.Cmd) {
	if m.wait == t.of {
		m.wait = nil
		return m, func() tea.Msg { return t.result }
	}
	// Cancelled. The action may have finished just before it could notice.
	switch r := t.result.(type) {
	case msg.Toast:
		return m, func() tea.Msg { return r }
	case view.ExecRequest:
		if r.After != nil {
			return m, func() tea.Msg { return r.After(errors.New("cancelled")) }
		}
	}
	return m, nil
}

func (m *Model) renderWait(h int) string {
	t := m.theme
	inner := lipgloss.NewStyle().Foreground(t.Pal.Accent).Bold(true).Render(m.wait.title) +
		"\n\n" + t.Dim.Render(m.wait.text) +
		"\n\n" + t.Faint.Render("[esc] cancel")
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Pal.Accent).
		Padding(1, 3).
		Width(max(20, min(60, m.width-8))).
		Render(inner)
	return fitBlock(lipgloss.Place(m.width, h, lipgloss.Center, lipgloss.Center, box), m.width, h)
}
