// Package k8s owns everything that touches a cluster: kubeconfig loading,
// context enumeration and switching, the typed/dynamic/discovery/metrics clients,
// and the engine factory registration that wires each resource kind to a
// list/watch. A Session is per-context and disposable: cancelling its context
// tears down every informer, log stream, and port-forward at once.
package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	certv1 "k8s.io/api/certificates/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	flowcontrolv1 "k8s.io/api/flowcontrol/v1"
	networkingv1 "k8s.io/api/networking/v1"
	nodev1 "k8s.io/api/node/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	aggregator "k8s.io/kube-aggregator/pkg/client/clientset_generated/clientset"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	// Blank import registers the legacy auth providers (gcp/azure/oidc). Exec
	// credential plugins (Teleport tsh, aws eks get-token, gke-gcloud-auth-plugin)
	// work through rest.Config's exec provider without any import.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"github.com/14f3v/kubectl-tui/internal/action/portfwd"
	"github.com/14f3v/kubectl-tui/internal/engine"
	"github.com/14f3v/kubectl-tui/internal/engine/columns"
)

// Identity is the human-facing description of the active context, shown in the
// header. K8sVersion is filled best-effort and may be empty.
type Identity struct {
	Context    string
	Cluster    string
	User       string
	Server     string
	Namespace  string
	K8sVersion string
}

// Session bundles the clients and engine for one kubeconfig context.
type Session struct {
	RestCfg  *rest.Config
	CS       kubernetes.Interface
	Dyn      dynamic.Interface
	Disco    discovery.DiscoveryInterface
	Metrics  metricsclient.Interface // nil if the metrics client cannot be built
	Agg      aggregator.Interface    // kube-aggregator clientset (apiservices), which the core clientset does not serve
	Engine   *engine.Engine
	Forwards *portfwd.Manager
	Identity Identity
	Ref      ClusterRef // what this Session connects to; a reconnect rebuilds it

	contexts []string // available kubeconfig context names, sorted

	ctx    context.Context
	cancel context.CancelFunc
}

// Contexts returns the available kubeconfig context names (sorted) and the
// currently active one, for the :ctx picker.
func (s *Session) Contexts() (names []string, current string) {
	return s.contexts, s.Identity.Context
}

