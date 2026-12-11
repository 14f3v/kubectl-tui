package view

import (
	"sort"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	corev1 "k8s.io/api/core/v1"

	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/style"
)

// secretItem is one data key of a Secret. The decoded value is held in memory
// only for the lifetime of the page and shown solely when the user reveals it.
type secretItem struct {
	key      string
	value    []byte // already base64-decoded by the typed client
	revealed bool
}

// secretRevealPage lists a Secret's data keys with masked values. Pressing enter
// toggles cleartext reveal for the selected key. Values are never rendered until
// explicitly revealed and are never written to logs or the yaml view (redacted).
type secretRevealPage struct {
	sess      *k8s.Session
	theme     style.Theme
	namespace string
	name      string
	stype     string
	items     []secretItem
	cursor    int

	// Row-space scrolling: a revealed value wraps onto many continuation rows,
	// so the body scrolls by rows under a pinned footer, the way the text page
	// does. Without it a revealed long value ran past the frame with its tail
	// unreachable (the reported long-value bug).
	offset int   // first visible body row
	rowsN  int   // body rows after the last render
	height int   // visible body rows after the last render
	keyRow []int // absolute row of each key's first row, after the last render
	bottom bool  // G pressed: put the window on the last row
}

// newSecretRevealPage builds the drill-in from a cached Secret object.
func newSecretRevealPage(sess *k8s.Session, theme style.Theme, secret *corev1.Secret) *secretRevealPage {
	keys := make([]string, 0, len(secret.Data))
	for k := range secret.Data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]secretItem, 0, len(keys))
	for _, k := range keys {
		// Copy the value so the shared cache object is never referenced.
		v := append([]byte(nil), secret.Data[k]...)
		items = append(items, secretItem{key: k, value: v})
	}
	return &secretRevealPage{
		sess:      sess,
		theme:     theme,
		namespace: secret.Namespace,
		name:      secret.Name,
		stype:     string(secret.Type),
		items:     items,
	}
}

func (p *secretRevealPage) Init() tea.Cmd     { return nil }
func (p *secretRevealPage) Title() string     { return p.name + " · secret" }
func (p *secretRevealPage) Kind() string      { return "" }
func (p *secretRevealPage) Namespace() string { return p.namespace }
func (p *secretRevealPage) Filter() string    { return "" }
func (p *secretRevealPage) SetFilter(string)  {}
func (p *secretRevealPage) OnEnter() tea.Cmd  { return nil }
func (p *secretRevealPage) OnLeave()          {}
func (p *secretRevealPage) Summary() Summary  { return Summary{Total: len(p.items)} }

func (p *secretRevealPage) Keys() []key.Binding {
	return []key.Binding{
		key.NewBinding(key.WithKeys("j", "k"), key.WithHelp("j/k", "move")),
		key.NewBinding(key.WithKeys("enter", "space"), key.WithHelp("enter", "reveal/hide")),
		key.NewBinding(key.WithKeys("pgup", "pgdown"), key.WithHelp("pgup/pgdn", "scroll")),
		key.NewBinding(key.WithKeys("g", "G"), key.WithHelp("g/G", "top/bottom")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
	}
}

func (p *secretRevealPage) Update(m tea.Msg) (Page, tea.Cmd) {
	k, ok := m.(tea.KeyPressMsg)
	if !ok {
		return p, nil
	}
	switch k.String() {
	case "j", "down":
		if p.cursor < len(p.items)-1 {
			p.cursor++
			// Follow only on a real move: a no-op j/k must not snap the
			// window back to the key row and lose a mid-value reading position.
			p.followCursor()
		}
	case "k", "up":
		if p.cursor > 0 {
			p.cursor--
			p.followCursor()
		}
	case "pgdown", "ctrl+f":
		p.scroll(p.pageStep())
	case "pgup", "ctrl+b":
		p.scroll(-p.pageStep())
	case "g", "home":
		p.offset = 0
	case "G", "end":
		// The wrapped row count is only known once the body is laid out, so
		// remember the intent and let View apply it.
		p.bottom = true
	case "enter", "space":
		if p.cursor >= 0 && p.cursor < len(p.items) {
			p.items[p.cursor].revealed = !p.items[p.cursor].revealed
		}
	}
	return p, nil
}

// followCursor keeps the selected key's row inside the window when the cursor
// moves, so j/k never leave the selection somewhere invisible.
func (p *secretRevealPage) followCursor() {
	if p.cursor >= len(p.keyRow) { // rows not laid out yet
		return
	}
	row := p.keyRow[p.cursor]
	if row < p.offset {
		p.offset = row
	}
	if row >= p.offset+p.height {
		p.offset = row - p.height + 1
	}
}

func (p *secretRevealPage) scroll(delta int) {
	p.offset += delta
	if p.offset < 0 {
		p.offset = 0
	}
	if m := p.maxOffset(); p.offset > m {
		p.offset = m
	}
}

func (p *secretRevealPage) pageStep() int {
	if p.height < 1 {
		return 1
	}
	return p.height
}

func (p *secretRevealPage) maxOffset() int {
	m := p.rowsN - p.height
	if m < 0 {
		return 0
	}
	return m
}

func (p *secretRevealPage) View(width, height int) string {
	t := p.theme
	stype := p.stype
	if stype == "" {
		stype = "—"
	}
	valWidth := width - 36
	if valWidth < 8 {
		valWidth = 8
	}

	// The body is one flat row space: the header rows, then every key's row
	// and the continuation rows a revealed value wraps onto.
	var rows []string
	rows = append(rows, t.Dim.Render("  type: ")+t.Base.Render(stype), "")
	rows = append(rows, t.ColHeader.Render(pad("  KEY", 26)+pad("SIZE", 8)+"VALUE"))
	if len(p.items) == 0 {
		rows = append(rows, t.Faint.Render("  (no data keys)"))
	}
	keyRow := make([]int, len(p.items))
	for i, it := range p.items {
		keyRow[i] = len(rows)
		marker := "  "
		nameStyle := t.Dim
		if i == p.cursor {
			marker = t.AccentText.Render("▶ ")
			nameStyle = t.Base
		}
		head := marker + nameStyle.Render(pad(it.key, 24)) + t.Faint.Render(pad(strconv.Itoa(len(it.value)), 8))
		if !it.revealed {
			rows = append(rows, head+t.Faint.Render(strings.Repeat("•", min(len(it.value), 16))))
			continue
		}
		// A revealed value wraps to the VALUE column instead of being cut off
		// at the screen edge: a long value flows onto continuation rows
		// aligned under the VALUE column.
		segs := strings.Split(ansi.Wrap(strings.ReplaceAll(string(it.value), "\n", "⏎"), valWidth, ""), "\n")
		for j, seg := range segs {
			row := head
			if j > 0 {
				row = "  " + pad("", 24) + pad("", 8)
			}
			rows = append(rows, row+t.Base.Render(seg))
		}
	}
	p.keyRow = keyRow
	p.rowsN = len(rows)

	// Render only the visible window, footer pinned as the last row, so what
	// the page returns is what the frame keeps: nothing runs past the bottom.
	visible := height - 1
	if visible < 1 {
		visible = 1
	}
	p.height = visible
	if p.bottom {
		p.offset = p.maxOffset()
		p.bottom = false
	}
	if p.offset > p.maxOffset() {
		p.offset = p.maxOffset()
	}
	if p.offset < 0 {
		p.offset = 0
	}
	end := p.offset + visible
	if end > len(rows) {
		end = len(rows)
	}
	return strings.Join(rows[p.offset:end], "\n") +
		"\n" + t.Faint.Render("  enter reveal/hide · esc back")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
