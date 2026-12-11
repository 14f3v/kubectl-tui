package view

// Reproduction tests for the reported bug: a Secret/ConfigMap value that is
// very long (a multi-kilobyte JSON blob, or a plain single-line string)
// "overflows out of the screen view, so it can't be seen." A text page must
// make the whole value readable at small terminal widths: scrolled to the
// bottom, the value's tail is in the visible window.

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/14f3v/kubectl-tui/internal/style"
)

// longTail marks the end of a long fixture value, so a test can tell "the
// tail of this value is on screen" apart from its beginning.
const longTail = "<THE-TAIL-OF-THE-VALUE>"

// The yaml view of a ConfigMap holding a multi-kilobyte single-line value.
// TextView must render it within the terminal width, wrapping so the app's
// edge clip never eats it: after jumping to the bottom at 80 columns, the
// value's tail is on screen. Today the raw line is far wider than the
// terminal, so the app's fitLine clips it at the right edge with "…" and no
// scrolling can ever reach the tail.
func TestTextViewLongLineTailReachable(t *testing.T) {
	for _, width := range []int{80, 160} {
		v := NewTextView("big-values · yaml",
			"data:\n  policy.json: "+strings.Repeat(`{"users":["alice","bob"]},`, 200)+longTail+"\nkind: ConfigMap",
			style.Default())
		v.View(width, 24)       // establishes the page height
		v.Update(keyPress("G")) // jump to the bottom, as G does
		out := ansi.Strip(v.View(width, 24))
		for i, ln := range strings.Split(out, "\n") {
			if w := ansi.StringWidth(ln); w > width {
				t.Errorf("width %d: line %d renders %d cells wide — the app clips it at the screen edge with …, so the rest can never be seen:\n%q", width, i, w, ln)
			}
		}
		if !strings.Contains(out, longTail) {
			t.Errorf("width %d: the long value's tail is never on screen — it is cut off at the right edge with no way to scroll to it:\n%s", width, out)
		}
	}
}

// The Secret reveal view at 80x24, as the frame keeps it: the app's fitBlock
// holds exactly 24 rows on screen, so the page itself must render only its
// visible window (footer pinned last) and a revealed multi-kilobyte value
// must be scrollable to its tail inside that window. The first version of
// this test asserted the page's whole pre-clip output, which let a page with
// no scrolling pass while its tail sat below the frame.
func TestSecretRevealLongValueReadable(t *testing.T) {
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "big", Namespace: "demo"},
		Data:       map[string][]byte{"token.json": []byte(strings.Repeat("eyJhbGciOi", 500) + longTail)},
	}
	p := newSecretRevealPage(nil, style.Default(), sec)
	p.Update(keyPress("enter")) // reveal the only key
	p.Update(keyPress("G"))     // jump to the bottom of the wrapped value
	out := ansi.Strip(p.View(80, 24))

	lines := strings.Split(out, "\n")
	if len(lines) > 24 {
		t.Fatalf("the page renders %d rows, but the frame keeps 24 — the rest falls off the bottom unseen:\n%s", len(lines), out)
	}
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], "reveal/hide") {
		t.Fatalf("the footer must stay pinned as the frame's last row, got:\n%s", out)
	}
	// A row break inside the tail marker is expected — the tail can straddle a
	// wrapped row (it even breaks at the hyphen, a standard wrap point); what
	// must never happen is the tail being unreachable. Compare with the wrap's
	// row breaks and continuation indentation collapsed away.
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' {
			return -1
		}
		return r
	}, out)
	if !strings.Contains(compact, longTail) {
		t.Errorf("a revealed long value's tail is not reachable in the 80x24 frame:\n%s", out)
	}
}
