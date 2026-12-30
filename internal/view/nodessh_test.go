package view

import (
	"context"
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

// answering has every host answer, or fail with err, without connecting anywhere.
func answering(t *testing.T, err error) {
	t.Helper()
	was := reachSSH
	reachSSH = func(context.Context, string) error { return err }
	t.Cleanup(func() { reachSSH = was })
}

// wantSSH asserts that m connects to dest and, once it answers, hands the terminal to
// ssh.
func wantSSH(t *testing.T, m tea.Msg, dest string) ExecRequest {
	t.Helper()
	wait, ok := m.(WaitRequest)
	if !ok {
		t.Fatalf("got %#v, want to be connecting to %q", m, dest)
	}
	if !strings.Contains(wait.Text, dest) {
		t.Errorf("the dialog says %q, not where it is connecting to", wait.Text)
	}
	answering(t, nil)
	m = wait.Run(t.Context())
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
	if !strings.Contains(req.Label, "user@worker-1") {
		t.Errorf("label %q does not say how to use the entry after all", req.Label)
	}
	wantSSH(t, req.Action("ops"), "ops@10.0.0.5")
}

// A mistyped user must not be tried again until kubetui restarts.
func TestNodeSSHAsksAgainAfterAFailure(t *testing.T) {
	d := sshDeps(t, "", sshNode("a", internalIP("10.0.0.5")), sshNode("b", internalIP("10.0.0.6")))
	session := wantSSH(t, wantPrompt(t, nodeSSH(d, "a")()).Action("osp"), "osp@10.0.0.5")
	if m := session.After(nil); m != nil {
		t.Errorf("a session that ended well reported %#v", m)
	}
	wantSSH(t, wantPrompt(t, nodeSSH(d, "b")()).Action("root"), "root@10.0.0.6")

	// The failure is that of a session opened with the remembered answer.
	session = wantSSH(t, nodeSSH(d, "a")(), "osp@10.0.0.5")
	got, ok := session.After(errors.New("Host key verification failed.")).(msg.Toast)
	if !ok || got.Level != msg.LevelError {
		t.Errorf("failed session reported %#v, want an error", got)
	}
	req := wantPrompt(t, nodeSSH(d, "a")())
	if req.Initial != "osp" {
		t.Errorf("the prompt opens with %q, want this node's own answer to correct", req.Initial)
	}
	wantSSH(t, req.Action("ops"), "ops@10.0.0.5")
	wantSSH(t, nodeSSH(d, "a")(), "ops@10.0.0.5")
}

// A host that does not answer must not get the terminal: while ssh has it, the only way
// out is one that the TUI cannot show. Like any failure, it asks again.
func TestNodeSSHKeepsTheTerminalUntilTheHostAnswers(t *testing.T) {
	d := sshDeps(t, "", sshNode("a", internalIP("10.0.0.5")))
	wait, ok := wantPrompt(t, nodeSSH(d, "a")()).Action("ops").(WaitRequest)
	if !ok {
		t.Fatal("connecting does not show the dialog that esc cancels")
	}
	answering(t, errors.New("connect to host 10.0.0.5 port 22: no answer in 10s"))
	got, ok := wait.Run(t.Context()).(msg.Toast)
	if !ok || got.Level != msg.LevelError || got.Text != "ssh: connect to host 10.0.0.5 port 22: no answer in 10s" {
		t.Errorf("a host that does not answer gave %#v", got)
	}
	if req := wantPrompt(t, nodeSSH(d, "a")()); req.Initial != "ops" {
		t.Errorf("the prompt opens with %q, want the answer to correct", req.Initial)
	}
}

// Adding an entry to the ssh config is how to make an answer permanent, or to
// correct one, so it must not take a restart.
func TestNodeSSHPrefersANewConfigEntryToAnAnswer(t *testing.T) {
	d := sshDeps(t, "", sshNode("a", internalIP("10.0.0.5")))
	wantSSH(t, wantPrompt(t, nodeSSH(d, "a")()).Action("root@wrong-box"), "root@wrong-box")
	home, _ := os.UserHomeDir()
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host dc-1\n  HostName 10.0.0.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantSSH(t, nodeSSH(d, "a")(), "dc-1")
}

// An answer belongs to one node of one cluster, and follows it to a new address.
func TestNodeSSHAnswersBelongToTheNode(t *testing.T) {
	answers := NewSSHAnswers()
	at := func(uid, ip string) Deps {
		n := sshNode("worker-1", internalIP(ip))
		n.UID = types.UID(uid)
		d := sshDeps(t, "", n)
		d.SSHAnswers = answers
		return d
	}
	wantSSH(t, wantPrompt(t, nodeSSH(at("cluster-a", "10.0.0.5"), "worker-1")()).Action("ops"), "ops@10.0.0.5")
	wantSSH(t, nodeSSH(at("cluster-a", "10.0.0.7"), "worker-1")(), "ops@10.0.0.7")

	other := wantPrompt(t, nodeSSH(at("cluster-b", "10.0.0.9"), "worker-1")())
	wantSSH(t, other.Action("root@box"), "root@box")
	// A host is no suggestion for another node; the user typed before it still is.
	if req := wantPrompt(t, nodeSSH(at("cluster-c", "10.0.0.11"), "worker-1")()); req.Initial != "ops" {
		t.Errorf("the prompt for another node opens with %q, want ops", req.Initial)
	}
}

func TestNodeSSHWithoutAUsableNode(t *testing.T) {
	d := sshDeps(t, "Host listed\n  HostName 10.0.0.5\n", sshNode("no-ip"), sshNode("listed"))
	if got := runToast(nodeSSH(d, "gone")); !strings.Contains(got, "no longer") {
		t.Errorf("a node that left the cache: %q", got)
	}
	if got := runToast(nodeSSH(Deps{Session: testSession(t)}, "a")); !strings.Contains(got, "no live data") {
		t.Errorf("no nodes view: %q", got)
	}

	// Without an IP to go to, only a full user@host will do.
	req := wantPrompt(t, nodeSSH(d, "no-ip")())
	if !strings.Contains(req.Title, "no IP address") || req.Validate("ops") == nil {
		t.Errorf("node without an address: title %q, a user alone gave %v", req.Title, req.Validate("ops"))
	}
	wantSSH(t, req.Action("ops@box"), "ops@box")
	if req := wantPrompt(t, nodeSSH(d, "listed")()); !strings.Contains(req.Label, "10.0.0.5") {
		t.Errorf("label %q hides the entry the config does have", req.Label)
	}
}

// The toast is one line cut at the screen's edge, and ssh gives its reason last.
func TestSSHFailureFitsAnOrdinaryScreen(t *testing.T) {
	for _, c := range []struct{ dest, reason, want string }{
		{"ops@10.20.101.40", "ssh: connect to host 10.20.101.40 port 22: Connection refused", "ssh: connect to host 10.20.101.40 port 22: Connection refused"},
		{"ops@10.20.101.40", "ssh: connect to host 10.20.101.40 port 22: Operation timed out", "ssh: connect to host 10.20.101.40 port 22: Operation timed out"},
		{"ops@10.20.101.40", "ops@10.20.101.40: Permission denied (publickey).", "ssh: ops@10.20.101.40: Permission denied (publickey)."},
		{"dc-n01", "Connection to 172.18.0.5 closed by remote host.", "ssh dc-n01: Connection to 172.18.0.5 closed by remote host."},
		{"ops@10.20.101.40", "cancelled", "ssh ops@10.20.101.40: cancelled"},
	} {
		got := sshFailure(c.dest, c.reason)
		if got != c.want {
			t.Errorf("sshFailure(%q, %q) = %q, want %q", c.dest, c.reason, got, c.want)
		}
		if len("• "+got) > 80 {
			t.Errorf("%q does not fit 80 columns", got)
		}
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
	// The page has no live nodes, which only the ssh action would mention.
	_, cmd := actionPage(t, "nodes", false).Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if got := runToast(cmd); !strings.Contains(got, "no live data for nodes") {
		t.Errorf("s on a node: %q, want the ssh action", got)
	}
	if got := advertised(actionPage(t, "pods", false))["s"]; got != "shell" {
		t.Errorf("pods advertise s as %q, want shell", got)
	}
}
