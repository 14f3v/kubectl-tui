package app

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/14f3v/kubectl-tui/internal/clusters"
	"github.com/14f3v/kubectl-tui/internal/component"
	"github.com/14f3v/kubectl-tui/internal/engine"
	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/msg"
	"github.com/14f3v/kubectl-tui/internal/view"
)

const headerHeight = 5

// View renders the full screen. Alt-screen, title, and the forced dark background
// all live on the returned View, per Bubble Tea v2.
//
// Mouse capture is deliberately left off (MouseModeNone). Nothing handles mouse
// events, and while capture is on the terminal sends every click and drag to the
// program instead of selecting text, so copying a pod name or an error took the
// terminal's override modifier. Turn it on only together with real mouse
// handling.
func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.BackgroundColor = m.theme.Pal.Bg
	v.WindowTitle = m.windowTitle()
	return v
}

// windowTitle is "user@cluster — kubetui", or for a paste saved under its own
// name "user@name (context) — kubetui". Bubble Tea writes it inside an OSC 2
// with no filtering, so every part from the kubeconfig goes through
// clusters.Sanitize: a BEL in a user name would end the sequence and send the
// rest, a clipboard write say, to the terminal raw.
func (m *Model) windowTitle() string {
	if m.sess == nil {
		return "kubetui"
	}
	id := m.sess.Identity
	who := clusters.Sanitize(id.User)
	if who == "" {
		who = "kube"
	}
	where, named := m.contextLabel(id.Context)
	if !named {
		if where = clusters.Sanitize(id.Cluster); where == "" {
			where = clusters.Sanitize(id.Context)
		}
	}
	return who + "@" + where + " — kubetui"
}

// contextLabel is how the header names the context on screen: "name (context)"
// for a paste saved under a name of its own, which is what tells apart pastes
// that all call their context "default", else the context. named says the
// saved name is in it. Both parts are drawn through clusters.Sanitize.
func (m *Model) contextLabel(context string) (label string, named bool) {
	context = clusters.Sanitize(context)
	if name := clusters.Sanitize(m.name); name != "" && name != context {
		return name + " (" + context + ")", true
	}
	return context, false
}

func (m *Model) render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	switch {
	case m.panicInfo != "":
		return m.renderPanic()
	case m.fatal != nil:
		return m.renderFatal()
	case m.beforeConnect():
		return m.renderNoSession()
	}

	cmd := m.renderCommandBar()
	header := m.renderHeader()
	crumb := m.renderBreadcrumb()
	footer := m.renderFooter()

	content := m.renderContent(m.contentHeight())

	frame := strings.Join([]string{cmd, header, crumb, content, footer}, "\n")

	// In command mode, overlay the palette dropdown just under the prompt (row 0),
	// leaving the command bar and footer visible; in filter mode, overlay the
	// suggestion dropdown when there are candidates for the current term.
	if m.mode == modeCommand {
		frame = m.overlayPalette(frame)
	} else if m.mode == modeFilter && len(m.suggest) > 0 {
		frame = m.overlayFilterSuggest(frame)
	}
	return frame
}

// renderNoSession draws the screen before the first connect: a title line, the
// content area and the toast line, with no header or breadcrumb, which describe
// a Session. The content area holds the launch picker, every dialog it opens
// (the paste box, the f prompt, the remove confirm) and help. A direct launch
// has no picker while it connects, so it shows only that.
func (m *Model) renderNoSession() string {
	t := m.theme
	// Help shows over the connect too: drawn behind it, ? would turn help on
	// unseen, and the next q would only close it.
	if m.active() == nil && m.paste == nil && m.prompt == nil && m.confirm == nil && m.wait == nil && !m.showHelp {
		body := t.Base.Render("connecting to cluster…") + "\n\n" + t.Faint.Render("press q to cancel")
		return m.renderCentered(body, t.Dim)
	}
	title := fitLine(" "+t.AccentText.Bold(true).Render("kubetui")+t.Faint.Render(" · pick a cluster"), m.width)
	foot := fitLine("", m.width)
	if m.toast != nil {
		foot = m.renderToast()
	}
	return strings.Join([]string{title, m.renderContent(m.contentHeight()), foot}, "\n")
}

