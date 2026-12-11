package app

// End-to-end reproduction of the reported bug: a ConfigMap whose values are a
// multi-kilobyte JSON blob and a plain very-long string. Its yaml page, pushed
// through the real render path at 80 columns, must let the operator read the
// value end to end; the user's report says today "it overflows out of the
// screen view, so it can't be seen."

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/14f3v/kubectl-tui/internal/action/inspect"
	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/style"
	"github.com/14f3v/kubectl-tui/internal/view"
)

const overflowTail = "<THE-TAIL-OF-THE-VALUE>"

func longValueConfigMap() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "big-values", Namespace: "demo", UID: "uid-1", ResourceVersion: "1"},
		Data: map[string]string{
			"blob":        strings.Repeat("x", 5000),
			"policy.json": `{"kind":"Policy","spec":{"users":[` + strings.Repeat(`"alice","bob","carol","dave",`, 120) + `]},"status":` + overflowTail + `}`,
		},
	}
}

// After jumping to the bottom of the yaml page, the long value's tail must be
// on screen, and no line may render wider than the terminal (a line that does
// would wrap in the terminal and push rows off the bottom).
func TestConfigMapLongValueReadableInYamlView(t *testing.T) {
	for _, width := range []int{80, 160} {
		y, err := inspect.YAML(longValueConfigMap())
		if err != nil {
			t.Fatal(err)
		}
		m := &Model{theme: style.Default(), width: width, height: 24, sess: &k8s.Session{}}
		m.pages = []view.Page{view.NewTextView("big-values · yaml", y, style.Default())}

		m.handleKey(textKey('G'))              // jump to the bottom of the page
		out := ansi.Strip(m.renderContent(24)) // the content path that clips lines to the width
		for i, ln := range strings.Split(out, "\n") {
			if w := ansi.StringWidth(ln); w > width {
				t.Errorf("width %d: line %d renders %d cells wide (it would wrap and push rows off screen):\n%q", width, i, w, ln)
			}
		}
		if !strings.Contains(out, overflowTail) {
			t.Errorf("width %d: the long value's tail is unreachable on every screen:\n%s", width, out)
		}
	}
}
