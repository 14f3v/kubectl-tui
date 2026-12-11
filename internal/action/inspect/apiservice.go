package inspect

// apiservice.go renders describe text for an APIService and stamps the
// kube-aggregator types with their apiVersion/kind for yaml. kubectl has no
// typed describer for apiregistration.k8s.io — its CLI falls back to a generic
// unstructured dump — so this is kubetui's own, in the same shape as kubectl's
// describe pages: the object's identity, the backing service (or Local for the
// apiserver's own built-ins), and the Available condition with its reason.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"k8s.io/kubectl/pkg/describe"

	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	aggregator "k8s.io/kube-aggregator/pkg/client/clientset_generated/clientset"
)

// aggregatorScheme knows the kube-aggregator types, which client-go's scheme
// does not: yaml for an apiservices row stamps its apiVersion/kind from here.
var aggregatorScheme = runtime.NewScheme()

func init() {
	_ = apiregistrationv1.AddToScheme(aggregatorScheme)
}

// apiServiceDescriber builds the APIService describer over a kube-aggregator
// clientset from the same rest.Config every other client in the session uses.
func apiServiceDescriber(cfg *rest.Config) (describe.ResourceDescriber, error) {
	agg, err := aggregator.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return apiServiceDescribe{agg}, nil
}

type apiServiceDescribe struct{ cs aggregator.Interface }

// Describe prints the page d shows for an APIService. namespace is always
// empty (the kind is cluster-scoped), and the aggregator reports no events, so
// settings is accepted for signature parity and unused.
func (d apiServiceDescribe) Describe(namespace, name string, settings describe.DescriberSettings) (string, error) {
	o, err := d.cs.ApiregistrationV1().APIServices().Get(context.TODO(), name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}

	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 8, 2, ' ', 0)
	fmt.Fprintf(w, "Name:\t%s\n", o.Name)
	fmt.Fprintf(w, "Labels:\t%s\n", formatMap(o.Labels))
	fmt.Fprintf(w, "Annotations:\t%s\n", formatMap(o.Annotations))
	fmt.Fprintf(w, "Group:\t%s\n", o.Spec.Group)
	fmt.Fprintf(w, "Version:\t%s\n", o.Spec.Version)
	fmt.Fprintf(w, "Service:\t%s\n", apiServiceBacking(o))
	fmt.Fprintf(w, "Priority:\t%d\n", o.Spec.VersionPriority)
	fmt.Fprintf(w, "Insecure Skip TLS Verify:\t%t\n", o.Spec.InsecureSkipTLSVerify)
	if len(o.Spec.CABundle) > 0 {
		fmt.Fprintf(w, "CA Bundle:\t%d bytes\n", len(o.Spec.CABundle))
	}
	fmt.Fprintf(w, "Available:\t%s\n", apiServiceAvailable(o))
	w.Flush()
	return b.String(), nil
}

// apiServiceBacking is the SERVICE line: the backing service's namespace/name,
// or Local for an apiservice the apiserver serves itself, matching the column.
func apiServiceBacking(o *apiregistrationv1.APIService) string {
	if s := o.Spec.Service; s != nil && s.Name != "" {
		return s.Namespace + "/" + s.Name
	}
	return "Local"
}

// apiServiceAvailable renders the Available condition, with its reason and
// message when the aggregator reported one.
func apiServiceAvailable(o *apiregistrationv1.APIService) string {
	for _, c := range o.Status.Conditions {
		if c.Type != apiregistrationv1.Available {
			continue
		}
		out := string(c.Status)
		if c.Reason != "" || c.Message != "" {
			out += " ("
			if c.Reason != "" {
				out += c.Reason
			}
			if c.Message != "" {
				if c.Reason != "" {
					out += ": "
				}
				out += c.Message
			}
			out += ")"
		}
		return out
	}
	return "Unknown (no condition reported)"
}

// formatMap renders a labels/annotations map the way kubectl's describe pages
// do: <none> when empty, otherwise sorted key=value pairs joined by comma.
func formatMap(m map[string]string) string {
	if len(m) == 0 {
		return "<none>"
	}
	pairs := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		pairs = append(pairs, k+"="+m[k])
	}
	return strings.Join(pairs, ",")
}