// contentHeight is the height render gives the content area, which holds the
// page, the dialogs and the paste box: the screen less the title and toast
// lines before the first connect, less the command bar, header, breadcrumb
// and footer after it.
func (m *Model) contentHeight() int {
	if m.beforeConnect() {
		return max(m.height-2, 1)
	}
	return max(m.height-1-headerHeight-1-1, 1)
}

// overlayPalette splices the command palette box onto the frame's lines starting
// at row 1 (over the header/breadcrumb), never touching the command bar (row 0)
// or the footer (last row).
func (m *Model) overlayPalette(frame string) string {
	lines := strings.Split(frame, "\n")
	box := m.renderPalette(m.width)
	for i, bl := range box {
		row := 1 + i
		if row >= len(lines)-1 { // keep the footer intact
			break
		}
		lines[row] = fitLine(bl, m.width)
	}
	return strings.Join(lines, "\n")
}

// renderPalette builds the command-palette dropdown lines: a header that teaches
// the controls, then one row per matching command (name · alias hint · desc) with
// the selected row highlighted.
func (m *Model) renderPalette(width int) []string {
	t := m.theme
	matches := m.commandMatches()
	if m.cmdSel >= len(matches) {
		m.cmdSel = len(matches) - 1
	}
	if m.cmdSel < 0 {
		m.cmdSel = 0
	}

	boxW := 64
	if boxW > width-4 {
		boxW = width - 4
	}
	if boxW < 24 {
		boxW = 24
	}
	inner := boxW - 4 // account for border + padding

	// Visible command rows: capped at 10, but no more than fit above the footer
	// (the box is border(2) + header(1) + rows over frame rows 1..height-2). A zero
	// height means the size isn't known yet — use the full cap.
	maxRows := 10
	if m.height > 0 {
		if fit := m.height - 5; fit < maxRows {
			maxRows = fit
		}
	}
	if maxRows < 1 {
		maxRows = 1
	}
	// Scroll the window so the highlighted row stays visible.
	start, end := paletteWindow(m.cmdSel, len(matches), maxRows)

	head := t.AccentText.Bold(true).Render("COMMANDS") + "  " +
		t.Faint.Render("↑↓ select · tab complete · enter run · esc close")
	if len(matches) > 0 {
		pos := fmt.Sprintf("   %d/%d", m.cmdSel+1, len(matches))
		if start > 0 {
			pos += " ↑"
		}
		if end < len(matches) {
			pos += " ↓"
		}
		head += t.Faint.Render(pos)
	}

	var rows []string
	rows = append(rows, head)
	if len(matches) == 0 {
		rows = append(rows, t.Faint.Render("no matching command"))
	}
	for i := start; i < end; i++ {
		c := matches[i]
		name := c.Name
		if sa := shortAlias(c); sa != "" {
			name += " (" + sa + ")"
		}
		selected := i == m.cmdSel
		marker := "  "
		nameStyle := t.Dim
		if selected {
			marker = t.AccentText.Render("▶ ")
			nameStyle = t.Base.Bold(true)
		}
		row := marker + nameStyle.Render(padRight(name, 20)) + t.Faint.Render(c.Desc)
		if selected {
			row = lipgloss.NewStyle().Background(lipgloss.Color("#1a1d2e")).Render(fitLine(row, inner))
		}
		rows = append(rows, row)
	}

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Pal.Accent).
		Padding(0, 1).
		Width(boxW).
		Render(strings.Join(rows, "\n"))
	return strings.Split(box, "\n")
}

// overlayFilterSuggest splices the filter suggestion box under the command bar,
// mirroring overlayPalette.
func (m *Model) overlayFilterSuggest(frame string) string {
	lines := strings.Split(frame, "\n")
	box := m.renderFilterSuggest(m.width)
	for i, bl := range box {
		row := 1 + i
		if row >= len(lines)-1 { // keep the footer intact
			break
		}
		lines[row] = fitLine(bl, m.width)
	}
	return strings.Join(lines, "\n")
}

