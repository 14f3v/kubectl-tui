package app

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/14f3v/kubectl-tui/internal/msg"
	"github.com/14f3v/kubectl-tui/internal/view"
)

var pressEsc = tea.KeyPressMsg{Code: tea.KeyEscape}

// waiting opens the dialog over an action that returns result. The action has not run
// yet: calling run does that, and returns what the root model is sent. ctx is what the
// action was given, once it ran.
func waiting(t *testing.T, result tea.Msg) (m *Model, run tea.Cmd, ctx *context.Context) {
	t.Helper()
	m, ctx = nodesModel(t, false), new(context.Context)
	_, run = m.Update(view.WaitRequest{Title: "SSH", Text: "Connecting to n1…", Run: func(c context.Context) tea.Msg {
		*ctx = c
		if err := c.Err(); err != nil && result == nil {
			return msg.Toast{Text: "ssh n1: cancelled"}
		}
		return result
	}})
	if out := m.renderContent(20); !strings.Contains(out, "Connecting to n1…") || !strings.Contains(out, "[esc] cancel") {
		t.Fatalf("the dialog does not say what is going on and how to stop it:\n%s", out)
	}
	return m, run, ctx
}

func TestWaitHandsOverWhatTheActionReturned(t *testing.T) {
	m, run, ctx := waiting(t, view.ExecRequest{Label: "ssh n1"})
	if runKey(m, pressS) != nil || m.wait == nil {
		t.Error("a key reached the page behind the dialog, or closed it")
	}
	_, cmd := m.Update(run())
	if m.wait != nil {
		t.Error("the dialog is still up after the action finished")
	}
	if got, ok := cmd().(view.ExecRequest); !ok || got.Label != "ssh n1" {
		t.Errorf("got %#v, want the session the action asked for", got)
	}
	if (*ctx).Err() == nil {
		t.Error("the action's context was never released")
	}
}

func TestWaitIsCancelled(t *testing.T) {
	for _, k := range []tea.KeyPressMsg{pressEsc, {Code: 'q', Text: "q"}, {Code: 'c', Mod: tea.ModCtrl}} {
		m, run, ctx := waiting(t, nil)
		if _, cmd := m.Update(k); cmd != nil {
			t.Errorf("%s did something besides cancelling", k)
		}
		if m.wait != nil {
			t.Errorf("%s left the dialog up", k)
		}
		done := run()
		if (*ctx).Err() == nil {
			t.Fatalf("%s did not stop the action", k)
		}
		_, cmd := m.Update(done)
		if got, ok := cmd().(msg.Toast); !ok || got.Text != "ssh n1: cancelled" {
			t.Errorf("after %s the action's last word was %#v", k, got)
		}
	}
}

// The action can finish in the moment before esc is handled. The session it asked for
// must not open then, but what it left behind still has to be cleaned up.
func TestWaitCancelledTooLate(t *testing.T) {
	var after error
	m, run, _ := waiting(t, view.ExecRequest{Label: "node-debug", After: func(err error) tea.Msg {
		after = err
		return msg.Toast{Text: "removed"}
	}})
	done := run()
	m.Update(pressEsc)
	_, cmd := m.Update(done)
	if got, ok := cmd().(msg.Toast); !ok || got.Text != "removed" || after == nil {
		t.Errorf("got %#v and After(%v), want the session refused and cleaned up", got, after)
	}

	m, run, _ = waiting(t, view.PromptRequest{Title: "late"})
	done = run()
	m.Update(pressEsc)
	if _, cmd := m.Update(done); cmd != nil {
		t.Error("a dialog opened after its action was cancelled")
	}
}

// What a cancelled action still sends must not close the dialog of the next one.
func TestWaitIgnoresAnEarlierAction(t *testing.T) {
	m, run, _ := waiting(t, nil)
	m.Update(pressEsc)
	m.Update(view.WaitRequest{Title: "SSH", Text: "Connecting to n2…", Run: func(context.Context) tea.Msg { return nil }})
	m.Update(run())
	if m.wait == nil || !strings.Contains(m.renderContent(20), "n2") {
		t.Error("the first action's end closed the second one's dialog")
	}
}