// NewSession loads the kubeconfig ref names and builds the clients, then
// registers the engine factories. It does not start any informer; pages start
// kinds lazily.
//
// An in-cluster ref uses the pod's service account. Any other ref uses client-go's
// default loading rules: ref.Path, when set, is the only file read (no
// $KUBECONFIG merging); otherwise the KUBECONFIG environment variable (a list of
// files, merged; ':'-separated on unix, ';' on Windows), else ~/.kube/config.
// ref.Context overrides the current-context, so the Session connects to the
// context the ref names whatever the file says.
// opts.ReadOnly wraps every client's transport so mutating requests are refused
// before they leave the process; see readonly.go for why the boundary lives
// there rather than in the pages.
func NewSession(parent context.Context, ref ClusterRef, opts Options) (*Session, error) {
	var (
		restCfg *rest.Config
		err     error
		idCfg   clientcmd.ClientConfig // describes the context; nil in-cluster
	)
	if ref.Source == SourceInCluster {
		restCfg, err = rest.InClusterConfig()
		if err != nil {
			return nil, fmt.Errorf("load in-cluster config: %w", err)
		}
	} else {
		loadingRules := loadingRules(ref.Path)
		overrides := &clientcmd.ConfigOverrides{CurrentContext: ref.Context}
		cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides)
		restCfg, err = cc.ClientConfig()
		if err != nil {
			return nil, fmt.Errorf("load kubeconfig: %w", err)
		}
		// DeferredLoadingClientConfig cannot report the override-merged config, so
		// identity and the context list come from a direct config over the same
		// rules and overrides.
		idCfg = cc
		if raw, err := loadingRules.Load(); err == nil {
			idCfg = clientcmd.NewNonInteractiveClientConfig(*raw, overrides.CurrentContext, overrides, loadingRules)
		}
	}
	// A pasted kubeconfig may run only the login commands the user approved when
	// saving it; anything else (or nothing approved) is refused.
	if ref.Source == SourcePasted && restCfg.ExecProvider != nil {
		pol := clientcmdapi.PluginPolicy{PolicyType: clientcmdapi.PluginPolicyDenyAll}
		if len(opts.ApprovedExec) > 0 {
			pol.PolicyType = clientcmdapi.PluginPolicyAllowlist
			for _, c := range opts.ApprovedExec {
				pol.Allowlist = append(pol.Allowlist, clientcmdapi.AllowlistEntry{Command: c})
			}
		}
		restCfg.ExecProvider.PluginPolicy = pol
	}
	// Bound client-side timeouts keep the UI responsive; watches set their own.
	restCfg.QPS = 50
	restCfg.Burst = 100

	// Install the read-only guard before any client is built, so every one of them
	// inherits it — including the SPDY and WebSocket transports used by exec,
	// attach and port-forward.
	if opts.ReadOnly {
		restCfg.Wrap(func(rt http.RoundTripper) http.RoundTripper {
			return readOnlyRoundTripper{base: rt}
		})
	}

	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("build clientset: %w", err)
	}
	agg, err := aggregator.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("build aggregator clientset: %w", err)
	}
	dyn, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("build dynamic client: %w", err)
	}
	var metrics metricsclient.Interface
	if mc, err := metricsclient.NewForConfig(restCfg); err == nil {
		metrics = mc
	}

	ctx, cancel := context.WithCancel(parent)
	s := &Session{
		RestCfg: restCfg,
		CS:      cs,
		Agg:     agg,
		Dyn:     dyn,
		Disco:   cs.Discovery(),
		Metrics: metrics,
		Engine:  engine.NewEngine(ctx, opts.Sink),
		Ref:     ref,
		ctx:     ctx,
		cancel:  cancel,
	}
	s.Forwards = portfwd.NewManager(restCfg, cs, opts.Sink)
	if idCfg != nil {
		s.Identity = deriveIdentity(idCfg, restCfg)
		s.contexts = contextNames(idCfg)
	} else {
		s.Identity = Identity{Server: restCfg.Host} // in-cluster: only the server is known
	}
	s.registerFactories()
	return s, nil
}

// contextNames returns the sorted kubeconfig context names, or nil if the raw
// config cannot be read.
func contextNames(cc clientcmd.ClientConfig) []string {
	raw, err := cc.RawConfig()
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(raw.Contexts))
	for name := range raw.Contexts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Context returns the Session's context; it is cancelled on Dispose.
//
// A Session built by NewSession always has one. A zero-value Session does not,
// and returning nil there is a landmine: callers pass this straight into
// context.WithTimeout, which panics on a nil parent. Background is the honest
// answer for a Session that was never given a lifetime — and it is what makes a
// Session assembled from fake clients usable in tests, which is otherwise
// impossible without exporting a test-only constructor.
func (s *Session) Context() context.Context {
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// Dispose cancels the context and stops every engine store and port-forward.
// After Dispose the Session must not be reused.
func (s *Session) Dispose() {
	if s.Forwards != nil {
		s.Forwards.StopAll()
	}
	if s.Engine != nil {
		s.Engine.StopAll()
	}
	if s.cancel != nil {
		s.cancel()
	}
}

// RefreshServerVersion queries /version for the cluster's Kubernetes version and
// updates Identity. It is bounded by an 8s timeout so an unreachable cluster
// cannot stall startup indefinitely (client-go's ServerVersion() takes no
// context), and cancelling ctx stops it sooner. Best-effort; safe to ignore the
// error. Must be called before the Session is handed to the UI so the Identity
// write is not raced by rendering.
func (s *Session) RefreshServerVersion(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	body, err := s.Disco.RESTClient().Get().AbsPath("/version").Do(ctx).Raw()
	if err != nil {
		return err
	}
	var info struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return err
	}
	s.Identity.K8sVersion = info.GitVersion
	return nil
}

