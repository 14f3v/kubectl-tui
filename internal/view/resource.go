package view

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/14f3v/kubectl-tui/internal/action/csr"
	"github.com/14f3v/kubectl-tui/internal/action/debug"
	"github.com/14f3v/kubectl-tui/internal/action/editor"
	"github.com/14f3v/kubectl-tui/internal/action/execshell"
	"github.com/14f3v/kubectl-tui/internal/action/inspect"
	pfres "github.com/14f3v/kubectl-tui/internal/action/portforward"
	"github.com/14f3v/kubectl-tui/internal/action/rollout"
	"github.com/14f3v/kubectl-tui/internal/action/scale"
	"github.com/14f3v/kubectl-tui/internal/action/write"
	"github.com/14f3v/kubectl-tui/internal/component"
	"github.com/14f3v/kubectl-tui/internal/engine"
	"github.com/14f3v/kubectl-tui/internal/engine/columns"
	"github.com/14f3v/kubectl-tui/internal/k8s"
	"github.com/14f3v/kubectl-tui/internal/metrics"
	"github.com/14f3v/kubectl-tui/internal/msg"
	"github.com/14f3v/kubectl-tui/internal/style"
)

// resourcePage is the generic table page shared by every core kind. It watches
// one engine kind, renders a windowed table, and applies a live filter. Kind-
// specific behavior (extra keys, drill-in) is layered by wrapping this page.
type resourcePage struct {
	kind  string
	title string

	sess  deps
	theme style.Theme
	table *component.Table

	viewID    uint64
	namespace string

	remote  engine.Remote[columns.Row]
	allRows []columns.Row
	filter  string

	metrics   map[string]metrics.PodUsage // pod usage keyed by ns/name (pods only)
	cpuCol    int                         // CPU column index, or -1
	memCol    int                         // MEM column index, or -1
	colTitles []string                    // column headers, for "col:" filter scoping

	// podSelector, when set, scopes a pods page to only the pods it matches — used
	// to drill from a workload into the pods it owns (deployment → pods).
	podSelector labels.Selector
}

// deps mirrors Deps but lets resourcePage store the session without re-importing.
type deps = Deps

// Option customizes a resource page at construction.
type Option func(*resourcePage)

// WithInitialSort opens the page sorted by a column and direction (e.g. events
// newest-first) instead of the default NAME-ascending.
func WithInitialSort(col int, desc bool) Option {
	return func(p *resourcePage) { p.table.SetSortState(col, desc) }
}

// WithPodSelector scopes a pods page to only the pods matching sel — used to drill
// from a workload into the pods it owns.
func WithPodSelector(sel labels.Selector) Option {
	return func(p *resourcePage) { p.podSelector = sel }
}

// newResourcePage builds a generic page for a kind.
func newResourcePage(kind, title string, d Deps, opts ...Option) *resourcePage {
	tbl := component.NewTable(d.Theme)
	if proj := columns.For(kind); proj != nil {
		tbl.SetColumns(proj.Columns())
	}
	p := &resourcePage{
		kind:      kind,
		title:     title,
		sess:      d,
		theme:     d.Theme,
		table:     tbl,
		namespace: d.Namespace,
		cpuCol:    -1,
		memCol:    -1,
	}
	if proj := columns.For(kind); proj != nil {
		cols := proj.Columns()
		p.colTitles = make([]string, len(cols))
		for i, c := range cols {
			p.colTitles[i] = c.Title
			switch c.Title {
			case "CPU":
				p.cpuCol = i
			case "MEM":
				p.memCol = i
			}
		}
	}
	for _, o := range opts {
		o(p)
	}
	return p
}

func (p *resourcePage) Init() tea.Cmd { return nil }

func (p *resourcePage) Title() string     { return p.title }
func (p *resourcePage) Kind() string      { return p.kind }
func (p *resourcePage) Namespace() string { return p.namespace }
func (p *resourcePage) Filter() string    { return p.filter }

func (p *resourcePage) OnEnter() tea.Cmd {
	vs, err := p.sess.Session.Engine.Ensure(p.kind, p.namespace)
	if err != nil {
		return func() tea.Msg { return msg.Toast{Text: err.Error(), Level: msg.LevelError} }
	}
	p.viewID = p.sess.Session.Engine.NextViewID()
	vs.SetViewID(p.viewID)
	// Paint the current cache immediately; further snapshots arrive via the sink.
	p.apply(vs.Snapshot())
	return nil
}

func (p *resourcePage) OnLeave() {
	p.sess.Session.Engine.StopIfScreenScoped(p.kind)
}

func (p *resourcePage) SetFilter(f string) {
	p.filter = f
	p.reapplyFilter()
}

// FilterMatches returns completion candidates for the filter's last term.
func (p *resourcePage) FilterMatches(buf string) (string, string, []string) {
	return filterMatches(buf, p.allRows, p.colTitles)
}

func (p *resourcePage) Summary() Summary {
	total, ok, warn, errc := statusCounts(p.allRows)
	return Summary{
		Total:    total,
		OK:       ok,
		Warn:     warn,
		Err:      errc,
		Phase:    p.remote.Phase,
		Error:    p.remote.Err,
		SyncedAt: p.remote.SyncedAt,
	}
}

func (p *resourcePage) Keys() []key.Binding {
	shell := keyShell
	if p.kind == "nodes" {
		shell = keySSH
	}
	keys := []key.Binding{
		keyEnter, keyDescribe, keyLogs, shell, keyYAML,
	}
	// The generic edit entries stay off kinds the registry marks read-only
	// (#46: APIService is curated by kube-aggregator, not us).
	if _, ok := p.editableInfo(); ok {
		keys = append(keys, keyEdit, keyLabel)
	}
	keys = append(keys, keyDelete, keyKill, keyPortFwd, keySelect, keySortNext, keySortDir)
	// Workload-only actions are advertised only where they apply.
	if scale.Scalable(p.kind) {
		keys = append(keys, keyScale)
	}
	if rollout.Restartable(p.kind) {
		keys = append(keys, keyRollout)
	}
	if p.settable() {
		keys = append(keys, keySet)
	}
	if p.kind == "pods" {
		keys = append(keys, keyDebug, keyCopy)
	}
	if p.kind == "nodes" {
		keys = append(keys, keyDebug)
	}
	if p.kind == "certificatesigningrequests" {
		keys = append(keys, keyApprove, keyDeny)
	}
	return keys
}

