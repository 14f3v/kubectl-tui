package columns

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
)

func makeAPIService(name string, mut func(*apiregistrationv1.APIService)) *apiregistrationv1.APIService {
	o := &apiregistrationv1.APIService{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			UID:               types.UID("uid-" + name),
			ResourceVersion:   "1",
			CreationTimestamp: metav1.NewTime(time.Now().Add(-2 * time.Hour)),
		},
	}
	if mut != nil {
		mut(o)
	}
	return o
}

func TestAPIServicesProject_Local(t *testing.T) {
	proj := For("apiservices")
	if proj == nil {
		t.Fatal("apiservices projector not registered")
	}
	// A built-in apiservice, e.g. v1.apps: no service reference, available.
	o := makeAPIService("v1.apps", func(o *apiregistrationv1.APIService) {
		o.Status.Conditions = []apiregistrationv1.APIServiceCondition{
			{Type: apiregistrationv1.Available, Status: apiregistrationv1.ConditionTrue, Reason: "Local"},
		}
	})

	row, ok := proj.Project(o, time.Now())
	if !ok {
		t.Fatal("projection failed")
	}
	if row.UID != "uid-v1.apps" || row.Name != "v1.apps" {
		t.Fatalf("identity mismatch: %+v", row)
	}
	// APIServices are cluster-scoped, so Namespace must stay empty.
	if row.Namespace != "" {
		t.Fatalf("Namespace = %q, want empty (cluster-scoped)", row.Namespace)
	}
	if got := cellByTitle(t, proj, row, "SERVICE"); got.Text != "Local" {
		t.Fatalf("SERVICE = %q, want Local", got.Text)
	}
	if got := cellByTitle(t, proj, row, "AVAILABLE"); got.Text != "True" || got.Status != StatusOK || got.Role != RoleStatus {
		t.Fatalf("AVAILABLE = %q/%v/%v, want True/OK/RoleStatus", got.Text, got.Status, got.Role)
	}
	if row.Health != StatusOK {
		t.Fatalf("Health = %v, want StatusOK", row.Health)
	}
	if got := cellByTitle(t, proj, row, "AGE"); got.Text != "2h" {
		t.Fatalf("AGE = %q, want 2h", got.Text)
	}
}

func TestAPIServicesProject_Aggregated(t *testing.T) {
	proj := For("apiservices")
	o := makeAPIService("v1.custom.example.com", func(o *apiregistrationv1.APIService) {
		o.Spec.Service = &apiregistrationv1.ServiceReference{Namespace: "prod", Name: "custom-api"}
		o.Status.Conditions = []apiregistrationv1.APIServiceCondition{
			{Type: apiregistrationv1.Available, Status: apiregistrationv1.ConditionFalse, Reason: "ServiceNotFound"},
		}
	})

	row, ok := proj.Project(o, time.Now())
	if !ok {
		t.Fatal("projection failed")
	}
	if got := cellByTitle(t, proj, row, "SERVICE"); got.Text != "prod/custom-api" {
		t.Fatalf("SERVICE = %q, want prod/custom-api", got.Text)
	}
	if got := cellByTitle(t, proj, row, "AVAILABLE"); got.Text != "False" || got.Status != StatusError {
		t.Fatalf("AVAILABLE = %q/%v, want False/Error", got.Text, got.Status)
	}
	if row.Health != StatusError {
		t.Fatalf("Health = %v, want StatusError", row.Health)
	}
}

func TestAPIServicesProject_NoCondition(t *testing.T) {
	proj := For("apiservices")
	// A freshly created apiservice the aggregator has not reported on yet.
	row, ok := proj.Project(makeAPIService("v1.new.example.com", nil), time.Now())
	if !ok {
		t.Fatal("projection failed")
	}
	if got := cellByTitle(t, proj, row, "AVAILABLE"); got.Text != "Unknown" || got.Status != StatusWarn {
		t.Fatalf("AVAILABLE = %q/%v, want Unknown/Warn", got.Text, got.Status)
	}
	if row.Health != StatusWarn {
		t.Fatalf("Health = %v, want StatusWarn", row.Health)
	}
}

func TestAPIServicesProject_WrongType(t *testing.T) {
	proj := For("apiservices")
	if _, ok := proj.Project(struct{}{}, time.Now()); ok {
		t.Fatal("projection of a wrong-typed object succeeded")
	}
}
