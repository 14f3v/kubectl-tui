package app

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	clientfeatures "k8s.io/client-go/features"
	clientfeaturestesting "k8s.io/client-go/features/testing"
	"k8s.io/client-go/tools/cache"

	"github.com/14f3v/kubectl-tui/internal/config"
	"github.com/14f3v/kubectl-tui/internal/engine"
	"github.com/14f3v/kubectl-tui/internal/engine/columns"
	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/msg"
	"github.com/14f3v/kubectl-tui/internal/view"
)

// nodesModel is a root model on a nodes view holding one node, n1 at 10.0.0.5,
// for a user without an ssh config.
func nodesModel(t *testing.T, readOnly bool) *Model {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	clientfeaturestesting.SetFeatureDuringTest(t, clientfeatures.WatchListClient, false)

	lw := &cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (runtime.Object, error) {
			return &corev1.NodeList{Items: []corev1.Node{{
				ObjectMeta: metav1.ObjectMeta{Name: "n1", UID: "u1"},
				Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.5"}}},
			}}}, nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { return watch.NewFake(), nil },
	}
	eng := engine.NewEngine(t.Context(), func(tea.Msg) {})
	eng.Register("nodes", true, func(sink engine.Sink, _ string) *engine.ViewStore {
		return engine.NewViewStore("nodes", lw, &corev1.Node{}, columns.For("nodes"), sink)
	})
	m := New(Config{Config: config.Config{ReadOnly: readOnly}})
	m.sess = &k8s.Session{Engine: eng}
	m.width, m.height = 100, 30
	openNodes(t, m)
	return m
}

// openNodes navigates to the nodes view and delivers its rows.
func openNodes(t *testing.T, m *Model) {
	t.Helper()
	m.navigate("nodes", "")
	vs := m.sess.Engine.Get("nodes")
	if vs == nil {
		t.Fatal("the nodes view did not start")
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if snap := vs.Snapshot(); len(snap.Rows) == 1 {
			// The page takes only snapshots for its own view, whose id is the last given out.
			m.Update(engine.SnapshotMsg{Kind: "nodes", ViewID: m.sess.Engine.NextViewID() - 1, Snap: snap})
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the node never reached the cache")
		}
	}
}

// runKey sends a key to the root model and returns what its command produced.
func runKey(m *Model, k tea.KeyPressMsg) tea.Msg {
	_, cmd := m.Update(k)
	if cmd == nil {
		return nil
	}
	return cmd()
}

var (
	pressS     = tea.KeyPressMsg{Code: 's', Text: "s"}
	pressEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
)

// SSH makes no API request, so the transport that enforces read-only mode never
// sees it: the flag has to reach both ways of opening a session.
func TestReadOnlyRefusesNodeSSH(t *testing.T) {
	refused := func(how string, got tea.Msg) {
		t.Helper()
		if toast, ok := got.(msg.Toast); !ok || !strings.Contains(toast.Text, "read-only") {
			t.Errorf("%s in read-only mode gave %#v, want a refusal", how, got)
		}
	}
	m := nodesModel(t, true)
	refused("s on a node", runKey(m, pressS))
	m.Update(runKey(m, pressEnter)) // opens the node's menu, on SSH
	refused("SSH in the node menu", runKey(m, pressEnter))
}

// Pages are rebuilt on every navigation; what the user answered must not be.
func TestNodeSSHAnswerOutlivesThePage(t *testing.T) {
	m := nodesModel(t, false)
	req, ok := runKey(m, pressS).(view.PromptRequest)
	if !ok {
		t.Fatal("s on a node the ssh config does not know did not ask for the user")
	}
	req.Action("ops")

	openNodes(t, m)
	if got, ok := runKey(m, pressS).(view.WaitRequest); !ok || !strings.Contains(got.Text, "ops@10.0.0.5") {
		t.Errorf("after leaving and coming back, s gave %#v, want to be connecting to ops@10.0.0.5", got)
	}
}