// settable reports whether the set/patch menu applies to this kind (pod-template
// workloads and bare pods).
func (p *resourcePage) settable() bool {
	return p.kind == "pods" || scale.Scalable(p.kind) || rollout.Restartable(p.kind)
}

// editableInfo is the registry entry when the generic edit paths — the e
// full-spec edit and the L label/annotate prompts — apply to this kind. Kinds
// the registry marks read-only (APIService, #46: view and delete only) have
// none.
func (p *resourcePage) editableInfo() (k8s.ResourceInfo, bool) {
	info, ok := k8s.ResourceFor(p.kind)
	return info, ok && !info.ReadOnly
}

func (p *resourcePage) Update(m tea.Msg) (Page, tea.Cmd) {
	switch t := m.(type) {
	case engine.SnapshotMsg:
		if t.Kind == p.kind && t.ViewID == p.viewID {
			p.apply(t.Snap)
		}
		return p, nil
	case metrics.Snapshot:
		if t.Available {
			p.metrics = t.Pods
		} else {
			p.metrics = nil
		}
		p.reapplyFilter()
		return p, nil
	case tea.KeyPressMsg:
		return p.handleKey(t)
	}
	return p, nil
}

func (p *resourcePage) handleKey(k tea.KeyPressMsg) (Page, tea.Cmd) {
	switch {
	case key.Matches(k, keyUp):
		p.table.MoveUp()
	case key.Matches(k, keyDown):
		p.table.MoveDown()
	case key.Matches(k, keyPageUp):
		p.table.PageUp()
	case key.Matches(k, keyPageDown):
		p.table.PageDown()
	case key.Matches(k, keyHome):
		p.table.Home()
	case key.Matches(k, keyEnd):
		p.table.End()
	case key.Matches(k, keyYAML):
		return p, p.yamlAction()
	case key.Matches(k, keyDescribe):
		return p, p.describeAction()
	case key.Matches(k, keyLogs):
		return p, p.logsAction()
	case key.Matches(k, keyDelete):
		return p, p.deleteAction(false)
	case key.Matches(k, keyKill):
		return p, p.deleteAction(true)
	case key.Matches(k, keyShell):
		return p, p.shellAction()
	case key.Matches(k, keyEdit):
		return p, p.editAction()
	case key.Matches(k, keyPortFwd):
		return p, p.portForwardAction()
	case key.Matches(k, keySelect):
		p.table.ToggleMark()
		p.table.MoveDown()
	case key.Matches(k, keyCopy):
		return p, p.copyAction()
	case key.Matches(k, keyScale):
		return p, p.scaleAction()
	case key.Matches(k, keyRollout):
		return p, p.rolloutAction()
	case key.Matches(k, keySet):
		return p, p.setAction()
	case key.Matches(k, keyLabel):
		return p, p.labelAction()
	case key.Matches(k, keyDebug):
		return p, p.debugAction()
	case key.Matches(k, keyApprove):
		return p, p.csrDecision(true)
	case key.Matches(k, keyDeny):
		return p, p.csrDecision(false)
	case key.Matches(k, keySortNext):
		p.cycleSort()
	case key.Matches(k, keySortDir):
		p.toggleSortDir()
	case key.Matches(k, keyEnter):
		return p, p.enterAction()
	}
	return p, nil
}

// cycleSort advances the sort to the next column (wrapping), ascending.
func (p *resourcePage) cycleSort() {
	n := p.table.ColumnCount()
	if n == 0 {
		return
	}
	col, _ := p.table.SortColumn()
	p.table.SetSortState((col+1)%n, false)
}

// toggleSortDir flips the current sort column's direction.
func (p *resourcePage) toggleSortDir() {
	col, _ := p.table.SortColumn()
	p.table.SetSort(col) // re-selecting the current column toggles direction
}

// csrDecision approves or denies the selected CertificateSigningRequest.
func (p *resourcePage) csrDecision(approve bool) tea.Cmd {
	if p.kind != "certificatesigningrequests" {
		return nil
	}
	if p.sess.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	sess, name := p.sess.Session, row.Name
	title, past, danger := "Approve CSR", "approved", false
	if !approve {
		title, past, danger = "Deny CSR", "denied", true
	}
	act := func() tea.Msg {
		var err error
		if approve {
			err = csr.Approve(sess.Context(), sess.CS, name, "via kubetui")
		} else {
			err = csr.Deny(sess.Context(), sess.CS, name, "via kubetui")
		}
		if err != nil {
			return msg.Toast{Text: name + ": " + err.Error(), Level: msg.LevelError}
		}
		return msg.Toast{Text: name + " " + past, Level: msg.LevelSuccess}
	}
	return func() tea.Msg {
		return ConfirmRequest{Title: title, Prompt: title[:len(title)-4] + " " + name + "?", Danger: danger, Action: act}
	}
}

// debugAction adds an ephemeral debug container to the selected pod and execs a
// shell into it — how you get a shell on a distroless pod. The add + wait run off
// the UI thread inside the prompt action, then the exec hands over the terminal.
//
// On a node it opens a shell in a privileged pod there instead.
func (p *resourcePage) debugAction() tea.Cmd {
	if p.kind == "nodes" {
		if row, ok := p.table.Selected(); ok {
			return nodeDebug(p.sess, row.Name)
		}
		return nil
	}
	if p.kind != "pods" {
		return toast("debug: select a pod or node", msg.LevelInfo)
	}
	if p.sess.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	sess, ns, pod := p.sess.Session, row.Namespace, row.Name
	return func() tea.Msg {
		return PromptRequest{
			Title:   "Debug " + pod,
			Label:   "Image",
			Initial: "busybox",
			Action: func(image string) tea.Msg {
				image = strings.TrimSpace(image)
				if image == "" {
					image = "busybox"
				}
				name, err := debug.AddEphemeralContainer(sess.Context(), sess.CS, ns, pod, image, "")
				if err != nil {
					return msg.Toast{Text: "debug: " + err.Error(), Level: msg.LevelError}
				}
				if err := debug.WaitRunning(sess.Context(), sess.CS, ns, pod, name); err != nil {
					return msg.Toast{Text: "debug: " + err.Error(), Level: msg.LevelError}
				}
				return ExecRequest{Label: "debug", Command: execshell.New(sess.RestCfg, sess.CS, ns, pod, name, nil)}
			},
		}
	}
}