// renderFilterSuggest builds the filter suggestion dropdown: a header with the
// controls and position, then one row per candidate value for the current term,
// the highlighted one accented. It scrolls to keep the highlight visible.
func (m *Model) renderFilterSuggest(width int) []string {
	t := m.theme
	matches := m.suggest

	boxW := 52
	if boxW > width-4 {
		boxW = width - 4
	}
	if boxW < 20 {
		boxW = 20
	}
	inner := boxW - 4

	maxRows := 8
	if m.height > 0 {
		if fit := m.height - 5; fit < maxRows {
			maxRows = fit
		}
	}
	if maxRows < 1 {
		maxRows = 1
	}
	sel := m.suggestSel
	if sel < 0 {
		sel = 0
	}
	start, end := paletteWindow(sel, len(matches), maxRows)

	head := t.AccentText.Bold(true).Render("SUGGESTIONS") + "  " +
		t.Faint.Render("↑↓ pick · tab next · enter apply · esc close")
	pos := fmt.Sprintf("   %d", len(matches))
	if m.suggestSel >= 0 {
		pos = fmt.Sprintf("   %d/%d", m.suggestSel+1, len(matches))
	}
	if start > 0 {
		pos += " ↑"
	}
	if end < len(matches) {
		pos += " ↓"
	}
	head += t.Faint.Render(pos)

	rows := []string{head}
	for i := start; i < end; i++ {
		val := ansi.Truncate(matches[i], inner-2, "…")
		selected := i == m.suggestSel
		marker := "  "
		valStyle := t.Dim
		if selected {
			marker = t.AccentText.Render("▶ ")
			valStyle = t.Base.Bold(true)
		}
		row := marker + valStyle.Render(val)
		if selected {
			row = lipgloss.NewStyle().Background(lipgloss.Color("#1a1d2e")).Render(fitLine(row, inner))
		}
		rows = append(rows, row)
	}

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Pal.Accent).
		Padding(0, 1).
		Width(boxW).
		Render(strings.Join(rows, "\n"))
	return strings.Split(box, "\n")
}

// ---- command bar ----

// filterHelpText describes the filter for the active page. Only pages offering
// filter completion support "col:a|b" alternation; the TextView-based pages run a
// plain substring search, so the help must not promise them more than they do.
func filterHelpText(p view.Page) string {
	if _, ok := p.(view.FilterCompleter); ok {
		return "filter rows (terms AND · col:a|b for either · ! to invert)"
	}
	return "filter rows (prefix ! to invert)"
}

func (m *Model) renderCommandBar() string {
	t := m.theme
	var left string
	switch m.mode {
	case modeCommand:
		left = t.PinkText.Render(":") + " " + t.Base.Render(m.inputBuf) + t.AccentText.Render("▊")
	case modeFilter:
		left = t.PinkText.Render("/") + " " + t.Base.Render(m.inputBuf) + t.AccentText.Render("▊")
		if m.inputBuf == "" {
			// Teach the filter grammar as placeholder text until the user types.
			// Alternation is only advertised on pages that implement it: the
			// TextView-based pages (yaml, describe, logs) route SetFilter to a plain
			// substring search, and promising them "col:a|b" would be a lie. The
			// pages that support it are exactly those offering filter completion.
			hint := "terms AND · col:val · ~regex · !not · ⇥↑↓ suggest"
			if _, ok := m.active().(view.FilterCompleter); ok {
				hint = "terms AND · col:val · col:a|b OR · ~regex · !not · ⇥↑↓ suggest"
			}
			left += "  " + t.Faint.Render(hint)
		}
	default:
		cmdText := ":"
		if p := m.active(); p != nil {
			cmdText = ":" + p.Title()
		}
		left = t.PinkText.Render(":") + " " + t.Base.Render(strings.TrimPrefix(cmdText, ":"))
	}

	clock := "—"
	if p := m.active(); p != nil {
		if s := p.Summary(); !s.SyncedAt.IsZero() {
			clock = s.SyncedAt.Format("15:04:05")
		}
	}
	right := t.Faint.Render("last sync ") + lipgloss.NewStyle().Foreground(t.Pal.OK).Render(clock)
	if m.sess != nil {
		if n := m.sess.Forwards.Count(); n > 0 {
			right = lipgloss.NewStyle().Foreground(t.Pal.Cyan).Render("⇄ "+strconv.Itoa(n)) + t.Faint.Render("  ·  ") + right
		}
	}
	return spread(left, right, m.width)
}

