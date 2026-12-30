package view

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/14f3v/kubectl-tui/internal/action/debug"
	"github.com/14f3v/kubectl-tui/internal/action/execshell"
	"github.com/14f3v/kubectl-tui/internal/action/nodeops"
	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/msg"
	"github.com/14f3v/kubectl-tui/internal/style"
)

type nodeOpsItem struct{ label, desc string }

// nodeOpsPage is the menu pushed by pressing enter on a node: ssh, cordon,
// uncordon, drain, taint or debug. Drain is confirm-gated (it evicts pods). SSH
// comes first so that enter twice opens a session rather than changing the node.
type nodeOpsPage struct {
	deps     Deps
	sess     *k8s.Session
	theme    style.Theme
	node     string
	readOnly bool
	items    []nodeOpsItem
	cursor   int
}

func newNodeOpsPage(d Deps, node string) *nodeOpsPage {
	return &nodeOpsPage{
		deps: d, sess: d.Session, theme: d.Theme, node: node, readOnly: d.ReadOnly,
		items: []nodeOpsItem{
			{"SSH", "open a session with your own ssh config and keys"},
			{"Cordon", "mark unschedulable (no new pods land here)"},
			{"Uncordon", "mark schedulable again"},
			{"Drain", "cordon, then evict pods (skips DaemonSet & mirror pods)"},
			{"Taint", "add/remove a taint (key=value:Effect, or key- to remove)"},
			{"Debug", "launch a privileged host shell on this node"},
		},
	}
}

func (p *nodeOpsPage) Init() tea.Cmd     { return nil }
func (p *nodeOpsPage) Title() string     { return p.node + " · node" }
func (p *nodeOpsPage) Kind() string      { return "" }
func (p *nodeOpsPage) Namespace() string { return "" }
func (p *nodeOpsPage) Filter() string    { return "" }
func (p *nodeOpsPage) SetFilter(string)  {}
func (p *nodeOpsPage) OnEnter() tea.Cmd  { return nil }
func (p *nodeOpsPage) OnLeave()          {}
func (p *nodeOpsPage) Summary() Summary  { return Summary{Total: len(p.items)} }

func (p *nodeOpsPage) Keys() []key.Binding {
	return []key.Binding{
		key.NewBinding(key.WithKeys("j", "k"), key.WithHelp("j/k", "move")),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "run")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
	}
}

func (p *nodeOpsPage) Update(m tea.Msg) (Page, tea.Cmd) {
	k, ok := m.(tea.KeyPressMsg)
	if !ok {
		return p, nil
	}
	switch k.String() {
	case "j", "down":
		if p.cursor < len(p.items)-1 {
			p.cursor++
		}
	case "k", "up":
		if p.cursor > 0 {
			p.cursor--
		}
	case "enter", "space":
		switch p.items[p.cursor].label {
		case "SSH":
			return p, nodeSSH(p.deps, p.node)
		case "Cordon":
			return p, p.cordon(true)
		case "Uncordon":
			return p, p.cordon(false)
		case "Drain":
			return p, p.drain()
		case "Taint":
			return p, p.taint()
		case "Debug":
			return p, p.debug()
		}
	}
	return p, nil
}

// taint prompts for a taint spec and adds or removes it on the node.
func (p *nodeOpsPage) taint() tea.Cmd {
	if p.readOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	sess, node := p.sess, p.node
	return func() tea.Msg {
		return PromptRequest{
			Title: "Taint " + node,
			Label: "key=value:Effect (or key:Effect- / key- to remove)",
			Action: func(v string) tea.Msg {
				t, remove, err := nodeops.ParseTaint(strings.TrimSpace(v))
				if err != nil {
					return msg.Toast{Text: err.Error(), Level: msg.LevelError}
				}
				if remove {
					err = nodeops.Untaint(sess.Context(), sess.CS, node, t.Key, t.Effect)
				} else {
					err = nodeops.Taint(sess.Context(), sess.CS, node, t)
				}
				if err != nil {
					return msg.Toast{Text: "taint " + node + ": " + err.Error(), Level: msg.LevelError}
				}
				verb := "tainted"
				if remove {
					verb = "untainted"
				}
				return msg.Toast{Text: node + " " + verb, Level: msg.LevelSuccess}
			},
		}
	}
}

