package view

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	clientfeatures "k8s.io/client-go/features"
	clientfeaturestesting "k8s.io/client-go/features/testing"
	"k8s.io/client-go/tools/cache"

	"github.com/14f3v/kubectl-tui/internal/action/nodessh"
	"github.com/14f3v/kubectl-tui/internal/engine"
	"github.com/14f3v/kubectl-tui/internal/engine/columns"
	"github.com/14f3v/kubectl-tui/internal/msg"
)

// sshDeps returns Deps whose session has the nodes in its cache, with sshConfig
// as the user's ~/.ssh/config. Node "web" is the row actionPage selects.
func sshDeps(t *testing.T, sshConfig string, nodes ...corev1.Node) Deps {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte(sshConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	clientfeaturestesting.SetFeatureDuringTest(t, clientfeatures.WatchListClient, false)
	sess := testSession(t)
	lw := &cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (runtime.Object, error) {
			return &corev1.NodeList{Items: nodes}, nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { return watch.NewFake(), nil },
	}
	sess.Engine.Register("nodes", true, func(sink engine.Sink, _ string) *engine.ViewStore {
		return engine.NewViewStore("nodes", lw, &corev1.Node{}, columns.For("nodes"), sink)
	})
	vs, err := sess.Engine.Ensure("nodes", "")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); !vs.HasSynced(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the nodes never reached the cache")
		}
	}
	return Deps{Session: sess, SSHAnswers: NewSSHAnswers()}
}

func sshNode(name string, addrs ...corev1.NodeAddress) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)},
		Status:     corev1.NodeStatus{Addresses: addrs},
	}
}

func internalIP(ip string) corev1.NodeAddress {
	return corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: ip}
}

func externalIP(ip string) corev1.NodeAddress {
	return corev1.NodeAddress{Type: corev1.NodeExternalIP, Address: ip}
}

// wantSSH asserts that m hands the terminal to ssh for dest.
func wantSSH(t *testing.T, m tea.Msg, dest string) ExecRequest {
	t.Helper()
	req, ok := m.(ExecRequest)
	if !ok {
		t.Fatalf("got %#v, want an ssh session on %q", m, dest)
	}
	if !reflect.DeepEqual(req.Command, nodessh.New(dest)) {
		t.Fatalf("got %q running %#v, want ssh %q", req.Label, req.Command, dest)
	}
	return req
}

func wantPrompt(t *testing.T, m tea.Msg) PromptRequest {
	t.Helper()
	req, ok := m.(PromptRequest)
	if !ok {
		t.Fatalf("got %#v, want a prompt", m)
	}
	return req
}

func TestNodeSSHConnectsWhenTheConfigKnowsTheNode(t *testing.T) {
	d := sshDeps(t, "Host prod-1\n  HostName 10.0.0.5\nHost gcp-1\n  HostName 34.1.1.1\n",
		sshNode("prod-1", internalIP("10.0.0.5")),
		sshNode("other-name", internalIP("10.0.0.5")),
		sshNode("cloud", externalIP("34.1.1.1"), internalIP("10.0.0.6")))
	wantSSH(t, nodeSSH(d, "prod-1")(), "prod-1")     // by name
	wantSSH(t, nodeSSH(d, "other-name")(), "prod-1") // by HostName
	wantSSH(t, nodeSSH(d, "cloud")(), "gcp-1")       // by the external IP
}

func TestNodeSSHAsksForTheUserOtherwise(t *testing.T) {
	d := sshDeps(t, "", sshNode("a", externalIP("34.1.1.1"), internalIP("10.0.0.5")), sshNode("b", internalIP("10.0.0.6")))

	req := wantPrompt(t, nodeSSH(d, "a")())
	if !strings.Contains(req.Title, "10.0.0.5") {
		t.Errorf("the prompt %q does not say which address it would connect to", req.Title)
	}
	if req.Initial != "" || !req.OneLine {
		t.Errorf("first prompt: Initial %q, OneLine %v", req.Initial, req.OneLine)
	}
	if req.Validate("-oProxyCommand=x") == nil {
		t.Error("an answer ssh would read as an option was accepted")
	}
	wantSSH(t, req.Action("ops"), "ops@10.0.0.5")

	// The answer holds for this node, and suggests the user for the next one.
	wantSSH(t, nodeSSH(d, "a")(), "ops@10.0.0.5")
	if req := wantPrompt(t, nodeSSH(d, "b")()); req.Initial != "ops" {
		t.Errorf("the prompt for the next node opens with %q, want the user typed last", req.Initial)
	}
}