// setAction opens the set/patch menu for the selected workload or pod.
func (p *resourcePage) setAction() tea.Cmd {
	if !p.settable() {
		return toast("set: select a pod or workload", msg.LevelInfo)
	}
	if p.sess.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	page := newSetMenuPage(p.sess.Session, p.theme, p.kind, row.Namespace, row.Name)
	return func() tea.Msg { return PushMsg{Page: page} }
}

// labelAction opens the label/annotation menu for the selected resource.
func (p *resourcePage) labelAction() tea.Cmd {
	if p.sess.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	if _, ok := p.editableInfo(); !ok {
		return toast("label/annotate not supported for "+p.kind, msg.LevelError)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	page := newMetaMenuPage(p.sess.Session, p.theme, p.kind, row.Namespace, row.Name)
	return func() tea.Msg { return PushMsg{Page: page} }
}

// enterAction drills into the selected row: a pod's containers, or a secret's
// (masked) data keys. For other kinds enter is a no-op for now (their detail
// views can be added later).
func (p *resourcePage) enterAction() tea.Cmd {
	switch {
	case p.kind == "pods":
		return p.enterPod()
	case p.kind == "secrets":
		return p.enterSecret()
	case p.kind == "namespaces":
		return p.enterNamespace()
	case p.kind == "nodes":
		return p.enterNode()
	case p.kind == "cronjobs":
		return p.enterCronJob()
	case logsWorkload(p.kind):
		return p.enterWorkload()
	default:
		return nil
	}
}

// enterWorkload drills into a workload's pods, scoped to the pods its selector
// matches (k9s-style deployment → pods → containers). esc backs out to the list.
func (p *resourcePage) enterWorkload() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	vs := p.sess.Session.Engine.Get(p.kind)
	if vs == nil {
		return toast("no live data for "+p.kind, msg.LevelError)
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	ls := workloadSelector(obj)
	if ls == nil {
		return toast(row.Name+" has no pod selector", msg.LevelWarn)
	}
	selector, err := metav1.LabelSelectorAsSelector(ls)
	if err != nil || selector.Empty() {
		return toast(row.Name+" has no usable pod selector", msg.LevelWarn)
	}
	deps := p.sess
	deps.Namespace = row.Namespace
	title := singularKind(p.kind) + "/" + row.Name + " · pods"
	page := newResourcePage("pods", title, deps, WithPodSelector(selector))
	return func() tea.Msg { return PushMsg{Page: page} }
}

// enterCronJob opens the cronjob actions menu (trigger / suspend / resume).
func (p *resourcePage) enterCronJob() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	page := newCronJobMenuPage(p.sess.Session, p.theme, row.Namespace, row.Name, p.sess.ReadOnly)
	return func() tea.Msg { return PushMsg{Page: page} }
}

// enterNamespace drills into a namespace by scoping the pods view to it (k9s-style
// "open this namespace").
func (p *resourcePage) enterNamespace() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	ns := row.Name
	return func() tea.Msg { return msg.Navigate{Kind: "pods", Namespace: ns} }
}

// enterNode opens the node operations menu (ssh/cordon/uncordon/drain).
func (p *resourcePage) enterNode() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	page := newNodeOpsPage(p.sess, row.Name)
	return func() tea.Msg { return PushMsg{Page: page} }
}

func (p *resourcePage) enterPod() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	vs := p.sess.Session.Engine.Get("pods")
	if vs == nil {
		return nil
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return nil
	}
	page := newContainersPage(p.sess.Session, p.theme, pod)
	return func() tea.Msg { return PushMsg{Page: page} }
}

func (p *resourcePage) enterSecret() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	vs := p.sess.Session.Engine.Get("secrets")
	if vs == nil {
		return nil
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	sec, ok := obj.(*corev1.Secret)
	if !ok {
		return nil
	}
	page := newSecretRevealPage(p.sess.Session, p.theme, sec)
	return func() tea.Msg { return PushMsg{Page: page} }
}

// portForwardAction starts a port-forward for the selected object. A pod forwards
// its own declared container ports; a service or workload (deployment/statefulset/
// replicaset/daemonset) is first resolved to a ready backing pod, whose ports are
// then forwarded. Open ":pf" to see the resolved local ports.
func (p *resourcePage) portForwardAction() tea.Cmd {
	// pods/portforward is a create verb; a read-only account cannot open one.
	if p.sess.ReadOnly {
		return toast("read-only mode: port-forward is disabled", msg.LevelWarn)
	}
	switch {
	case p.kind == "pods":
		return p.forwardPod()
	case p.kind == "services":
		return p.forwardService()
	case forwardableWorkload(p.kind):
		return p.forwardWorkload()
	default:
		return toast("port-forward: select a pod, service, or workload", msg.LevelInfo)
	}
}

// forwardPod forwards the selected pod's ports, reading it from the live cache.
func (p *resourcePage) forwardPod() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	vs := p.sess.Session.Engine.Get("pods")
	if vs == nil {
		return toast("no live data for pods", msg.LevelError)
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return toast("unexpected object type", msg.LevelError)
	}
	ports := podForwardPorts(pod)
	if len(ports) == 0 {
		return toast(row.Name+" declares no container ports", msg.LevelWarn)
	}
	p.sess.Session.Forwards.Start(row.Namespace, row.Name, ports)
	return toast("port-forward starting — open :pf to view", msg.LevelSuccess)
}

// forwardService resolves a ready pod behind the selected service and forwards
// that pod's ports. Pod resolution is a live API call, so it runs off the UI
// thread and reports the outcome as a toast.
func (p *resourcePage) forwardService() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	sess := p.sess.Session
	ns, name := row.Namespace, row.Name
	return func() tea.Msg {
		pod, err := pfres.PodForService(sess.Context(), sess.CS, ns, name)
		if err != nil {
			return msg.Toast{Text: "port-forward " + name + ": " + err.Error(), Level: msg.LevelWarn}
		}
		return startForwardTo(sess, ns, pod, "service/"+name)
	}
}

