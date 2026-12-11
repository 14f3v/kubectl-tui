package k8s

import "k8s.io/apimachinery/pkg/runtime/schema"

// ResourceInfo describes how to address a kind through the dynamic client and
// the RBAC (SelfSubjectAccessReview) API: its GVR, whether it is namespaced, and
// the singular resource name used in access reviews.
type ResourceInfo struct {
	GVR        schema.GroupVersionResource
	Namespaced bool
	Kind       string // singular Kind, e.g. "Pod"
	// ReadOnly marks kinds whose spec the generic edit paths must not touch:
	// they are browsed, described and deleted, but curated elsewhere
	// (APIService is kube-aggregator's; #46 keeps editing it a non-goal).
	ReadOnly bool
}

// resources is the single registry mapping our kind keys to their GVR + scope.
// Delete, access-review preflight, and any generic dynamic access read from here,
// so adding a kind updates one table.
var resources = map[string]ResourceInfo{
	"pods":        {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, Namespaced: true, Kind: "Pod"},
	"services":    {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, Namespaced: true, Kind: "Service"},
	"events":      {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}, Namespaced: true, Kind: "Event"},
	"deployments": {GVR: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, Namespaced: true, Kind: "Deployment"},
	"nodes":       {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}, Namespaced: false, Kind: "Node"},
	"namespaces":  {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, Namespaced: false, Kind: "Namespace"},

	// Workloads (#3).
	"statefulsets": {GVR: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, Namespaced: true, Kind: "StatefulSet"},
	"daemonsets":   {GVR: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, Namespaced: true, Kind: "DaemonSet"},
	"replicasets":  {GVR: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, Namespaced: true, Kind: "ReplicaSet"},
	"jobs":         {GVR: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, Namespaced: true, Kind: "Job"},
	"cronjobs":     {GVR: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, Namespaced: true, Kind: "CronJob"},

	// Config & storage (#4) and secrets (#2).
	"configmaps":             {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, Namespaced: true, Kind: "ConfigMap"},
	"secrets":                {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, Namespaced: true, Kind: "Secret"},
	"persistentvolumeclaims": {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, Namespaced: true, Kind: "PersistentVolumeClaim"},
	"persistentvolumes":      {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, Namespaced: false, Kind: "PersistentVolume"},
	"storageclasses":         {GVR: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, Namespaced: false, Kind: "StorageClass"},

	// Networking (#5).
	"ingresses":       {GVR: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, Namespaced: true, Kind: "Ingress"},
	"networkpolicies": {GVR: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, Namespaced: true, Kind: "NetworkPolicy"},
	"endpointslices":  {GVR: schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}, Namespaced: true, Kind: "EndpointSlice"},

	// RBAC (#6).
	"serviceaccounts":     {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, Namespaced: true, Kind: "ServiceAccount"},
	"roles":               {GVR: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, Namespaced: true, Kind: "Role"},
	"rolebindings":        {GVR: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, Namespaced: true, Kind: "RoleBinding"},
	"clusterroles":        {GVR: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, Namespaced: false, Kind: "ClusterRole"},
	"clusterrolebindings": {GVR: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, Namespaced: false, Kind: "ClusterRoleBinding"},

	// Autoscaling & policy (#7).
	"horizontalpodautoscalers": {GVR: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, Namespaced: true, Kind: "HorizontalPodAutoscaler"},
	"poddisruptionbudgets":     {GVR: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, Namespaced: true, Kind: "PodDisruptionBudget"},
	"resourcequotas":           {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}, Namespaced: true, Kind: "ResourceQuota"},
	"limitranges":              {GVR: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "limitranges"}, Namespaced: true, Kind: "LimitRange"},

	"certificatesigningrequests": {GVR: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "certificatesigningrequests"}, Namespaced: false, Kind: "CertificateSigningRequest"},

	"priorityclasses": {GVR: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"}, Namespaced: false, Kind: "PriorityClass"},
	"runtimeclasses":  {GVR: schema.GroupVersionResource{Group: "node.k8s.io", Version: "v1", Resource: "runtimeclasses"}, Namespaced: false, Kind: "RuntimeClass"},
	"ingressclasses":  {GVR: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingressclasses"}, Namespaced: false, Kind: "IngressClass"},
	"leases":          {GVR: schema.GroupVersionResource{Group: "coordination.k8s.io", Version: "v1", Resource: "leases"}, Namespaced: true, Kind: "Lease"},

	// Remaining built-in kinds (#27): admission, flow-control, storage internals.
	"validatingwebhookconfigurations":   {GVR: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingwebhookconfigurations"}, Namespaced: false, Kind: "ValidatingWebhookConfiguration"},
	"mutatingwebhookconfigurations":     {GVR: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations"}, Namespaced: false, Kind: "MutatingWebhookConfiguration"},
	"validatingadmissionpolicies":       {GVR: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, Namespaced: false, Kind: "ValidatingAdmissionPolicy"},
	"validatingadmissionpolicybindings": {GVR: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}, Namespaced: false, Kind: "ValidatingAdmissionPolicyBinding"},
	"mutatingadmissionpolicies":         {GVR: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicies"}, Namespaced: false, Kind: "MutatingAdmissionPolicy"},
	"mutatingadmissionpolicybindings":   {GVR: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicybindings"}, Namespaced: false, Kind: "MutatingAdmissionPolicyBinding"},
	"flowschemas":                       {GVR: schema.GroupVersionResource{Group: "flowcontrol.apiserver.k8s.io", Version: "v1", Resource: "flowschemas"}, Namespaced: false, Kind: "FlowSchema"},
	"prioritylevelconfigurations":       {GVR: schema.GroupVersionResource{Group: "flowcontrol.apiserver.k8s.io", Version: "v1", Resource: "prioritylevelconfigurations"}, Namespaced: false, Kind: "PriorityLevelConfiguration"},
	"csidrivers":                        {GVR: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csidrivers"}, Namespaced: false, Kind: "CSIDriver"},
	"csinodes":                          {GVR: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csinodes"}, Namespaced: false, Kind: "CSINode"},
	"volumeattachments":                 {GVR: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattachments"}, Namespaced: false, Kind: "VolumeAttachment"},
	"csistoragecapacities":              {GVR: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csistoragecapacities"}, Namespaced: true, Kind: "CSIStorageCapacity"},

	// APIService (#46) — kube-aggregator; cluster-scoped, and its spec is the
	// aggregator's to curate, so the generic edit paths stay off it.
	"apiservices": {GVR: schema.GroupVersionResource{Group: "apiregistration.k8s.io", Version: "v1", Resource: "apiservices"}, Namespaced: false, Kind: "APIService", ReadOnly: true},
}

// ResourceFor returns the ResourceInfo for a kind key, or ok=false if unknown.
func ResourceFor(kind string) (ResourceInfo, bool) {
	r, ok := resources[kind]
	return r, ok
}
