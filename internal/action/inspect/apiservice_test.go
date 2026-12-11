package inspect

import (
	"fmt"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/kubectl/pkg/describe"

	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	"k8s.io/kube-aggregator/pkg/client/clientset_generated/clientset/fake"
)

func makeAPIServiceFixture() *apiregistrationv1.APIService {
	return &apiregistrationv1.APIService{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "v1.custom.example.com",
			ResourceVersion: "1",
			Labels:          map[string]string{"app": "custom"},
		},
		Spec: apiregistrationv1.APIServiceSpec{
			Group:                "custom.example.com",
			Version:              "v1",
			Service:              &apiregistrationv1.ServiceReference{Namespace: "prod", Name: "custom-api"},
			VersionPriority:      100,
			GroupPriorityMinimum: 1000,
		},
		Status: apiregistrationv1.APIServiceStatus{
			Conditions: []apiregistrationv1.APIServiceCondition{
				{Type: apiregistrationv1.Available, Status: apiregistrationv1.ConditionTrue, Reason: "ServiceAvailable", Message: "all checks passed"},
			},
		},
	}
}

// Describe must render the fields an operator triages an aggregated API by:
// which group-version it serves, which service backs it, and whether the
// aggregator reports it Available, with the reason and message.
func TestAPIServiceDescriber(t *testing.T) {
	d := apiServiceDescribe{fake.NewSimpleClientset(makeAPIServiceFixture())}

	out, err := d.Describe("", "v1.custom.example.com", describe.DescriberSettings{ShowEvents: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"v1.custom.example.com",
		"app=custom",
		"custom.example.com",
		"prod/custom-api",
		"100",
		"True (ServiceAvailable: all checks passed)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("describe page lacks %q:\n%s", want, out)
		}
	}

	if _, err := d.Describe("", "missing", describe.DescriberSettings{}); err == nil {
		t.Error("describing a missing APIService did not fail")
	}
}

// A built-in apiservice has no service reference; the page must say Local
// rather than an empty line, and the CA bundle shows as its size only — the
// bundle itself is a wall of PEM.
func TestAPIServiceDescriber_Local(t *testing.T) {
	o := makeAPIServiceFixture()
	o.Name = "v1.apps"
	o.Spec = apiregistrationv1.APIServiceSpec{
		Group:                "",
		Version:              "v1",
		GroupPriorityMinimum: 18000,
		VersionPriority:      19,
		CABundle:             []byte("-----BEGIN CERTIFICATE-----"),
	}
	d := apiServiceDescribe{fake.NewSimpleClientset(o)}

	out, err := d.Describe("", "v1.apps", describe.DescriberSettings{ShowEvents: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Service:") || !strings.Contains(out, "Local") {
		t.Errorf("local APIService's SERVICE is not Local:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("%d bytes", len(o.Spec.CABundle))) {
		t.Errorf("CA Bundle size missing:\n%s", out)
	}
	if strings.Contains(out, "BEGIN CERTIFICATE") {
		t.Errorf("CA Bundle is printed whole:\n%s", out)
	}
}

// YAML must stamp kube-aggregator types with their apiVersion and kind, which
// client-go's scheme does not know: without the fallback the page opens on an
// object that says neither what it is nor what API it belongs to.
func TestAPIServiceYAMLStampsGVK(t *testing.T) {
	out, err := YAML(makeAPIServiceFixture())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"apiVersion: apiregistration.k8s.io/v1", "kind: APIService", "name: v1.custom.example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("yaml lacks %q:\n%s", want, out)
		}
	}
}