// forwardWorkload resolves a ready pod from the selected workload's selector and
// forwards that pod's ports.
func (p *resourcePage) forwardWorkload() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	vs := p.sess.Session.Engine.Get(p.kind)
	if vs == nil {
		return toast("no live data for "+p.kind, msg.LevelError)
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	sel := workloadSelector(obj)
	if sel == nil || len(sel.MatchLabels) == 0 {
		return toast(row.Name+" has no pod selector to forward", msg.LevelWarn)
	}
	sess := p.sess.Session
	ns, name := row.Namespace, row.Name
	labels := sel.MatchLabels
	return func() tea.Msg {
		pod, err := pfres.PodForSelector(sess.Context(), sess.CS, ns, labels)
		if err != nil {
			return msg.Toast{Text: "port-forward " + name + ": " + err.Error(), Level: msg.LevelWarn}
		}
		return startForwardTo(sess, ns, pod, singularKind(p.kind)+"/"+name)
	}
}

// startForwardTo fetches the resolved pod's declared ports and starts a forward,
// returning the toast to show. Shared by the service and workload paths; runs on
// the caller's (off-UI) goroutine.
func startForwardTo(sess *k8s.Session, ns, pod, via string) tea.Msg {
	p, err := sess.CS.CoreV1().Pods(ns).Get(sess.Context(), pod, metav1.GetOptions{})
	if err != nil {
		return msg.Toast{Text: "port-forward: " + err.Error(), Level: msg.LevelError}
	}
	ports := podForwardPorts(p)
	if len(ports) == 0 {
		return msg.Toast{Text: pod + " declares no container ports", Level: msg.LevelWarn}
	}
	sess.Forwards.Start(ns, pod, ports)
	return msg.Toast{Text: "port-forward starting " + via + " → " + pod + " — open :pf", Level: msg.LevelSuccess}
}

// forwardableWorkload reports whether a kind can be port-forwarded by resolving to
// a backing pod.
func forwardableWorkload(kind string) bool {
	switch kind {
	case "deployments", "statefulsets", "replicasets", "daemonsets":
		return true
	}
	return false
}

