package view

import (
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
	mu   sync.Mutex
	dest map[types.UID]string
	user string // the answer typed last, when it was only a user
}

// NewSSHAnswers returns an empty memory.
func NewSSHAnswers() *SSHAnswers { return &SSHAnswers{dest: map[types.UID]string{}} }

func (a *SSHAnswers) get(node types.UID) (dest, lastUser string) {
	if a == nil {
		return "", ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dest[node], a.user
}

func (a *SSHAnswers) remember(node types.UID, dest, answer string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dest[node] = dest
	if !strings.Contains(answer, "@") {
		a.user = strings.TrimSpace(answer)
	}
}

// forget drops the answer for a node, so that a mistyped user is asked for again
// rather than tried until kubetui restarts.
func (a *SSHAnswers) forget(node types.UID) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.dest, node)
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
		uid, addrs, answers := n.UID, nodeAddrs(n), d.SSHAnswers

		known, lastUser := answers.get(uid)
		if known != "" {
			return sshRequest(known, answers, uid)
		}
		// Without a home folder there is no ssh config to read, so nothing matches.
		home, _ := os.UserHomeDir()
		m := nodessh.LoadConfig(home).Find(node, addrs)
		if m.Dest != "" && m.Elsewhere == "" {
			return sshRequest(m.Dest, answers, uid)
		}
		if len(addrs) == 0 {
			return msg.Toast{Text: "ssh: " + node + " has no IP address, and your ssh config has no entry for it", Level: msg.LevelError}
		}
		addr := addrs[0]
		label := "User (or user@host)"
		if m.Elsewhere != "" {
			label = "Not using " + m.Dest + " from your ssh config: it is " + m.Elsewhere + ", not this node. " + label
		}
		return PromptRequest{
			Title:   "SSH to " + node + " at " + addr,
			Label:   label,
			Initial: lastUser,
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
				answers.remember(uid, dest, v)
				return sshRequest(dest, answers, uid)
			},
		}
	}
}

// sshRequest hands the terminal to ssh, and reports a session that ssh itself
// could not open or keep.
func sshRequest(dest string, answers *SSHAnswers, node types.UID) ExecRequest {
	return ExecRequest{
		Label:   "ssh " + dest,
		Command: nodessh.New(dest),
		After: func(err error) tea.Msg {
			if err == nil {
				return nil
			}
			answers.forget(node)
			return msg.Toast{Text: "ssh " + dest + ": " + err.Error(), Level: msg.LevelError}
		},
	}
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