// registerFactories wires each supported kind to a list/watch-backed ViewStore.
// Core kinds are warm (kept running after their view is left); events is
// screen-scoped (highest churn). Cluster-scoped kinds ignore the namespace.
func (s *Session) registerFactories() {
	core := s.CS.CoreV1().RESTClient()
	apps := s.CS.AppsV1().RESTClient()
	batch := s.CS.BatchV1().RESTClient()
	net := s.CS.NetworkingV1().RESTClient()
	disc := s.CS.DiscoveryV1().RESTClient()
	rbac := s.CS.RbacV1().RESTClient()
	storage := s.CS.StorageV1().RESTClient()
	autoscaling := s.CS.AutoscalingV2().RESTClient()
	policy := s.CS.PolicyV1().RESTClient()
	certificates := s.CS.CertificatesV1().RESTClient()
	scheduling := s.CS.SchedulingV1().RESTClient()
	node := s.CS.NodeV1().RESTClient()
	coordination := s.CS.CoordinationV1().RESTClient()
	admission := s.CS.AdmissionregistrationV1().RESTClient()
	flow := s.CS.FlowcontrolV1().RESTClient()
	apireg := s.Agg.ApiregistrationV1().RESTClient()

	reg := func(kind, resource string, warm bool, getter cache.Getter, example runtime.Object, clusterScoped bool) {
		s.Engine.Register(kind, warm, func(sink engine.Sink, ns string) *engine.ViewStore {
			scope := ns
			if clusterScoped {
				scope = ""
			}
			lw := cache.NewListWatchFromClient(getter, resource, nsOrAll(scope), fields.Everything())
			return engine.NewViewStore(kind, lw, example, columns.For(kind), sink)
		})
	}

	reg("pods", "pods", true, core, &corev1.Pod{}, false)
	reg("deployments", "deployments", true, apps, &appsv1.Deployment{}, false)
	reg("services", "services", true, core, &corev1.Service{}, false)
	reg("nodes", "nodes", true, core, &corev1.Node{}, true)
	reg("namespaces", "namespaces", true, core, &corev1.Namespace{}, true)
	reg("events", "events", false, core, &corev1.Event{}, false)

	// Workloads (#3).
	reg("statefulsets", "statefulsets", true, apps, &appsv1.StatefulSet{}, false)
	reg("daemonsets", "daemonsets", true, apps, &appsv1.DaemonSet{}, false)
	reg("replicasets", "replicasets", false, apps, &appsv1.ReplicaSet{}, false)
	reg("jobs", "jobs", true, batch, &batchv1.Job{}, false)
	reg("cronjobs", "cronjobs", true, batch, &batchv1.CronJob{}, false)

	// Config & storage (#4) and secrets (#2).
	reg("configmaps", "configmaps", true, core, &corev1.ConfigMap{}, false)
	reg("secrets", "secrets", true, core, &corev1.Secret{}, false)
	reg("persistentvolumeclaims", "persistentvolumeclaims", true, core, &corev1.PersistentVolumeClaim{}, false)
	reg("persistentvolumes", "persistentvolumes", true, core, &corev1.PersistentVolume{}, true)
	reg("storageclasses", "storageclasses", true, storage, &storagev1.StorageClass{}, true)

	// Networking (#5).
	reg("ingresses", "ingresses", true, net, &networkingv1.Ingress{}, false)
	reg("networkpolicies", "networkpolicies", true, net, &networkingv1.NetworkPolicy{}, false)
	reg("endpointslices", "endpointslices", true, disc, &discoveryv1.EndpointSlice{}, false)

	// RBAC (#6).
	reg("serviceaccounts", "serviceaccounts", true, core, &corev1.ServiceAccount{}, false)
	reg("roles", "roles", true, rbac, &rbacv1.Role{}, false)
	reg("rolebindings", "rolebindings", true, rbac, &rbacv1.RoleBinding{}, false)
	reg("clusterroles", "clusterroles", true, rbac, &rbacv1.ClusterRole{}, true)
	reg("clusterrolebindings", "clusterrolebindings", true, rbac, &rbacv1.ClusterRoleBinding{}, true)

	// Autoscaling & policy (#7).
	reg("horizontalpodautoscalers", "horizontalpodautoscalers", true, autoscaling, &autoscalingv2.HorizontalPodAutoscaler{}, false)
	reg("poddisruptionbudgets", "poddisruptionbudgets", true, policy, &policyv1.PodDisruptionBudget{}, false)
	reg("resourcequotas", "resourcequotas", true, core, &corev1.ResourceQuota{}, false)
	reg("limitranges", "limitranges", true, core, &corev1.LimitRange{}, false)

	// Certificate signing requests (#25) — cluster-scoped.
	reg("certificatesigningrequests", "certificatesigningrequests", true, certificates, &certv1.CertificateSigningRequest{}, true)

	// Scheduling / runtime / networking / coordination kinds (#26).
	reg("priorityclasses", "priorityclasses", true, scheduling, &schedulingv1.PriorityClass{}, true)
	reg("runtimeclasses", "runtimeclasses", true, node, &nodev1.RuntimeClass{}, true)
	reg("ingressclasses", "ingressclasses", true, net, &networkingv1.IngressClass{}, true)
	reg("leases", "leases", true, coordination, &coordinationv1.Lease{}, false)

	// Remaining built-in kinds (#27) — admission, flow-control, storage internals.
	// All cluster-scoped except csistoragecapacities. Some (e.g. mutatingadmission*)
	// are only served by newer clusters; the informer surfaces a clean error banner
	// where a kind is not served rather than failing at startup.
	reg("validatingwebhookconfigurations", "validatingwebhookconfigurations", false, admission, &admissionregistrationv1.ValidatingWebhookConfiguration{}, true)
	reg("mutatingwebhookconfigurations", "mutatingwebhookconfigurations", false, admission, &admissionregistrationv1.MutatingWebhookConfiguration{}, true)
	reg("validatingadmissionpolicies", "validatingadmissionpolicies", false, admission, &admissionregistrationv1.ValidatingAdmissionPolicy{}, true)
	reg("validatingadmissionpolicybindings", "validatingadmissionpolicybindings", false, admission, &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}, true)
	reg("mutatingadmissionpolicies", "mutatingadmissionpolicies", false, admission, &admissionregistrationv1.MutatingAdmissionPolicy{}, true)
	reg("mutatingadmissionpolicybindings", "mutatingadmissionpolicybindings", false, admission, &admissionregistrationv1.MutatingAdmissionPolicyBinding{}, true)
	reg("flowschemas", "flowschemas", false, flow, &flowcontrolv1.FlowSchema{}, true)
	reg("prioritylevelconfigurations", "prioritylevelconfigurations", false, flow, &flowcontrolv1.PriorityLevelConfiguration{}, true)
	reg("csidrivers", "csidrivers", false, storage, &storagev1.CSIDriver{}, true)
	reg("csinodes", "csinodes", false, storage, &storagev1.CSINode{}, true)
	reg("volumeattachments", "volumeattachments", false, storage, &storagev1.VolumeAttachment{}, true)
	reg("csistoragecapacities", "csistoragecapacities", false, storage, &storagev1.CSIStorageCapacity{}, false)

	// APIService (#46) — cluster-scoped, served by the kube-aggregator.
	reg("apiservices", "apiservices", false, apireg, &apiregistrationv1.APIService{}, true)
}

