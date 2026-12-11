package view

// Behavior pins for the Secret reveal view's cursor-follow: a real cursor
// move pulls the selected key's row into the window from above or below, and
// a no-op j/k (there is no previous/next key) must not touch the window —
// otherwise reading the tail of a revealed value is interrupted by the
// window snapping back to the key row.

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/14f3v/kubectl-tui/internal/style"
)

// cursorRowVisible reports whether the selected key's row is inside the
// window after a render.
func cursorRowVisible(p *secretRevealPage) bool {
	if p.cursor >= len(p.keyRow) {
		return false
	}
	row := p.keyRow[p.cursor]
	return row >= p.offset && row < p.offset+p.height
}

func multiKeySecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "multi", Namespace: "demo"},
		Data: map[string][]byte{
			"aaa": []byte("short"),
			"bbb": []byte("short"),
			"ccc": []byte(strings.Repeat("eyJhbGciOi", 40) + "<TAIL>"),
		},
	}
}

func TestSecretRevealCursorFollow(t *testing.T) {
	p := newSecretRevealPage(nil, style.Default(), multiKeySecret())
	p.View(80, 4) // 4-row frame: the keys sit below the top window

	// A real move down pulls the newly selected key's row into the window.
	p.Update(keyPress("j"))
	p.View(80, 4)
	if !cursorRowVisible(p) {
		t.Fatalf("cursor below the window was not followed: key row %d, window [%d,%d)", p.keyRow[p.cursor], p.offset, p.offset+p.height)
	}

	// Reveal the last key and read the tail of its wrapped value.
	p.Update(keyPress("j"))
	p.Update(keyPress("enter"))
	p.Update(keyPress("G"))
	p.View(80, 4)
	bottom := p.offset
	if bottom <= p.keyRow[2] {
		t.Fatalf("G did not reach the value's tail: offset %d, key row %d", bottom, p.keyRow[2])
	}

	// The reviewer's trigger: j with no next key is a no-op and must keep
	// the reading position, not snap the window back to the key row.
	p.Update(keyPress("j"))
	if p.offset != bottom {
		t.Fatalf("a no-op j dragged the window from %d back to %d, losing the mid-value reading position", bottom, p.offset)
	}

	// A real move up still pulls the selected key's row in from above.
	p.Update(keyPress("k"))
	p.View(80, 4)
	if !cursorRowVisible(p) {
		t.Fatalf("cursor above the window was not followed: key row %d, window [%d,%d)", p.keyRow[p.cursor], p.offset, p.offset+p.height)
	}
}
