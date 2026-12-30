package debug

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func nodeHolding(images ...string) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}
	for _, im := range images {
		n.Status.Images = append(n.Status.Images, corev1.ContainerImage{Names: []string{im}})
	}
	return n
}

// podOn is a pod whose only container has been pulled by its node.
func podOn(node, name string, c corev1.Container) *corev1.Pod {
	c.Name = "c"
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "demo"},
		Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{c}},
		Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "c", ImageID: "sha256:1"}}},
	}
}

func TestShellImage(t *testing.T) {
	probed := corev1.Container{Image: "example/engine:v1", ReadinessProbe: &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"/bin/sh", "-c", "ls"}}}}}
	notPulled := podOn("n1", "stuck", corev1.Container{Image: "registry.example/busybox:1"})
	notPulled.Status.ContainerStatuses[0].ImageID = ""
	inInit := podOn("n1", "init", corev1.Container{Image: "example/app"})
	inInit.Spec.InitContainers = []corev1.Container{{Name: "i", Image: "example/setup", Command: []string{"bash", "-c", "x"}}}
	inInit.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "i", ImageID: "sha256:2"}}

	for _, tc := range []struct {
		name   string
		has    []runtime.Object
		want   string
		onNode bool
	}{
		{"a known image on the node", []runtime.Object{nodeHolding("example/app:1", "registry.example/library/busybox:1.36")}, "registry.example/library/busybox:1.36", true},
		{"the best of several", []runtime.Object{nodeHolding("ubuntu:24.04", "alpine:3", "busybox:1")}, "busybox:1", true},
		{"a name that only resembles one", []runtime.Object{nodeHolding("example/busybox-exporter:1", "busybox@sha256:ab")}, "busybox", false},
		{"a pod there probed with a shell", []runtime.Object{nodeHolding(), podOn("n1", "p", probed)}, "example/engine:v1", true},
		{"an init container there that ran one", []runtime.Object{nodeHolding(), inInit}, "example/setup", true},
		{"a pod there without a sign of a shell", []runtime.Object{nodeHolding(), podOn("n1", "p", corev1.Container{Image: "example/app"})}, "busybox", false},
		{"an image that never got there", []runtime.Object{nodeHolding(), notPulled}, "busybox", false},
		{"the cluster's own registry", []runtime.Object{nodeHolding(),
			podOn("n2", "hub", corev1.Container{Image: "docker.io/library/busybox:1"}),
			podOn("n2", "short", corev1.Container{Image: "library/busybox:1"}),
			podOn("n2", "own", corev1.Container{Image: "registry.example/alpine:3"})}, "registry.example/alpine:3", false},
		{"nothing known", nil, "busybox", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, onNode := ShellImage(context.Background(), fake.NewClientset(tc.has...), "n1")
			if got != tc.want || onNode != tc.onNode {
				t.Errorf("ShellImage = %q, on the node: %v; want %q, %v", got, onNode, tc.want, tc.onNode)
			}
		})
	}
}

// A user who may not list pods in every namespace can still debug a node.
func TestShellImageWithoutAccess(t *testing.T) {
	cs := fake.NewClientset()
	cs.PrependReactor("*", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	if got, onNode := ShellImage(context.Background(), cs, "n1"); got != "busybox" || onNode {
		t.Errorf("ShellImage = %q, %v, want the fallback", got, onNode)
	}
}
