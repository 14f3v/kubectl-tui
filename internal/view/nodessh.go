package view

import (
	"context"
	"os"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/14f3v/kubectl-tui/internal/action/nodessh"
	"github.com/14f3v/kubectl-tui/internal/msg"
)

// SSHAnswers remembers, until kubetui quits, how the user said to reach the
// nodes their ssh config does not know. It is keyed by node UID, since node names
// repeat between clusters. A nil one remembers nothing.
type SSHAnswers struct {
	mu     sync.Mutex
	byNode map[types.UID]sshAnswer
	user   string // the answer given last, when it was only a user
}

// sshAnswer is an answer as it was typed. The destination is worked out anew each
// time, since a node's address can change.
type sshAnswer struct {
	text   string
	failed bool // a session with it failed, so ask again
}

// NewSSHAnswers returns an empty memory.
func NewSSHAnswers() *SSHAnswers { return &SSHAnswers{byNode: map[types.UID]sshAnswer{}} }

// get returns the answer to use for a node, or with ask set, the one to offer when
// asking: what was typed for this node before, or else the user typed last.
func (a *SSHAnswers) get(node types.UID) (answer string, ask bool) {
	if a == nil {
		return "", true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if known, ok := a.byNode[node]; ok {
		return known.text, known.failed
	}
	return a.user, true
}

func (a *SSHAnswers) remember(node types.UID, answer string) {
	if a == nil {
		return
	}
	answer = strings.TrimSpace(answer)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.byNode[node] = sshAnswer{text: answer}
	if !strings.Contains(answer, "@") {
		a.user = answer
	}
}

// failed has a node asked about again, so that a mistyped user can be corrected
// without restarting kubetui.
func (a *SSHAnswers) failed(node types.UID) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if known, ok := a.byNode[node]; ok {
		known.failed = true
		a.byNode[node] = known
	}
}

// nodeSSH opens an SSH session on a node with the user's own ssh: straight away
// when their ssh config or an earlier answer says how to reach it, and after
// asking for the user otherwise.
func nodeSSH(d Deps, node string) tea.Cmd {
	// A shell on the host can change anything on it. No API request is involved, so
	// unlike a pod shell nothing but this check stops it.
	if d.ReadOnly {
		return toast("read-only mode: ssh is disabled", msg.LevelWarn)
	}
	return func() tea.Msg {
		vs := d.Session.Engine.Get("nodes")
		if vs == nil {
			return msg.Toast{Text: "no live data for nodes", Level: msg.LevelError}
		}
		obj, _ := vs.Get("", node)
		n, ok := obj.(*corev1.Node)
		if !ok {
			return msg.Toast{Text: node + " is no longer in the cache", Level: msg.LevelWarn}
		}
		// Without a home folder there is no ssh config to read, so nothing matches.
		home, _ := os.UserHomeDir()
		addrs := nodeAddrs(n)
		m := nodessh.LoadConfig(home).Find(node, addrs)
		// The config goes before an earlier answer: adding an entry to it is how to
		// make an answer permanent, or to correct one.
		if m.Dest != "" && m.Elsewhere == "" {
			return sshConnect(m.Dest, nil)
		}

		addr, title := "", "SSH to "+node+" (it has no IP address)"
		if len(addrs) > 0 {
			addr, title = addrs[0], "SSH to "+node+" at "+addrs[0]
		}
		answers, uid := d.SSHAnswers, n.UID
		failed := func() { answers.failed(uid) }
		answer, ask := answers.get(uid)
		if !ask {
			if dest, err := nodessh.Dest(answer, addr); err == nil {
				return sshConnect(dest, failed)
			}
		}
		return PromptRequest{
			Title:   title,
			Label:   sshPromptLabel(m, addr),
			Initial: answer,
			OneLine: true,
			Validate: func(v string) error {
				_, err := nodessh.Dest(v, addr)
				return err
			},
			Action: func(v string) tea.Msg {
				dest, err := nodessh.Dest(v, addr)
				if err != nil {
					return msg.Toast{Text: "ssh: " + err.Error(), Level: msg.LevelError}
				}
				answers.remember(uid, v)
				return sshConnect(dest, failed)
			},
		}
	}
}

// sshPromptLabel says what to answer for a node the ssh config has no sure entry
// for. A user alone is enough when the node has an address to go to.
func sshPromptLabel(m nodessh.Match, addr string) string {
	switch {
	case m.Elsewhere != "" && addr != "":
		return "Your ssh config has " + m.Dest + " at " + m.Elsewhere + ", which this node does not list. " +
			"User, or user@" + m.Dest + " to use that entry"
	case m.Elsewhere != "":
		return "Your ssh config has " + m.Dest + " at " + m.Elsewhere + ". user@" + m.Dest + " to use that entry"
	case addr != "":
		return "User (or user@host)"
	}
	return "user@host"
}

// reachSSH is replaced in tests, which must not connect anywhere.
var reachSSH = nodessh.Reach

// sshConnect opens a session on dest once it answers. Until then the TUI stays up, so
// that a machine that never answers can be given up on with esc.
func sshConnect(dest string, failed func()) WaitRequest {
	return WaitRequest{
		Title: "SSH",
		Text:  "Connecting to " + dest + "…",
		Run: func(ctx context.Context) tea.Msg {
			session := sshRequest(dest, failed)
			if err := reachSSH(ctx, dest); err != nil {
				return session.After(err)
			}
			return session
		},
	}
}

// sshRequest hands the terminal to ssh. A session that ssh could not open or keep is
// reported, after failed, if any, has run.
func sshRequest(dest string, failed func()) ExecRequest {
	return ExecRequest{
		Label:   "ssh " + dest,
		Command: nodessh.New(dest),
		After: func(err error) tea.Msg {
			if err == nil {
				return nil
			}
			if failed != nil {
				failed()
			}
			return msg.Toast{Text: sshFailure(dest, err.Error()), Level: msg.LevelError}
		},
	}
}

// sshFailure words a failed session for the toast, which is one line cut at the
// screen's edge. ssh gives its reason last and mostly names the host itself, so the
// destination is added only when it does not.
func sshFailure(dest, reason string) string {
	host := dest[strings.LastIndexByte(dest, '@')+1:]
	switch {
	case strings.HasPrefix(reason, "ssh: "):
		return reason
	case strings.Contains(reason, host):
		return "ssh: " + reason
	}
	return "ssh " + dest + ": " + reason
}

// nodeAddrs is the node's IPs, those inside the cluster's network first.
func nodeAddrs(n *corev1.Node) []string {
	var out []string
	for _, want := range []corev1.NodeAddressType{corev1.NodeInternalIP, corev1.NodeExternalIP} {
		for _, a := range n.Status.Addresses {
			if a.Type == want {
				out = append(out, a.Address)
			}
		}
	}
	return out
}