// ---- header ----

// renderHeader draws the identity of the cluster on screen, the page's counts
// and gauges, and its keys. The identity comes from the kubeconfig (and the
// version from the server), so it is drawn through clusters.Sanitize: a CR in a
// context name would move the cursor back over the header.
func (m *Model) renderHeader() string {
	t := m.theme
	var id k8s.Identity // blank before the first connect
	if m.sess != nil {
		id = m.sess.Identity
	}
	for _, f := range []*string{&id.Context, &id.Cluster, &id.User, &id.Namespace, &id.K8sVersion} {
		*f = clusters.Sanitize(*f)
	}
	usable := m.width - 4
	if usable < 12 {
		usable = 12
	}
	wA := usable * 30 / 100
	wB := usable * 34 / 100
	wC := usable - wA - wB

	labelA := lipgloss.NewStyle().Foreground(t.Pal.Accent)
	labelB := lipgloss.NewStyle().Foreground(t.Pal.Cyan)
	val := t.Base
	dim := t.Dim

	// Each value is cut to its column: a long context (an EKS ARN, or a
	// paste's name before it) would otherwise wrap and push the rows below
	// it out of the header.
	// Two clusters differ at the end of their names (an ARN's cluster, a GKE
	// context's last part), so a value keeps its end.
	vw := max(wA-9, 1)
	cut := func(s string) string { return keepEnd(orDash(s), vw) }
	colA := []string{
		kv("Context", m.fitContext(id.Context, vw), 9, labelA, val),
		kv("Cluster", cut(id.Cluster), 9, labelA, val),
		kv("User", cut(id.User), 9, labelA, val),
		kv("Kubetui", Version, 9, labelA, dim),
		kv("K8s Rev", cut(id.K8sVersion), 9, labelA, dim),
	}

	nsLabel := id.Namespace
	if nsLabel == "" {
		nsLabel = "all"
	}
	sum := view.Summary{}
	kind := "—"
	if p := m.active(); p != nil {
		sum = p.Summary()
		kind = p.Title()
	}
	cpuCell := t.Faint.Render("metrics n/a")
	memCell := t.Faint.Render("metrics n/a")
	if m.metricsOK {
		cpuCell = component.Gauge(m.clusterCPU, 16, t) + " " + t.Dim.Render(pctStr(m.clusterCPU))
		memCell = component.Gauge(m.clusterMem, 16, t) + " " + t.Dim.Render(pctStr(m.clusterMem))
	}
	colB := []string{
		kv("Namespace", nsLabel, 10, labelB, val),
		kv("Resource", kind, 10, labelB, val),
		labelB.Render(padRight("Count", 10)) + component.Count(sum.Total, sum.OK, sum.Warn, sum.Err, t),
		labelB.Render(padRight("CPU", 10)) + cpuCell,
		labelB.Render(padRight("MEM", 10)) + memCell,
	}

	colC := m.renderKeyGrid()

	block := lipgloss.JoinHorizontal(lipgloss.Top,
		lipgloss.NewStyle().Width(wA).Render(strings.Join(colA, "\n")),
		"  ",
		lipgloss.NewStyle().Width(wB).Render(strings.Join(colB, "\n")),
		"  ",
		lipgloss.NewStyle().Width(wC).Render(strings.Join(colC, "\n")),
	)
	return fitBlock(block, m.width, headerHeight)
}

// keepEnd fits s into w cells. When it does not fit, the start is cut and a
// leading … stands in for it, because the end of a context, cluster or user
// name is the part that tells one from another. s must already be sanitized,
// so no escape sequence is split.
func keepEnd(s string, w int) string {
	if w < 1 {
		w = 1
	}
	over := ansi.StringWidth(s) - w
	if over <= 0 {
		return s
	}
	if w == 1 {
		return "…"
	}
	out := ansi.TruncateLeft(s, over+1, "…")
	if ansi.StringWidth(out) > w {
		// The cut fell inside a wide rune, which TruncateLeft keeps.
		out = ansi.TruncateLeft(s, over+2, "…")
	}
	return out
}