// Node names repeat between clusters, so an alias named like the node may be
// another cluster's machine.
func TestNodeSSHDoesNotUseAnAliasForAnotherMachine(t *testing.T) {
	d := sshDeps(t, "Host worker-1\n  HostName 10.9.9.9\n", sshNode("worker-1", internalIP("10.0.0.5")))
	req := wantPrompt(t, nodeSSH(d, "worker-1")())
	for _, ip := range []string{"10.9.9.9", "10.0.0.5"} {
		if !strings.Contains(req.Title+req.Label, ip) {
			t.Errorf("prompt %q / %q does not name %s", req.Title, req.Label, ip)
		}
	}
	wantSSH(t, req.Action("ops"), "ops@10.0.0.5")
}

// A mistyped user must not be tried again until kubetui restarts.
func TestNodeSSHForgetsAnAnswerThatFailed(t *testing.T) {
	d := sshDeps(t, "", sshNode("a", internalIP("10.0.0.5")))
	session := wantSSH(t, wantPrompt(t, nodeSSH(d, "a")()).Action("osp"), "osp@10.0.0.5")

	if m := session.After(nil); m != nil {
		t.Errorf("a session that ended well reported %#v", m)
	}
	wantSSH(t, nodeSSH(d, "a")(), "osp@10.0.0.5")

	got, ok := session.After(errors.New("Permission denied (publickey)")).(msg.Toast)
	if !ok || got.Level != msg.LevelError || !strings.Contains(got.Text, "osp@10.0.0.5") || !strings.Contains(got.Text, "Permission denied") {
		t.Errorf("failed session reported %#v, want an error naming the destination and the reason", got)
	}
	wantPrompt(t, nodeSSH(d, "a")())
}

func TestNodeSSHWithoutAUsableNode(t *testing.T) {
	d := sshDeps(t, "", sshNode("no-ip", corev1.NodeAddress{Type: corev1.NodeHostName, Address: "no-ip"}))
	if got := runToast(nodeSSH(d, "gone")); !strings.Contains(got, "no longer") {
		t.Errorf("a node that left the cache: %q", got)
	}
	if got := runToast(nodeSSH(d, "no-ip")); !strings.Contains(got, "no IP address") {
		t.Errorf("a node without an address: %q", got)
	}
	if got := runToast(nodeSSH(Deps{Session: testSession(t)}, "a")); !strings.Contains(got, "no live data") {
		t.Errorf("no nodes view: %q", got)
	}
}

func TestNodeMenuOffersSSHFirst(t *testing.T) {
	d := sshDeps(t, "Host prod-1\n", sshNode("prod-1", internalIP("10.0.0.5")))
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	_, cmd := newNodeOpsPage(d, "prod-1").Update(enter)
	wantSSH(t, cmd(), "prod-1")

	d.ReadOnly = true
	_, cmd = newNodeOpsPage(d, "prod-1").Update(enter)
	if got := runToast(cmd); !strings.Contains(got, "read-only") {
		t.Errorf("SSH from the node menu in read-only mode: %q, want a refusal", got)
	}
}

func TestShellKeyIsSSHOnNodes(t *testing.T) {
	if got := advertised(actionPage(t, "nodes", false))["s"]; got != "ssh" {
		t.Errorf("nodes advertise s as %q, want ssh", got)
	}
	if got := advertised(actionPage(t, "pods", false))["s"]; got != "shell" {
		t.Errorf("pods advertise s as %q, want shell", got)
	}
}