// copyAction opens the file copy (kubectl cp) menu for the selected pod.
func (p *resourcePage) copyAction() tea.Cmd {
	// Both directions run tar through pods/exec, so both are create verbs — and
	// the upload direction writes straight into the container.
	if p.sess.ReadOnly {
		return toast("read-only mode: file copy is disabled", msg.LevelWarn)
	}
	if p.kind != "pods" {
		return toast("copy: select a pod", msg.LevelInfo)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	page := newCpMenuPage(p.sess.Session, p.theme, row.Namespace, row.Name, "")
	return func() tea.Msg { return PushMsg{Page: page} }
}

// podForwardPorts collects the pod's distinct container ports as ":remote"
// specs, letting the kernel pick each local port.
func podForwardPorts(pod *corev1.Pod) []string {
	seen := map[int32]bool{}
	var out []string
	for _, c := range pod.Spec.Containers {
		for _, port := range c.Ports {
			if port.ContainerPort == 0 || seen[port.ContainerPort] {
				continue
			}
			seen[port.ContainerPort] = true
			out = append(out, ":"+itoa32(port.ContainerPort))
		}
	}
	return out
}

func itoa32(n int32) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// shellAction hands the terminal to an interactive shell in the selected pod, or
// to an SSH session on the selected node.
func (p *resourcePage) shellAction() tea.Cmd {
	if p.kind == "nodes" {
		row, ok := p.table.Selected()
		if !ok {
			return nil
		}
		return nodeSSH(p.sess, row.Name)
	}
	// A shell can change anything inside the container, and RBAC treats it as
	// create on pods/exec — so read-only refuses it, same as a read-only account
	// would. The transport enforces this too; the check here is for the toast.
	if p.sess.ReadOnly {
		return toast("read-only mode: exec is disabled", msg.LevelWarn)
	}
	if p.kind != "pods" {
		return toast("shell: select a pod", msg.LevelInfo)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	sess := p.sess.Session
	cmd := execshell.New(sess.RestCfg, sess.CS, row.Namespace, row.Name, "", nil)
	return func() tea.Msg {
		return ExecRequest{Label: "shell", Command: cmd}
	}
}

// editAction dumps the selected object to $EDITOR and applies changes with SSA.
func (p *resourcePage) editAction() tea.Cmd {
	if p.sess.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	info, ok := p.editableInfo()
	if !ok {
		return toast("edit not supported for "+p.kind, msg.LevelError)
	}
	vs := p.sess.Session.Engine.Get(p.kind)
	if vs == nil {
		return toast("no live data for "+p.kind, msg.LevelError)
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	// A Secret's values are masked in the buffer, so the temp file never holds
	// them. restore keeps them in memory and puts back every value still masked
	// once the editor exits. It is nil for other kinds.
	yamlStr, restore, err := inspect.EditYAML(obj)
	if err != nil {
		return toast("edit: "+err.Error(), msg.LevelError)
	}
	path, sum, err := editor.WriteTemp(yamlStr)
	if err != nil {
		return toast("edit: "+err.Error(), msg.LevelError)
	}
	opened := time.Now() // the editor starts within a frame of this

	sess := p.sess.Session
	ns, name := row.Namespace, row.Name
	after := func(execErr error) tea.Msg {
		elapsed := time.Since(opened)
		defer os.Remove(path)
		if execErr != nil {
			return msg.Toast{Text: "editor: " + execErr.Error(), Level: msg.LevelError}
		}
		changed, aerr := editor.Apply(sess.Context(), sess.Dyn, info.GVR, info.Namespaced, ns, name, path, sum, restore)
		switch {
		case aerr != nil:
			return msg.Toast{Text: "apply " + name + ": " + aerr.Error(), Level: msg.LevelError}
		case !changed:
			if hint := editor.QuickExitHint(elapsed); hint != "" {
				return msg.Toast{Text: hint, Level: msg.LevelWarn}
			}
			return msg.Toast{Text: "no changes", Level: msg.LevelInfo}
		default:
			return msg.Toast{Text: name + " applied", Level: msg.LevelSuccess}
		}
	}
	return func() tea.Msg {
		return ExecRequest{Label: "edit", Process: editor.Process(path), After: after}
	}
}

// deleteAction confirms and then deletes (or force-deletes) the selected object.
// The delete is fire-and-observe: on success nothing mutates locally; the watch
// removes the row.
func (p *resourcePage) deleteAction(force bool) tea.Cmd {
	if p.sess.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	info, ok := k8s.ResourceFor(p.kind)
	if !ok {
		return toast("delete not supported for "+p.kind, msg.LevelError)
	}

	// Bulk-delete every multi-selected row; fall back to the cursor row when the
	// selection is empty. Targets are snapshotted now so the async confirm acts on
	// what the user saw.
	type target struct{ ns, name string }
	var targets []target
	if marked := p.table.MarkedRows(); len(marked) > 0 {
		for _, r := range marked {
			targets = append(targets, target{r.Namespace, r.Name})
		}
	} else if row, ok := p.table.Selected(); ok {
		targets = append(targets, target{row.Namespace, row.Name})
	}
	if len(targets) == 0 {
		return nil
	}

	sess := p.sess.Session
	what := "deleted"
	if force {
		what = "killed"
	}
	act := func() tea.Msg {
		var okN int
		var firstErr string
		for _, tg := range targets {
			if err := write.Delete(sess.Context(), sess.Dyn, info.GVR, info.Namespaced, tg.ns, tg.name, force); err != nil {
				if firstErr == "" {
					firstErr = err.Error()
				}
				continue
			}
			okN++
		}
		failN := len(targets) - okN
		switch {
		case okN == 0:
			return msg.Toast{Text: "delete failed: " + firstErr, Level: msg.LevelError}
		case failN > 0:
			return msg.Toast{Text: fmt.Sprintf("%s %d/%d, %d failed: %s", what, okN, len(targets), failN, firstErr), Level: msg.LevelWarn}
		case len(targets) == 1:
			return msg.Toast{Text: targets[0].name + " " + what, Level: msg.LevelSuccess}
		default:
			return msg.Toast{Text: fmt.Sprintf("%s %d %s", what, okN, info.Kind), Level: msg.LevelSuccess}
		}
	}

	// Title/prompt read naturally for one object and by count for a bulk selection.
	subject := info.Kind
	if len(targets) == 1 {
		subject = targets[0].name
	} else {
		subject = fmt.Sprintf("%d selected %s", len(targets), info.Kind)
	}
	title := "Delete " + subject
	prompt := "Delete " + subject + "?"
	if force {
		title = "Kill (force-delete) " + subject
		prompt = "Force-delete " + subject + " now with grace period 0?"
	}
	// Preflight the permission so the dialog can warn early (best-effort, first target).
	if allowed, err := write.CanI(sess.Context(), sess.CS, "delete", info.GVR, targets[0].ns); err == nil && !allowed {
		prompt += "  (your account may not be permitted to delete)"
	}

	return func() tea.Msg {
		return ConfirmRequest{Title: title, Prompt: prompt, Danger: true, Action: act}
	}
}

// logsAction follows logs in a new page: a single pod, or — for a workload — every
// pod its selector matches, merged into one tagged stream.
func (p *resourcePage) logsAction() tea.Cmd {
	switch {
	case p.kind == "pods":
		row, ok := p.table.Selected()
		if !ok {
			return nil
		}
		page := NewLogsPage(p.sess.Session, p.theme, row.Namespace, row.Name, "")
		return func() tea.Msg { return PushMsg{Page: page} }
	case logsWorkload(p.kind):
		return p.workloadLogsAction()
	default:
		return toast("logs: select a pod or workload", msg.LevelInfo)
	}
}

// workloadLogsAction resolves the selected workload's pod selector and opens a
// merged multi-pod logs page.
func (p *resourcePage) workloadLogsAction() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	vs := p.sess.Session.Engine.Get(p.kind)
	if vs == nil {
		return toast("no live data for "+p.kind, msg.LevelError)
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	sel := workloadSelector(obj)
	if sel == nil {
		return toast(row.Name+" has no pod selector", msg.LevelWarn)
	}
	title := singularKind(p.kind) + "/" + row.Name + " · logs"
	page := NewMultiLogsPage(p.sess.Session, p.theme, title, row.Namespace, sel)
	return func() tea.Msg { return PushMsg{Page: page} }
}

// scaleAction prompts for a replica count and scales the selected workload.
func (p *resourcePage) scaleAction() tea.Cmd {
	if p.sess.ReadOnly {
		return toast("read-only mode: mutations are disabled", msg.LevelWarn)
	}
	if !scale.Scalable(p.kind) {
		return toast("scale: select a deployment, statefulset or replicaset", msg.LevelInfo)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	cur := ""
	if vs := p.sess.Session.Engine.Get(p.kind); vs != nil {
		if obj, ok := vs.Get(row.Namespace, row.Name); ok {
			cur = currentReplicas(obj)
		}
	}
	sess := p.sess.Session
	kind, ns, name := p.kind, row.Namespace, row.Name
	return func() tea.Msg {
		return PromptRequest{
			Title:    "Scale " + name,
			Label:    "Replicas",
			Initial:  cur,
			Validate: func(s string) error { _, err := scale.ParseReplicas(s); return err },
			Action: func(s string) tea.Msg {
				n, err := scale.ParseReplicas(s)
				if err != nil {
					return msg.Toast{Text: err.Error(), Level: msg.LevelError}
				}
				if err := scale.Scale(sess.Context(), sess.CS, kind, ns, name, n); err != nil {
					return msg.Toast{Text: "scale " + name + ": " + err.Error(), Level: msg.LevelError}
				}
				return msg.Toast{Text: name + " scaled to " + s, Level: msg.LevelSuccess}
			},
		}
	}
}

// rolloutAction opens the rollout menu (restart / status) for the selected workload.
func (p *resourcePage) rolloutAction() tea.Cmd {
	if !rollout.Restartable(p.kind) {
		return toast("rollout: select a deployment, statefulset or daemonset", msg.LevelInfo)
	}
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	page := newRolloutPage(p.sess.Session, p.theme, p.kind, row.Namespace, row.Name, p.sess.ReadOnly)
	return func() tea.Msg { return PushMsg{Page: page} }
}

// logsWorkload reports whether merged multi-pod logs apply to a kind.
func logsWorkload(kind string) bool {
	switch kind {
	case "deployments", "statefulsets", "daemonsets", "replicasets", "jobs":
		return true
	}
	return false
}

// workloadSelector returns a cached workload object's pod selector, or nil.
func workloadSelector(obj any) *metav1.LabelSelector {
	switch o := obj.(type) {
	case *appsv1.Deployment:
		return o.Spec.Selector
	case *appsv1.StatefulSet:
		return o.Spec.Selector
	case *appsv1.DaemonSet:
		return o.Spec.Selector
	case *appsv1.ReplicaSet:
		return o.Spec.Selector
	case *batchv1.Job:
		return o.Spec.Selector
	}
	return nil
}

// currentReplicas renders a cached workload's desired replica count for prefilling
// the scale prompt, or "" if unknown.
func currentReplicas(obj any) string {
	switch o := obj.(type) {
	case *appsv1.Deployment:
		if o.Spec.Replicas != nil {
			return itoa32(*o.Spec.Replicas)
		}
	case *appsv1.StatefulSet:
		if o.Spec.Replicas != nil {
			return itoa32(*o.Spec.Replicas)
		}
	case *appsv1.ReplicaSet:
		if o.Spec.Replicas != nil {
			return itoa32(*o.Spec.Replicas)
		}
	}
	return ""
}

// singularKind maps a plural kind key to a short singular label for titles.
// singularKind turns a plural resource name into its singular for display, e.g.
// the "deployment/web · logs" title. Trimming a trailing "s" is wrong for the
// irregular plurals in the built-in kind set — it produced "ingresse/web" and
// "networkpolicie/web" — so the two patterns Kubernetes actually uses are handled:
// "...ies" from a "y" singular, and "...sses"/"...xes"/"...ches"/"...shes" from a
// singular already ending in a sibilant.
func singularKind(kind string) string {
	switch {
	case strings.HasSuffix(kind, "ies"):
		return strings.TrimSuffix(kind, "ies") + "y"
	case strings.HasSuffix(kind, "sses"),
		strings.HasSuffix(kind, "xes"),
		strings.HasSuffix(kind, "ches"),
		strings.HasSuffix(kind, "shes"):
		return strings.TrimSuffix(kind, "es")
	default:
		return strings.TrimSuffix(kind, "s")
	}
}

// yamlAction reads the selected object from the informer cache and pushes a YAML
// text page. It runs synchronously (the object is already cached).
func (p *resourcePage) yamlAction() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	vs := p.sess.Session.Engine.Get(p.kind)
	if vs == nil {
		return toast("no live data for "+p.kind, msg.LevelError)
	}
	obj, ok := vs.Get(row.Namespace, row.Name)
	if !ok {
		return toast(row.Name+" is no longer in the cache", msg.LevelWarn)
	}
	yamlStr, err := inspect.YAML(obj)
	if err != nil {
		return toast("yaml: "+err.Error(), msg.LevelError)
	}
	tv := NewTextView(row.Name+" · yaml", yamlStr, p.theme)
	return func() tea.Msg { return PushMsg{Page: tv} }
}

// describeAction runs kubectl-style describe as a command (it makes its own API
// calls) and pushes the result as a text page.
func (p *resourcePage) describeAction() tea.Cmd {
	row, ok := p.table.Selected()
	if !ok {
		return nil
	}
	cfg := p.sess.Session.RestCfg
	kind, ns, name, theme := p.kind, row.Namespace, row.Name, p.theme
	return func() tea.Msg {
		out, err := inspect.Describe(cfg, kind, ns, name)
		if err != nil {
			return msg.Toast{Text: "describe: " + err.Error(), Level: msg.LevelError}
		}
		return PushMsg{Page: NewTextView(name+" · describe", out, theme)}
	}
}

func toast(text string, level msg.Level) tea.Cmd {
	return func() tea.Msg { return msg.Toast{Text: text, Level: level} }
}

func (p *resourcePage) View(width, height int) string {
	if height < 2 {
		height = 2
	}
	p.table.SetSize(width, height-1) // one line for the column header
	body := p.table.Body()
	if p.filter != "" && p.table.RowCount() == 0 {
		body = p.emptyFilterBody(width, height-1)
	}
	return p.table.Header() + "\n" + body
}

// emptyFilterBody replaces the blank table with an explanation. An empty result
// is ambiguous on its own — "nothing matched" and "this query can never match"
// look identical — so when the filter is unsatisfiable by construction we say so
// and offer the alternation that does what the user meant.
func (p *resourcePage) emptyFilterBody(width, height int) string {
	lines := []string{"", "  " + p.theme.Faint.Render("no rows match "+p.filter)}
	if hint := unsatisfiableHint(p.filter, p.colTitles); hint != "" {
		lines = append(lines, "", "  "+p.theme.AccentText.Render(hint))
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines[:height], "\n")
}

// apply stores a new snapshot and refreshes the filtered view. When the page is
// scoped to a workload's pods, the snapshot is first narrowed to the matching
// pods so both the table and the header counts reflect only those.
func (p *resourcePage) apply(snap engine.Remote[columns.Row]) {
	p.remote = snap
	p.allRows = snap.Rows
	if p.podSelector != nil {
		p.allRows = p.selectorRows(snap.Rows)
	}
	p.reapplyFilter()
}

// selectorRows keeps only the pod rows whose cached object's labels match
// podSelector, looking each pod up in the live cache.
func (p *resourcePage) selectorRows(rows []columns.Row) []columns.Row {
	vs := p.sess.Session.Engine.Get("pods")
	if vs == nil {
		return nil
	}
	return filterPodRows(rows, p.podSelector, func(ns, name string) (*corev1.Pod, bool) {
		obj, ok := vs.Get(ns, name)
		if !ok {
			return nil, false
		}
		pod, ok := obj.(*corev1.Pod)
		return pod, ok
	})
}

// filterPodRows keeps only the rows whose looked-up pod matches selector. Rows
// whose pod is absent from the cache are dropped. Pure (lookup is injected) so it
// can be unit-tested without a live engine.
func filterPodRows(rows []columns.Row, selector labels.Selector, lookup func(ns, name string) (*corev1.Pod, bool)) []columns.Row {
	out := make([]columns.Row, 0, len(rows))
	for _, r := range rows {
		pod, ok := lookup(r.Namespace, r.Name)
		if !ok {
			continue
		}
		if selector.Matches(labels.Set(pod.Labels)) {
			out = append(out, r)
		}
	}
	return out
}

func (p *resourcePage) reapplyFilter() {
	// Overlay BEFORE filtering. A "cpu:" or "mem:" term has to match what the user
	// can see, and the filter reads cell text — so the join must already have
	// happened. Overlaying afterwards also meant the term compared against the
	// projector's "—" placeholder, which no visible row ever shows.
	p.overlayMetrics(p.allRows)
	p.table.SetRows(filterRows(p.allRows, p.filter, p.colTitles))
}

// overlayMetrics rewrites the CPU/MEM cells — and their sort keys — from the
// latest metrics snapshot. It clones each modified row's cells and keys rather
// than writing into the projector's slices, which are shared with the engine's
// cache. A no-op unless the kind has CPU/MEM columns and metrics are live.
//
// Filling SortKeys is not optional: the projector emits a constant NumKey(0) for
// both columns (it has no metrics client), so without this, sorting by CPU or MEM
// compares zero against zero and silently does nothing.
func (p *resourcePage) overlayMetrics(rows []columns.Row) {
	if p.metrics == nil || (p.cpuCol < 0 && p.memCol < 0) {
		return
	}
	for i := range rows {
		u, ok := p.metrics[rows[i].Namespace+"/"+rows[i].Name]
		if !ok {
			continue
		}
		cells := append([]columns.Cell(nil), rows[i].Cells...)
		keys := append([]columns.SortKey(nil), rows[i].SortKeys...)
		if p.cpuCol >= 0 && p.cpuCol < len(cells) {
			cells[p.cpuCol] = columns.Cell{Text: metrics.FormatCPU(u.CPUMillis), Status: columns.StatusNeutral}
			if p.cpuCol < len(keys) {
				keys[p.cpuCol] = columns.NumKey(float64(u.CPUMillis))
			}
		}
		if p.memCol >= 0 && p.memCol < len(cells) {
			cells[p.memCol] = columns.Cell{Text: metrics.FormatMem(u.MemBytes), Status: columns.StatusNeutral}
			if p.memCol < len(keys) {
				keys[p.memCol] = columns.NumKey(float64(u.MemBytes))
			}
		}
		rows[i].Cells, rows[i].SortKeys = cells, keys
	}
}

// filterRows applies the live filter, which is a set of whitespace-separated
// terms combined with AND: a row is kept only when it satisfies every term.
// Each term is "[!][col:][~]value": "!" inverts (the term must NOT match), "col:"
// scopes the term to a column (ns/namespace and name always, or any column title
// case-insensitively; an unknown col: is treated as literal text), and "~" makes
// the value a case-insensitive regex instead of a substring. A substring value
// may list alternatives with "|" ("ns:prod|staging"), which the term ORs — the
// AND is between terms, so alternation is the way to match several values of one
// column. Empty and in-progress-invalid-regex terms are ignored so typing stays
// forgiving. colTitles are the current column headers, used to resolve "col:".
func filterRows(rows []columns.Row, filter string, colTitles []string) []columns.Row {
	terms := parseFilter(filter, colTitles)
	if len(terms) == 0 {
		return rows
	}
	out := make([]columns.Row, 0, len(rows))
	for _, r := range rows {
		if matchesAll(r, terms) {
			out = append(out, r)
		}
	}
	return out
}

// colTitlesOf extracts the column headers from a column set, for "col:" filter
// scoping on pages whose columns come from a server Table rather than a projector.
func colTitlesOf(cols []columns.Column) []string {
	titles := make([]string, len(cols))
	for i, c := range cols {
		titles[i] = c.Title
	}
	return titles
}

// filterScope selects what part of a row a term matches against.
type filterScope int

const (
	scopeAny       filterScope = iota // name + every cell
	scopeName                         // the object name
	scopeNamespace                    // the object namespace
	scopeCell                         // a specific column (cellIdx)
)

// filterTerm is one AND-combined clause of a filter.
type filterTerm struct {
	invert  bool
	scope   filterScope
	cellIdx int            // valid when scope == scopeCell
	re      *regexp.Regexp // regex when non-nil; otherwise substring alternatives
	needles []string       // lowercased substrings, OR-ed, when re == nil
}

// parseFilter splits a filter into AND-combined terms, resolving "col:" scopes
// against colTitles. Order within a term is [!][col:][~]value, where a non-regex
// value may be "a|b|c". Note "~" is only honored at the start of the value, so
// "a|~b" is two literal alternatives, the second being the text "~b".
func parseFilter(filter string, colTitles []string) []filterTerm {
	var terms []filterTerm
	for _, tok := range strings.Fields(filter) {
		invert := strings.HasPrefix(tok, "!")
		if invert {
			tok = tok[1:]
		}
		if tok == "" {
			continue
		}
		scope, cellIdx := scopeAny, -1
		value := tok
		if col, val, ok := strings.Cut(tok, ":"); ok {
			if s, idx, matched := resolveScope(col, colTitles); matched {
				scope, cellIdx, value = s, idx, val
			}
		}
		if value == "" {
			continue
		}
		term := filterTerm{invert: invert, scope: scope, cellIdx: cellIdx}
		if strings.HasPrefix(value, "~") {
			re, err := regexp.Compile("(?i)" + value[1:])
			if err != nil {
				continue // forgiving: skip a half-typed regex rather than match nothing
			}
			term.re = re
		} else {
			term.needles = splitAlternatives(value, scope, cellIdx, colTitles)
			if len(term.needles) == 0 {
				continue // every alternative was empty, e.g. a lone "|"
			}
		}
		terms = append(terms, term)
	}
	return terms
}

// resolveScope maps a "col:" prefix to a scope. ns/namespace and name are always
// available; any other name must match a column title (case-insensitive). A
// non-match reports false so the caller keeps the token as literal text.
func resolveScope(col string, colTitles []string) (filterScope, int, bool) {
	switch strings.ToLower(col) {
	case "ns", "namespace":
		return scopeNamespace, -1, true
	case "name":
		return scopeName, -1, true
	}
	for i, t := range colTitles {
		if strings.EqualFold(t, col) {
			return scopeCell, i, true
		}
	}
	return scopeAny, -1, false
}

// matchesAll reports whether a row satisfies every term (AND).
func matchesAll(r columns.Row, terms []filterTerm) bool {
	for _, term := range terms {
		if term.found(r) == term.invert {
			return false
		}
	}
	return true
}

// found reports whether the term's regex, or any of its substring alternatives,
// appears in its scope, before inversion is applied.
func (term filterTerm) found(r columns.Row) bool {
	switch term.scope {
	case scopeName:
		return term.hit(r.Name)
	case scopeNamespace:
		return term.hit(r.Namespace)
	case scopeCell:
		if term.cellIdx >= 0 && term.cellIdx < len(r.Cells) {
			return term.hit(r.Cells[term.cellIdx].Text)
		}
		return false
	default: // scopeAny: namespace + name + every cell
		if term.hit(r.Namespace) || term.hit(r.Name) {
			return true
		}
		for _, c := range r.Cells {
			if term.hit(c.Text) {
				return true
			}
		}
		return false
	}
}

// unsatisfiableHint explains an empty filter result that no amount of retyping
// will fix. Two scoped terms on the same column are AND-ed against one string, so
// "ns:demo ns:kube-system" asks for a namespace containing both names — the query
// is empty by construction, not because nothing matched.
//
// It reads the raw filter rather than parsed terms so the suggestion keeps the
// user's original casing. Callers must gate it on an actually-empty result:
// same-column terms are legitimate when the values overlap in one value
// ("ns:kube ns:system" does match kube-system), and there the hint would be wrong.
func unsatisfiableHint(filter string, colTitles []string) string {
	type group struct {
		col    string
		values []string
	}
	var groups []group
	index := map[string]int{}

	for _, tok := range strings.Fields(filter) {
		// Negated terms AND on purpose: "!ns:a !ns:b" means neither, and joining
		// them would turn it into "not both".
		if strings.HasPrefix(tok, "!") {
			continue
		}
		col, val, ok := strings.Cut(tok, ":")
		if !ok {
			continue // unscoped: each term may match a different cell, so AND is meaningful
		}
		scope, cellIdx, matched := resolveScope(col, colTitles)
		if !matched {
			continue // an unknown "col:" is literal text, not a scope
		}
		if val == "" || strings.HasPrefix(val, "~") {
			continue // a regex is not a plain value we can join with "|"
		}
		key := fmt.Sprintf("%d/%d", scope, cellIdx)
		if i, seen := index[key]; seen {
			groups[i].values = append(groups[i].values, val)
			continue
		}
		index[key] = len(groups)
		groups = append(groups, group{col: col, values: []string{val}})
	}

	for _, g := range groups {
		if len(g.values) >= 2 {
			return fmt.Sprintf("%s: has %d AND-ed terms — try %s:%s",
				g.col, len(g.values), g.col, strings.Join(g.values, "|"))
		}
	}
	return ""
}

// splitAlternatives splits a term's value on "|" into lowercased substring
// alternatives, dropping empty ones. Dropping them is load-bearing, not tidiness:
// strings.Contains(s, "") is true, so a trailing "|" — which exists for a keystroke
// every time someone types "prod|staging" — would otherwise make the term match
// every row and the table would visibly reset under the user.
//
// A repeated "col:" inside an alternative is stripped when it names the column the
// term is already scoped to. The scope belongs to the whole term, so "ns:a|b" is
// canonical — but "ns:a|ns:b" is what people reach for, and taken literally it asks
// for a namespace containing the text "ns:b", which none can. Accepting it costs
// nothing and matches this parser's existing forgiveness elsewhere.
func splitAlternatives(value string, scope filterScope, cellIdx int, colTitles []string) []string {
	if !strings.Contains(value, "|") {
		return []string{strings.ToLower(value)}
	}
	parts := strings.Split(value, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = stripRepeatedScope(p, scope, cellIdx, colTitles); p != "" {
			out = append(out, strings.ToLower(p))
		}
	}
	return out
}

// stripRepeatedScope removes a redundant "col:" prefix from one alternative when
// col names the same column the term is already scoped to. A DIFFERENT column is
// left alone: a term carries exactly one scope, so "ns:a|name:b" cannot mean two
// scopes, and the text stays literal — consistent with how an unknown "col:" is
// treated. Values that merely contain a colon ("nginx:1.25") are unaffected,
// because their prefix does not resolve to this term's column.
func stripRepeatedScope(alt string, scope filterScope, cellIdx int, colTitles []string) string {
	if scope == scopeAny {
		return alt
	}
	col, rest, ok := strings.Cut(alt, ":")
	if !ok {
		return alt
	}
	if s, idx, matched := resolveScope(col, colTitles); matched && s == scope && idx == cellIdx {
		return rest
	}
	return alt
}

// hit matches the term's regex, or any one of its substring alternatives,
// against a single string.
func (term filterTerm) hit(s string) bool {
	if term.re != nil {
		return term.re.MatchString(s)
	}
	lower := strings.ToLower(s)
	for _, n := range term.needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

// statusCounts tallies rows by their health class, for the header count line.
func statusCounts(rows []columns.Row) (total, ok, warn, errc int) {
	total = len(rows)
	for _, r := range rows {
		switch r.Health {
		case columns.StatusOK:
			ok++
		case columns.StatusWarn:
			warn++
		case columns.StatusError:
			errc++
		}
	}
	return total, ok, warn, errc
}