// minCtxCells is the least room worth giving "(…context)" next to a saved name.
const minCtxCells = 5

// fitContext is contextLabel cut to w cells. The saved name comes first and is
// cut (from its end: the user chose it and knows how it starts) only when it
// alone is wider than w. The "(context)" gets what is left, cut from its start
// to keep the end and the closing paren, and is dropped when too little is left.
func (m *Model) fitContext(context string, w int) string {
	context = clusters.Sanitize(context)
	name := clusters.Sanitize(m.name)
	if name == "" || name == context {
		return keepEnd(orDash(context), w)
	}
	nw := ansi.StringWidth(name)
	if nw >= w {
		return ansi.Truncate(name, w, "…")
	}
	if context == "" {
		return name
	}
	// name + " (" + ctx + ")"
	room := w - nw - 3
	if ansi.StringWidth(context) <= room {
		return name + " (" + context + ")"
	}
	if room < minCtxCells {
		return name
	}
	return name + " (" + keepEnd(context, room) + ")"
}

// renderKeyGrid lays the active page's context keys into a 2-column grid.
func (m *Model) renderKeyGrid() []string {
	t := m.theme
	var binds []key.Binding
	if p := m.active(); p != nil {
		binds = p.Keys()
	}
	hints := make([]string, 0, len(binds))
	for _, b := range binds {
		h := b.Help()
		if h.Key == "" {
			continue
		}
		hints = append(hints, component.KeyHint(h.Key, h.Desc, t))
	}
	// Pair up into rows of two, max 5 rows.
	rows := make([]string, 0, headerHeight)
	for i := 0; i < len(hints) && len(rows) < headerHeight; i += 2 {
		left := lipgloss.NewStyle().Width(18).Render(hints[i])
		right := ""
		if i+1 < len(hints) {
			right = hints[i+1]
		}
		rows = append(rows, left+right)
	}
	for len(rows) < headerHeight {
		rows = append(rows, "")
	}
	return rows
}

// ---- breadcrumb ----

func (m *Model) renderBreadcrumb() string {
	t := m.theme
	p := m.active()
	if p == nil {
		return fitLine("", m.width)
	}
	sum := p.Summary()
	ns := clusters.Sanitize(p.Namespace()) // the first one is the kubeconfig's
	if ns == "" {
		ns = "all"
	}
	left := t.Faint.Render("<") +
		t.AccentText.Render(p.Title()) +
		t.Faint.Render("(") + t.CyanText.Render(ns) + t.Faint.Render(")") +
		t.Dim.Render("["+itoa(sum.Total)+"]") +
		t.Faint.Render(">")

	if sum.Phase == engine.PhaseStale {
		left += "  " + lipgloss.NewStyle().Foreground(t.Pal.Warn).Bold(true).Render("STALE")
	}

	var right string
	if f := p.Filter(); f != "" {
		right = t.Faint.Render("/ ") + t.Dim.Render(f)
	} else {
		right = t.Faint.Render("/ filter")
	}
	return spread(left, right, m.width)
}

// ---- footer ----

func (m *Model) renderFooter() string {
	if m.toast != nil {
		return m.renderToast()
	}
	t := m.theme
	chips := []string{
		component.Chip(":", "cmd", t),
		component.Chip("/", "filter", t),
		component.Chip("?", "help", t),
		component.Chip("↑↓", "nav", t),
		component.Chip("enter", "select", t),
		component.Chip("d", "describe", t),
		component.Chip("l", "logs", t),
		component.Chip("esc", "back", t),
		component.Chip("q", "quit", t),
	}
	return fitLine(strings.Join(chips, " "), m.width)
}

func (m *Model) renderToast() string {
	t := m.theme
	col := t.Pal.Info
	switch m.toast.Level {
	case msg.LevelSuccess:
		col = t.Pal.OK
	case msg.LevelWarn:
		col = t.Pal.Warn
	case msg.LevelError:
		col = t.Pal.Err
	}
	// A toast is one line, and it often quotes a name or an error: line breaks
	// become spaces and other control characters go, as in a pasted prompt.
	return fitLine(lipgloss.NewStyle().Foreground(col).Render("• "+singleLine(m.toast.Text)), m.width)
}

// ---- content ----

