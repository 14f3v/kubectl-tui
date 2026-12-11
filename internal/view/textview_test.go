package view

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/14f3v/kubectl-tui/internal/style"
)

func TestTextViewSubstringFilter(t *testing.T) {
	v := NewTextView("d", "spec:\n  replicas: 3\n  Replicas note\nstatus: ok", style.Default())
	v.height = 10
	v.SetFilter("replicas")

	// Both the lowercase and the capitalized line match (case-insensitive).
	if len(v.matched) != 2 {
		t.Fatalf("matched lines = %v, want 2", v.matched)
	}
	// The match span covers exactly the needle.
	got := v.matchRanges("  replicas: 3")
	if len(got) != 1 || got[0] != [2]int{2, 10} {
		t.Fatalf("ranges = %v, want [[2 10]]", got)
	}
	if len(v.matchRanges("  Replicas note")) != 1 {
		t.Fatal("case-insensitive substring did not match a capitalized occurrence")
	}
	// Multiple occurrences on one line.
	v.SetFilter("a")
	if got := v.matchRanges("aXaXa"); len(got) != 3 {
		t.Fatalf("multi-occurrence ranges = %v, want 3", got)
	}
	// No match.
	v.SetFilter("zzz")
	if len(v.matched) != 0 || v.matchRanges("nothing here") != nil {
		t.Fatalf("expected no matches; matched=%v", v.matched)
	}
	// Clearing the filter resets state.
	v.SetFilter("")
	if v.needle != "" || v.re != nil || len(v.matched) != 0 {
		t.Fatal("empty filter should clear match state")
	}
}

func TestTextViewRegexFilter(t *testing.T) {
	v := NewTextView("d", "replicas: 3\nreplicaSet: x\nother: y", style.Default())
	v.height = 10
	v.SetFilter("~replica[a-z]*")

	if v.re == nil {
		t.Fatal("~ prefix should compile a regex")
	}
	if len(v.matched) != 2 {
		t.Fatalf("regex matched lines = %v, want 2", v.matched)
	}
	// Case-insensitive: "replicaSet" matches "replica[a-z]*".
	if got := v.matchRanges("replicaSet: x"); len(got) != 1 || got[0] != [2]int{0, 10} {
		t.Fatalf("regex ranges = %v, want [[0 10]]", got)
	}
	// An unparseable regex matches nothing rather than erroring.
	v.SetFilter("~[unclosed")
	if v.re != nil || len(v.matched) != 0 {
		t.Fatalf("invalid regex should match nothing; matched=%v", v.matched)
	}
}

func TestTextViewHighlightWraps(t *testing.T) {
	v := NewTextView("d", "replicas: 3", style.Default())
	v.height = 10
	v.SetFilter("replicas")
	// The highlighted line must still contain the text and be longer than the raw
	// line (ANSI styling was inserted around the match).
	out := v.highlight("replicas: 3", true)
	if len(out) <= len("replicas: 3") {
		t.Fatalf("highlight did not wrap the match: %q", out)
	}
	// A line with no match is returned unchanged.
	if out := v.highlight("status: ok", false); out != "status: ok" {
		t.Fatalf("non-matching line changed: %q", out)
	}
}

// The viewport counts wrapped rows, not logical lines: j steps one row, G
// lands on the last row, and a filter match centers the viewport on the
// wrapped row that holds it — not merely on the matched line's first row,
// which can leave a match deep inside a wide line off-screen while the
// status bar names it the current match. A match inside a line wider than
// the terminal was unreachable — the reported long-value bug.
func TestTextViewViewportCountsWrappedRows(t *testing.T) {
	fill := "  fill: " + strings.Repeat("f", 100)
	// The needle is its own word, so wrapping never splits it across rows.
	needle := "  policy.json: " + strings.Repeat(`{"u":"a"},`, 20) + " needle9z"
	v := NewTextView("d", "data:\n"+fill+"\n"+needle+"\nkind: ConfigMap", style.Default())
	v.View(20, 4) // wrap at 20 columns, four rows on screen

	v.Update(keyPress("j"))
	if v.offset != 1 {
		t.Fatalf("j scrolled to %d, want 1 wrapped row", v.offset)
	}

	v.Update(keyPress("G"))
	v.View(20, 4)
	if v.offset != v.maxOffset() {
		t.Fatalf("G left offset at %d, want the bottom %d", v.offset, v.maxOffset())
	}

	v.SetFilter("needle9z")
	out := ansi.Strip(v.View(20, 4))
	if row := v.centerRow(v.matched[0]); row < v.offset || row >= v.offset+4 {
		t.Fatalf("the match is on row %d, outside the viewport [%d,%d)", row, v.offset, v.offset+4)
	}
	// The rendered body — minus the status row, which echoes the filter term —
	// must actually show the match.
	lines := strings.Split(out, "\n")
	body := strings.Join(lines[:len(lines)-1], "\n")
	if !strings.Contains(body, "needle9z") {
		t.Fatalf("the current match is not in the viewport, though the status bar names it:\n%s", out)
	}
}
