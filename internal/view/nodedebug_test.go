package view

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/14f3v/kubectl-tui/internal/msg"
)

// debugCluster has node n1, which holds busybox, and starts every pod in state.
func debugCluster(state corev1.ContainerState) *fake.Clientset {
	cs := fake.NewClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "n1"},
		Status:     corev1.NodeStatus{Images: []corev1.ContainerImage{{Names: []string{"registry.example/busybox:1"}}}},
	})
	cs.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		p := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		p.Name = "node-debugger-x"
		p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "debugger", State: state}}
		return false, nil, nil
	})
	return cs
}

func podsLeft(t *testing.T, cs *fake.Clientset) int {
	t.Helper()
	pods, err := cs.CoreV1().Pods("").List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return len(pods.Items)
}

// launch answers the image prompt of cmd with what it opens with, and runs the pod.
func launch(t *testing.T, ctx context.Context, cmd tea.Cmd) (PromptRequest, tea.Msg) {
	t.Helper()
	look, ok := cmd().(WaitRequest)
	if !ok {
		t.Fatal("looking for an image shows no dialog")
	}
	ask := wantPrompt(t, look.Run(t.Context()))
	start, ok := ask.Action(ask.Initial).(WaitRequest)
	if !ok {
		t.Fatal("starting the pod shows no dialog that esc cancels")
	}
	return ask, start.Run(ctx)
}

func TestNodeDebugOpensAShellAndCleansUp(t *testing.T) {
	cs := debugCluster(corev1.ContainerState{Running: &corev1.ContainerStateRunning{}})
	p := actionPage(t, "nodes", false)
	p.sess.Session.CS = cs
	p.allRows[0].Name = "n1"
	p.table.SetRows(p.allRows)

	ask, got := launch(t, t.Context(), p.debugAction())
	if ask.Initial != "registry.example/busybox:1" || !strings.Contains(ask.Label, "already has") {
		t.Errorf("the prompt opens with %q (%s), want the image the node holds", ask.Initial, ask.Label)
	}
	if !strings.Contains(ask.Label, "privileged") || ask.Validate(" ") == nil {
		t.Errorf("the prompt %q must say what it launches, and refuse no image", ask.Label)
	}
	req, ok := got.(ExecRequest)
	if !ok || podsLeft(t, cs) != 1 {
		t.Fatalf("got %#v, want a shell in the pod", got)
	}
	if m, ok := req.After(nil).(msg.Toast); !ok || m.Level != msg.LevelSuccess || podsLeft(t, cs) != 0 {
		t.Errorf("after the shell: %#v, %d pods left", m, podsLeft(t, cs))
	}
}

func TestNodeDebugThatDoesNotStart(t *testing.T) {
	stuck := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}
	cs := debugCluster(stuck)
	d := Deps{Session: testSession(t)}
	d.Session.CS = cs
	_, got := launch(t, t.Context(), nodeDebug(d, "n1"))
	want := "node debug: the node cannot pull the image (ImagePullBackOff): registry.example/busybox:1"
	if m, ok := got.(msg.Toast); !ok || m.Text != want || podsLeft(t, cs) != 0 {
		t.Errorf("got %#v with %d pods left, want %q", got, podsLeft(t, cs), want)
	}

	cs = debugCluster(corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}})
	d.Session.CS = cs
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, got = launch(t, ctx, nodeDebug(d, "n1"))
	if m, ok := got.(msg.Toast); !ok || m.Text != "node debug: cancelled" || podsLeft(t, cs) != 0 {
		t.Errorf("cancelled: got %#v with %d pods left", got, podsLeft(t, cs))
	}

	// When the pod is still there, that comes first.
	cs = debugCluster(stuck)
	cs.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.DeadlineExceeded
	})
	d.Session.CS = cs
	_, got = launch(t, t.Context(), nodeDebug(d, "n1"))
	if m, ok := got.(msg.Toast); !ok || !strings.HasPrefix(m.Text, "node debug: pod default/node-debugger-x is still there") {
		t.Errorf("not removed: got %#v", got)
	}
}