func (m *Model) renderContent(h int) string {
	if m.wait != nil {
		return m.renderWait(h)
	}
	if m.prompt != nil {
		return m.renderPrompt(h)
	}
	if m.confirm != nil {
		return m.renderConfirm(h)
	}
	if m.paste != nil {
		return m.renderPasteBox(h)
	}
	if m.showHelp {
		return m.renderHelp(h)
	}
	p := m.active()
	if p == nil {
		return fitBlock("", m.width, h)
	}
	sum := p.Summary()
	if sum.Phase == engine.PhaseTerminal && sum.Error != nil {
		return m.renderBanner(sum.Error, h)
	}
	return fitBlock(p.View(m.width, h), m.width, h)
}

func (m *Model) renderBanner(e *engine.EngineErr, h int) string {
	t := m.theme
	title := "cannot watch this resource"
	// The hint has to stay true: r is only wired while this banner is showing.
	hint := "press r to retry this view"
	switch e.Class {
	case engine.ClassForbidden:
		title = "forbidden — your account cannot watch this resource"
	case engine.ClassAuth:
		title = "credentials expired — re-authenticate, then press r"
		hint = "r rebuilds the session, re-running your credential plugin"
	case engine.ClassTLS:
		title = "TLS error connecting to the cluster"
	}
	body := lipgloss.NewStyle().Foreground(t.Pal.Err).Bold(true).Render(title) + "\n\n" +
		t.Faint.Render(e.Detail) + "\n\n" +
		t.Faint.Render(hint)
	return m.renderCentered(body, t.Base)
}

func (m *Model) renderConfirm(h int) string {
	t := m.theme
	titleColor := t.Pal.Accent
	if m.confirm.danger {
		titleColor = t.Pal.Err
	}
	boxW := 60
	if boxW > m.width-8 {
		boxW = m.width - 8
	}
	if boxW < 20 {
		boxW = 20
	}
	title := lipgloss.NewStyle().Foreground(titleColor).Bold(true).Render(m.confirm.title)
	prompt := t.Dim.Render(m.confirm.prompt)
	hint := lipgloss.NewStyle().Foreground(t.Pal.OK).Render("[y] confirm") + "   " + t.Faint.Render("[n] cancel")
	inner := title + "\n\n" + prompt + "\n\n" + hint
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(titleColor).
		Padding(1, 3).
		Width(boxW).
		Render(inner)
	return fitBlock(lipgloss.Place(m.width, h, lipgloss.Center, lipgloss.Center, box), m.width, h)
}

func (m *Model) renderPrompt(h int) string {
	t := m.theme
	titleColor := t.Pal.Accent
	boxW := 60
	if boxW > m.width-8 {
		boxW = m.width - 8
	}
	if boxW < 20 {
		boxW = 20
	}
	title := lipgloss.NewStyle().Foreground(titleColor).Bold(true).Render(m.prompt.title)
	// The input line: label, the current buffer, and a block cursor.
	field := t.Base.Render(m.prompt.buf) + lipgloss.NewStyle().Foreground(titleColor).Render("▌")
	label := ""
	if m.prompt.label != "" {
		label = t.Dim.Render(m.prompt.label+": ") + field
	} else {
		label = field
	}
	inner := title + "\n\n" + label
	if m.prompt.errMsg != "" {
		inner += "\n" + lipgloss.NewStyle().Foreground(t.Pal.Err).Render(m.prompt.errMsg)
	}
	inner += "\n\n" + lipgloss.NewStyle().Foreground(t.Pal.OK).Render("[enter] apply") + "   " + t.Faint.Render("[esc] cancel   [ctrl+u] clear")
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(titleColor).
		Padding(1, 3).
		Width(boxW).
		Render(inner)
	return fitBlock(lipgloss.Place(m.width, h, lipgloss.Center, lipgloss.Center, box), m.width, h)
}

