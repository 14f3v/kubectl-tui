package view

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/14f3v/kubectl-tui/internal/clusters"
	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/style"
)

// PushMsg asks the root model to push a page onto the stack (drill-in). The root
// intercepts it before routing to the active page.
type PushMsg struct{ Page Page }

// PopMsg asks the root model to pop the top page (back out of a drill-in).
type PopMsg struct{}

// ConfirmRequest asks the root model to show a modal confirm dialog. On confirm
// the root runs Action as a command; on cancel it is discarded. Danger styles the
// dialog for destructive operations.
type ConfirmRequest struct {
	Title  string
	Prompt string
	Danger bool
	Action func() tea.Msg
}

// PromptRequest asks the root model to show a modal single-line text input (e.g.
// the replica count for a scale). On enter the value is validated with Validate
// (nil means always valid); a non-nil error is shown and the prompt stays open.
// On a valid enter the root runs Action(value) as a command and dismisses; esc
// cancels. Initial pre-fills the field.
type PromptRequest struct {
	Title   string
	Label   string
	Initial string
	// OneLine refuses a paste that holds a line break, with a toast, rather
	// than flattening it into the field: what the prompt asks for (a path) has
	// none, and such a paste is most likely a whole file, which must not be
	// drawn in the field or end up in an error.
	OneLine  bool
	Validate func(string) error
	Action   func(string) tea.Msg
}

// WaitRequest asks the root model to run something slow behind a modal dialog that
// says what is going on. What Run returns is then handled as if it had been sent on its
// own, an ExecRequest or another dialog included.
//
// esc closes the dialog and cancels Run's context. Run then has to undo what it did and
// return soon. After a cancel only a toast from it is shown; an ExecRequest that was
// already on its way is not started, and its After is called with an error instead.
type WaitRequest struct {
	Title string
	Text  string
	Run   func(ctx context.Context) tea.Msg
}

// SwitchContextRequest asks the root model to switch to the cluster Ref names
// (rebuilding the Session). Emitted by the context picker.
type SwitchContextRequest struct{ Ref k8s.ClusterRef }

// ClustersLoaded delivers the picker's rows. Banner holds the standing notes
// drawn above the table: why saved clusters are off, and what could not be
// read. NoStore says why paste, load-file and the saved state are off ("" when
// they are on). Select, if set, is the row to put the cursor on; otherwise it
// goes on the connected cluster's row, else the most recently used one, else
// the row of Current, the default kubeconfig's current-context.
type ClustersLoaded struct {
	Rows    []clusters.Row
	Banner  []BannerLine
	NoStore string
	Select  *k8s.ClusterRef
	Current string
}

// BannerLine is one standing note above the picker's table, drawn faint, or in
// the warning colour when Warn is set.
type BannerLine struct {
	Text string
	Warn bool
}

// StayOnCluster is the pick of the connected cluster: the root model says it is
// already on it, and cancels a switch in flight.
type StayOnCluster struct{ Label string }

// OpenPasteBox asks the root model to open the paste-a-kubeconfig box.
type OpenPasteBox struct{}

// AddKubeconfigFile asks the root model to remember a kubeconfig file by path.
type AddKubeconfigFile struct{ Path string }

// ForgetCluster asks the root model to remove a row's source: a pasted file is
// deleted, a loaded file is forgotten; the file itself is never touched.
type ForgetCluster struct{ Row clusters.Row }

// ReviewCluster asks the root model to show a pasted file that has no state
// record yet, so the user can accept it before connecting.
type ReviewCluster struct{ Row clusters.Row }

// ClusterConnectFailed tells the picker a connect to Ref failed.
type ClusterConnectFailed struct {
	Ref k8s.ClusterRef
	Err string
}

// ExecRequest asks the root model to hand the terminal to a child process through
// the TerminalGate. Exactly one of Command (an interactive tea.ExecCommand, e.g.
// a pod shell) or Process (an *exec.Cmd, e.g. $EDITOR) is set. After, if present,
// runs once the terminal is restored (e.g. the edit's server-side apply).
type ExecRequest struct {
	Label   string
	Command tea.ExecCommand
	Process *exec.Cmd
	After   func(err error) tea.Msg
}

// TextView is a read-only scrollable text page used for YAML and describe output.
// It renders the visible window of lines; the root chrome fits width and height.
// An active filter (the "/" search) highlights every match in the visible text.
type TextView struct {
	title   string
	theme   style.Theme
	lines   []string
	offset  int
	height  int
	filter  string
	needle  string         // lowercased substring to match, when not a regex
	re      *regexp.Regexp // compiled matcher when the filter starts with "~"
	matched []int          // line indices matching the active filter
	matchAt int            // index into matched of the current match

	// Wrapped display rows: the viewport counts rows, not lines, so a value
	// wider than the terminal scrolls within itself instead of being clipped
	// at the screen edge (the reported long-value bug). rows is nil between
	// a change and the render that rebuilds it.
	wrapWidth int      // width rows were last wrapped at; 0 = never
	rows      []string // wrapped rows, ANSI intact
	rowLine   []int    // v.lines index each row came from
	center    int      // line whose current match the viewport centers on next render, or -1
	bottom    bool     // G pressed: put the viewport on the last row

	matchStyle lipgloss.Style // every match
	curStyle   lipgloss.Style // the match n/N is currently on
}