// debug launches a privileged host-namespace pod on the node and execs into it —
// a node shell without SSH. Confirm-gated (it creates a privileged pod).
func (p *nodeOpsPage) debug() tea.Cmd {
	if p.readOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	sess, node := p.sess, p.node
	act := func() tea.Msg {
		ns, pod, err := debug.CreateNodeDebug(sess.Context(), sess.CS, node, "busybox")
		if err != nil {
			// A terminal failure is already cleaned up by CreateNodeDebug; a timeout
			// deliberately leaves the pod alive because it may still be pulling. Name
			// it either way so the operator is never left guessing what is on the node.
			text := "node debug: " + err.Error()
			if pod != "" {
				text += " (pod " + ns + "/" + pod + ")"
			}
			return msg.Toast{Text: text, Level: msg.LevelError}
		}
		return ExecRequest{
			Label:   "node-debug",
			Command: execshell.New(sess.RestCfg, sess.CS, ns, pod, "debugger", nil),
			// The pod is privileged and holds the host root, so it must not outlive
			// the shell. After runs once the terminal is restored, on both the clean
			// and the failed exit.
			After: func(execErr error) tea.Msg {
				if derr := debug.DeletePod(sess.Context(), sess.CS, ns, pod); derr != nil {
					return msg.Toast{Text: "node debug: " + derr.Error(), Level: msg.LevelError}
				}
				if execErr != nil {
					return msg.Toast{Text: "node debug: " + execErr.Error(), Level: msg.LevelWarn}
				}
				return msg.Toast{Text: "removed debug pod " + ns + "/" + pod, Level: msg.LevelSuccess}
			},
		}
	}
	return func() tea.Msg {
		return ConfirmRequest{
			Title:  "Node debug " + node,
			Prompt: "Launch a privileged debug pod on " + node + "? (host root is at /host)",
			Danger: true,
			Action: act,
		}
	}
}

func (p *nodeOpsPage) cordon(on bool) tea.Cmd {
	if p.readOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	sess, node := p.sess, p.node
	verb := "cordon"
	if !on {
		verb = "uncordon"
	}
	return func() tea.Msg {
		var err error
		if on {
			err = nodeops.Cordon(sess.Context(), sess.CS, node)
		} else {
			err = nodeops.Uncordon(sess.Context(), sess.CS, node)
		}
		if err != nil {
			return msg.Toast{Text: verb + " " + node + ": " + err.Error(), Level: msg.LevelError}
		}
		return msg.Toast{Text: node + " " + verb + "ed", Level: msg.LevelSuccess}
	}
}

func (p *nodeOpsPage) drain() tea.Cmd {
	if p.readOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	sess, node := p.sess, p.node
	act := func() tea.Msg {
		res, err := nodeops.Drain(sess.Context(), sess.CS, node)
		if err != nil {
			return msg.Toast{Text: "drain " + node + ": " + err.Error(), Level: msg.LevelError}
		}
		text := fmt.Sprintf("drained %s — %d evicted, %d skipped", node, len(res.Evicted), len(res.Skipped))
		level := msg.LevelSuccess
		if len(res.Errors) > 0 {
			text += fmt.Sprintf(", %d errors", len(res.Errors))
			level = msg.LevelWarn
		}
		return msg.Toast{Text: text, Level: level}
	}
	return func() tea.Msg {
		return ConfirmRequest{
			Title:  "Drain " + node,
			Prompt: "Cordon " + node + " and evict its pods? DaemonSet & mirror pods are skipped.",
			Danger: true,
			Action: act,
		}
	}
}

func (p *nodeOpsPage) View(width, height int) string {
	t := p.theme
	var b strings.Builder
	b.WriteString(t.ColHeader.Render("  NODE ACTION") + "\n")
	for i, it := range p.items {
		marker := "  "
		nameStyle := t.Dim
		if i == p.cursor {
			marker = t.AccentText.Render("▶ ")
			nameStyle = t.Base
		}
		b.WriteString(marker +
			nameStyle.Render(pad(it.label, 12)) +
			t.Faint.Render(trunc(it.desc, width-18)) + "\n")
	}
	b.WriteString("\n" + t.Faint.Render("  enter run · esc back"))
	return b.String()
}