func (m *Model) renderHelp(h int) string {
	t := m.theme
	var b strings.Builder
	b.WriteString(t.AccentText.Bold(true).Render("kubetui — keys"))
	b.WriteString("\n\n")
	globals := [][2]string{
		{":", "command line (:pods, :ns, :ctx, :q)"},
		{"/", filterHelpText(m.active())},
		{"j/k ↑/↓", "move cursor"},
		{"g/G", "top / bottom"},
		{"enter", "drill in"},
		{"?", "toggle this help"},
		{"esc", "back / clear filter"},
		{"q", "quit"},
	}
	if m.beforeConnect() {
		// Only the picker's keys, ? and q work yet.
		globals = [][2]string{
			{"j/k ↑/↓", "move cursor"},
			{"?", "toggle this help"},
			{"q", "quit"},
		}
	}
	for _, g := range globals {
		b.WriteString(t.PinkText.Render(padRight(g[0], 12)) + t.Dim.Render(g[1]) + "\n")
	}
	if p := m.active(); p != nil {
		b.WriteString("\n" + t.AccentText.Render("actions") + "\n")
		for _, bind := range p.Keys() {
			hp := bind.Help()
			b.WriteString(t.PinkText.Render(padRight(hp.Key, 12)) + t.Dim.Render(hp.Desc) + "\n")
		}
	}
	b.WriteString("\n" + t.Faint.Render("press any key to close"))
	return fitBlock(b.String(), m.width, h)
}

// ---- fatal / panic / centered ----

// renderFatal is for an internal error only: a failed connect returns to the
// cluster picker instead.
func (m *Model) renderFatal() string {
	t := m.theme
	body := lipgloss.NewStyle().Foreground(t.Pal.Err).Bold(true).Render("internal error") +
		"\n\n" + t.Dim.Render(m.fatal.Error()) +
		"\n\n" + t.Faint.Render("q to quit")
	return m.renderCentered(body, t.Base)
}

func (m *Model) renderPanic() string {
	t := m.theme
	body := lipgloss.NewStyle().Foreground(t.Pal.Err).Bold(true).Render("internal error (recovered)") +
		"\n\n" + t.Dim.Render(m.panicInfo) +
		"\n\n" + t.Faint.Render("press r to resume · q to quit")
	return m.renderCentered(body, t.Base)
}

func (m *Model) renderCentered(body string, _ lipgloss.Style) string {
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, body)
}

// ---- layout helpers ----

// spread places left and right on one line separated by filler, truncating to
// width if the two would overlap.
func spread(left, right string, width int) string {
	lw := lipgloss.Width(left)
	rw := lipgloss.Width(right)
	if lw+rw+1 > width {
		// Not enough room; keep the left, drop the right.
		return fitLine(left, width)
	}
	gap := width - lw - rw
	return left + strings.Repeat(" ", gap) + right
}

// fitLine truncates or right-pads a single line to exactly width columns.
func fitLine(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	w := lipgloss.Width(s)
	if w > width {
		return ansi.Truncate(s, width, "…")
	}
	return s + strings.Repeat(" ", width-w)
}

// fitBlock forces s to exactly height lines, each fit to width.
func fitBlock(s string, width, height int) string {
	lines := strings.Split(s, "\n")
	out := make([]string, height)
	for i := 0; i < height; i++ {
		if i < len(lines) {
			out[i] = fitLine(lines[i], width)
		} else {
			out[i] = strings.Repeat(" ", width)
		}
	}
	return strings.Join(out, "\n")
}

// kv renders "label value" with the label padded and styled.
func kv(label, value string, labelW int, labelStyle, valueStyle lipgloss.Style) string {
	return labelStyle.Render(padRight(label, labelW)) + valueStyle.Render(value)
}

// padRight pads s to w display columns. It measures with lipgloss rather than
// len() because byte length is not display width: a name with any non-ASCII rune
// would be padded short, and this sits in the same layouts as fitLine, which is
// x/ansi-based. docs/ARCHITECTURE.md states the rule — width math never uses len().
func padRight(s string, w int) string {
	pad := w - lipgloss.Width(s)
	if pad <= 0 {
		return s
	}
	return s + strings.Repeat(" ", pad)
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// itoa is a tiny int formatter used by the breadcrumb count.
func itoa(n int) string { return strconv.Itoa(n) }

// pctStr formats a utilization percentage as a right-sized "NN%".
func pctStr(pct float64) string {
	if pct < 0 {
		pct = 0
	}
	return strconv.Itoa(int(pct+0.5)) + "%"
}