// nsOrAll maps an empty namespace to the all-namespaces sentinel.
func nsOrAll(ns string) string {
	if ns == "" {
		return "" // metav1.NamespaceAll
	}
	return ns
}

// deriveIdentity extracts the header identity from the kubeconfig with the
// caller's overrides applied (MergedRawConfig), so a --context or :ctx choice is
// what the header describes, not the file's current-context, and the resolved
// rest.Config.
func deriveIdentity(cc clientcmd.ClientConfig, restCfg *rest.Config) Identity {
	id := Identity{Server: restCfg.Host}
	var raw clientcmdapi.Config
	var err error
	if oc, ok := cc.(clientcmd.OverridingClientConfig); ok {
		raw, err = oc.MergedRawConfig()
	} else {
		raw, err = cc.RawConfig()
	}
	if err != nil {
		return id
	}
	id.Context = raw.CurrentContext
	if ctx, ok := raw.Contexts[raw.CurrentContext]; ok && ctx != nil {
		id.Cluster = ctx.Cluster
		id.User = ctx.AuthInfo
		id.Namespace = ctx.Namespace
		if cl, ok := raw.Clusters[ctx.Cluster]; ok && cl != nil && cl.Server != "" {
			id.Server = cl.Server
		}
	}
	if id.Namespace == "" {
		id.Namespace = "" // empty means all-namespaces in our UI
	}
	return id
}
