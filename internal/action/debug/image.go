package debug

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// fallbackImage is what a node has to pull when no image to start from is known.
const fallbackImage = "busybox"

// lookupTimeout bounds ShellImage, which only saves the user some typing.
const lookupTimeout = 5 * time.Second

// ShellImage picks the image to start a debug container on node from. Many clusters
// cannot reach a public registry, so the best image is one the node already holds;
// onNode says that it is. Otherwise it is one that the cluster uses from a registry of
// its own, and busybox when there is none.
func ShellImage(ctx context.Context, cs kubernetes.Interface, node string) (image string, onNode bool) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()

	var here, elsewhere []candidate
	if n, err := cs.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{}); err == nil {
		for _, im := range n.Status.Images {
			for _, name := range im.Names {
				here = appendNamed(here, name)
			}
		}
	}
	// ResourceVersion 0 is answered from the API server's cache: this lists every pod.
	pods, err := cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{ResourceVersion: "0"})
	if err == nil {
		for i := range pods.Items {
			p := &pods.Items[i]
			for _, im := range shellImages(p) {
				if p.Spec.NodeName == node {
					here = append(here, im)
				} else if ownRegistry(im.image) {
					elsewhere = append(elsewhere, im)
				}
			}
		}
	}
	if im := best(here); im != "" {
		return im, true
	}
	return cmp.Or(best(elsewhere), fallbackImage), false
}

// candidate is an image that has a shell. The lower its rank, the better it suits.
type candidate struct {
	image string
	rank  int
}

func best(cs []candidate) string {
	if len(cs) == 0 {
		return ""
	}
	return slices.MinFunc(cs, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.image, b.image))
	}).image
}

// shellNames are images known by name to have a shell, best first.
var shellNames = []string{"busybox", "alpine", "netshoot", "debian", "ubuntu"}

// appendNamed adds image to cs when its name alone says that it has a shell. A name by
// digest is left out: the node lists the same image by its tag as well, if it has one.
func appendNamed(cs []candidate, image string) []candidate {
	if strings.Contains(image, "@") {
		return cs
	}
	name, _, _ := strings.Cut(path.Base(image), ":")
	if rank := slices.Index(shellNames, name); rank >= 0 {
		cs = append(cs, candidate{image, rank})
	}
	return cs
}

// shellImages returns the images of p's containers that have a shell, by their name or
// because the container is made to run one, and that p's node has pulled.
func shellImages(p *corev1.Pod) []candidate {
	pulled := map[string]bool{}
	for _, st := range slices.Concat(p.Status.ContainerStatuses, p.Status.InitContainerStatuses) {
		pulled[st.Name] = st.ImageID != ""
	}
	var out []candidate
	for _, c := range slices.Concat(p.Spec.Containers, p.Spec.InitContainers) {
		if !pulled[c.Name] {
			continue
		}
		out = appendNamed(out, c.Image)
		if runsShell(&c) {
			out = append(out, candidate{c.Image, len(shellNames)})
		}
	}
	return out
}

// runsShell reports whether c's command or one of its probes is a shell.
func runsShell(c *corev1.Container) bool {
	commands := [][]string{c.Command}
	for _, probe := range []*corev1.Probe{c.LivenessProbe, c.ReadinessProbe, c.StartupProbe} {
		if probe != nil && probe.Exec != nil {
			commands = append(commands, probe.Exec.Command)
		}
	}
	return slices.ContainsFunc(commands, func(cmd []string) bool {
		return len(cmd) > 0 && slices.Contains([]string{"sh", "ash", "bash", "dash"}, path.Base(cmd[0]))
	})
}

// ownRegistry reports whether image names a registry other than Docker Hub, which is
// the one that nodes are most often cut off from.
func ownRegistry(image string) bool {
	host, _, ok := strings.Cut(image, "/")
	return ok && strings.ContainsAny(host, ".:") && host != "docker.io" && !strings.HasSuffix(host, ".docker.io")
}