// NewTextView builds a text page titled title over content.
func NewTextView(title, content string, theme style.Theme) *TextView {
	return &TextView{
		title:      title,
		theme:      theme,
		lines:      strings.Split(content, "\n"),
		center:     -1,
		matchStyle: lipgloss.NewStyle().Foreground(theme.Pal.Bg).Background(theme.Pal.Warn),
		curStyle:   lipgloss.NewStyle().Foreground(theme.Pal.Bg).Background(theme.Pal.Accent).Bold(true),
	}
}

func (v *TextView) Init() tea.Cmd     { return nil }
func (v *TextView) Title() string     { return v.title }
func (v *TextView) Kind() string      { return "" }
func (v *TextView) Namespace() string { return "" }
func (v *TextView) Filter() string    { return v.filter }
func (v *TextView) OnEnter() tea.Cmd  { return nil }
func (v *TextView) OnLeave()          {}
func (v *TextView) Summary() Summary  { return Summary{Total: len(v.lines)} }

func (v *TextView) Keys() []key.Binding {
	return []key.Binding{
		key.NewBinding(key.WithKeys("j", "k"), key.WithHelp("j/k", "scroll")),
		key.NewBinding(key.WithKeys("g", "G"), key.WithHelp("g/G", "top/bottom")),
		key.NewBinding(key.WithKeys("enter", "n"), key.WithHelp("enter/n", "next match")),
		key.NewBinding(key.WithKeys("N"), key.WithHelp("N", "prev match")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
	}
}

// SetFilter treats the filter as an in-page search: it records matching lines
// (for n/N and highlighting) and jumps to the first. A leading "~" makes the term
// a case-insensitive regex (mirroring the resource-table filter); otherwise it is
// a case-insensitive substring. An unparseable regex matches nothing.
func (v *TextView) SetFilter(f string) {
	v.filter = f
	v.rows = nil // the highlights change, so the rows are rebuilt on render
	v.matched = v.matched[:0]
	v.matchAt = 0
	v.needle = ""
	v.re = nil
	if f == "" {
		return
	}
	if strings.HasPrefix(f, "~") {
		body := f[1:]
		if body == "" {
			return
		}
		re, err := regexp.Compile("(?i)" + body)
		if err != nil {
			return
		}
		v.re = re
	} else {
		v.needle = strings.ToLower(f)
	}
	for i, ln := range v.lines {
		if len(v.matchRanges(ln)) > 0 {
			v.matched = append(v.matched, i)
		}
	}
	if len(v.matched) > 0 {
		v.center = v.matched[0]
	}
}

// matchRanges returns the [start,end) byte spans of the active filter's matches in
// a line: regex when set, otherwise a case-insensitive substring scan. Zero-width
// matches are skipped so highlighting never renders an empty span.
func (v *TextView) matchRanges(line string) [][2]int {
	if v.re != nil {
		idx := v.re.FindAllStringIndex(line, -1)
		out := make([][2]int, 0, len(idx))
		for _, r := range idx {
			if r[1] > r[0] {
				out = append(out, [2]int{r[0], r[1]})
			}
		}
		return out
	}
	if v.needle == "" {
		return nil
	}
	lower := strings.ToLower(line)
	var out [][2]int
	for from := 0; ; {
		i := strings.Index(lower[from:], v.needle)
		if i < 0 {
			break
		}
		s := from + i
		out = append(out, [2]int{s, s + len(v.needle)})
		from = s + len(v.needle)
	}
	return out
}

// highlight wraps each match span in a highlight style. The current match's line
// uses a brighter style so n/N is easy to track.
func (v *TextView) highlight(line string, isCurrent bool) string {
	ranges := v.matchRanges(line)
	if len(ranges) == 0 {
		return line
	}
	st := v.matchStyle
	if isCurrent {
		st = v.curStyle
	}
	var b strings.Builder
	last := 0
	for _, r := range ranges {
		if r[0] < last {
			continue // defensive against overlaps
		}
		b.WriteString(line[last:r[0]])
		b.WriteString(st.Render(line[r[0]:r[1]]))
		last = r[1]
	}
	b.WriteString(line[last:])
	return b.String()
}

// matchStatus is the faint bottom row shown while a filter is active.
func (v *TextView) matchStatus() string {
	if len(v.matched) == 0 {
		return v.theme.Faint.Render(fmt.Sprintf("no matches for %q", v.filter))
	}
	return v.theme.Faint.Render(fmt.Sprintf("match %d/%d for %q · n/N jump", v.matchAt+1, len(v.matched), v.filter))
}

func (v *TextView) Update(m tea.Msg) (Page, tea.Cmd) {
	k, ok := m.(tea.KeyPressMsg)
	if !ok {
		return v, nil
	}
	switch k.String() {
	case "j", "down":
		v.scroll(1)
	case "k", "up":
		v.scroll(-1)
	case "pgdown", "ctrl+f":
		v.scroll(v.height)
	case "pgup", "ctrl+b":
		v.scroll(-v.height)
	case "g", "home":
		v.offset = 0
	case "G", "end":
		// The wrapped row count is only known once the lines are wrapped, so
		// remember the intent and let View apply it.
		v.bottom = true
	case "enter", "n":
		v.jumpMatch(1)
	case "N":
		v.jumpMatch(-1)
	}
	return v, nil
}

func (v *TextView) View(width, height int) string {
	filtering := v.filter != ""
	body := height
	if filtering {
		body = height - 1 // reserve the bottom row for the match status
		if body < 1 {
			body = 1
		}
	}
	v.height = body
	v.wrap(width)
	if v.bottom {
		v.offset = v.maxOffset()
		v.bottom = false
	}
	if v.center >= 0 {
		if row := v.centerRow(v.center); row >= 0 {
			v.offset = row - v.height/2
		}
		v.center = -1
	}
	if v.offset > v.maxOffset() {
		v.offset = v.maxOffset()
	}
	if v.offset < 0 {
		v.offset = 0
	}
	end := v.offset + body
	if end > len(v.rows) {
		end = len(v.rows)
	}
	rendered := make([]string, 0, end-v.offset)
	for i := v.offset; i < end; i++ {
		rendered = append(rendered, v.rows[i])
	}
	out := strings.Join(rendered, "\n")
	if filtering {
		out += "\n" + v.matchStatus()
	}
	return out
}

// wrap builds the display rows for the given width. A line wider than the
// terminal is wrapped with x/ansi, which is ANSI-aware so the filter
// highlights survive and knows display width, so wide runes wrap correctly;
// a line that fits passes through unchanged, byte for byte. rowLine records
// the logical line each row came from so match jumps land on the right row.
func (v *TextView) wrap(width int) {
	if width < 1 {
		width = 1
	}
	if v.wrapWidth == width && v.rows != nil {
		return
	}
	v.wrapWidth = width
	v.rows = make([]string, 0, len(v.lines))
	v.rowLine = v.rowLine[:0]
	cur := -1
	if len(v.matched) > 0 {
		cur = v.matched[v.matchAt]
	}
	filtering := v.filter != ""
	for i, ln := range v.lines {
		if filtering {
			ln = v.highlight(ln, i == cur)
		}
		if ansi.StringWidth(ln) <= width {
			v.rows = append(v.rows, ln)
			v.rowLine = append(v.rowLine, i)
			continue
		}
		for _, seg := range strings.Split(ansi.Wrap(ln, width, ""), "\n") {
			v.rows = append(v.rows, seg)
			v.rowLine = append(v.rowLine, i)
		}
	}
}

// rowOf is the first display row of a logical line, or -1 before the rows
// have been built.
func (v *TextView) rowOf(line int) int {
	for i, l := range v.rowLine {
		if l == line {
			return i
		}
	}
	return -1
}

// centerRow is the wrapped row that holds the start of the current match on a
// line: the line's first row plus the rows its text before the match fills.
// Wrapping the prefix with the same wrapper counts those rows exactly — a
// plain width division would drift whenever a hyphen or space break lands
// early. The highlight is applied after wrapping and adds no cells, so the
// raw prefix measures the same as the highlighted one.
func (v *TextView) centerRow(line int) int {
	row := v.rowOf(line)
	if row < 0 || v.wrapWidth < 1 {
		return row
	}
	ln := v.lines[line]
	r := v.matchRanges(ln)
	if len(r) == 0 {
		return row
	}
	before := strings.Split(ansi.Wrap(ln[:r[0][0]], v.wrapWidth, ""), "\n")
	return row + len(before) - 1
}

func (v *TextView) scroll(delta int) {
	v.offset += delta
	if v.offset < 0 {
		v.offset = 0
	}
	if v.offset > v.maxOffset() {
		v.offset = v.maxOffset()
	}
}

func (v *TextView) jumpMatch(dir int) {
	if len(v.matched) == 0 {
		return
	}
	v.matchAt = (v.matchAt + dir + len(v.matched)) % len(v.matched)
	v.rows = nil // the current-match highlight moved; rebuild on render
	v.center = v.matched[v.matchAt]
}

func (v *TextView) maxOffset() int {
	if v.height <= 0 {
		return 0
	}
	m := len(v.rows) - v.height
	if m < 0 {
		return 0
	}
	return m
}
