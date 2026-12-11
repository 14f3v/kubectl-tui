package columns

import (
	"time"

	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
)

func init() { Register(apiServicesProjector{}) }

// apiServicesProjector projects APIService objects into table rows. It is
// cluster-scoped, and the one built-in kind that lives in the kube-aggregator
// module rather than the core clientset (#46).
type apiServicesProjector struct{}

// Kind returns the resource kind key for APIService objects.
func (apiServicesProjector) Kind() string { return "apiservices" }

// Columns describes the column layout for APIService rows, the same four
// columns kubectl's own table shows.
func (apiServicesProjector) Columns() []Column {
	return []Column{
		{Title: "NAME", MinWidth: 24, Grow: 3, Align: AlignLeft},
		{Title: "SERVICE", MinWidth: 20, Grow: 2, Align: AlignLeft},
		{Title: "AVAILABLE", MinWidth: 10, Align: AlignLeft},
		{Title: "AGE", MinWidth: 5, Align: AlignRight},
	}
}

// Project converts an *APIService into a Row, returning ok=false for a
// wrong-typed object. SERVICE is the backing service's namespace/name, or
// "Local" for the apiserver's own built-in apiservices, which carry no
// service reference — what kubectl shows for the same objects.
func (apiServicesProjector) Project(obj any, now time.Time) (Row, bool) {
	o, ok := obj.(*apiregistrationv1.APIService)
	if !ok {
		return Row{}, false
	}

	svc := "Local"
	if s := o.Spec.Service; s != nil && s.Name != "" {
		svc = s.Namespace + "/" + s.Name
	}

	available, health := apiServiceAvailability(o)

	ageTxt, ageKey := age(o.CreationTimestamp.Time, now)
	cells := []Cell{
		{Text: o.Name, Role: RoleName},
		{Text: svc, Status: StatusMuted},
		{Text: available, Status: health, Role: RoleStatus},
		{Text: ageTxt, Status: StatusMuted},
	}
	sortKeys := []SortKey{
		StrKey(o.Name),
		StrKey(svc),
		StrKey(available),
		ageKey,
	}
	return Row{
		UID: string(o.UID), Namespace: "", Name: o.Name,
		Version: o.ResourceVersion, Health: health, Cells: cells, SortKeys: sortKeys,
	}, true
}

// apiServiceAvailability collapses the Available condition to the word kubectl
// shows and to the row's health bucket. Only True is healthy; False means the
// aggregated API is not being served, and a missing or Unknown condition reads
// as Unknown.
func apiServiceAvailability(o *apiregistrationv1.APIService) (string, StatusClass) {
	for _, c := range o.Status.Conditions {
		if c.Type != apiregistrationv1.Available {
			continue
		}
		switch c.Status {
		case apiregistrationv1.ConditionTrue:
			return "True", StatusOK
		case apiregistrationv1.ConditionFalse:
			return "False", StatusError
		default:
			return "Unknown", StatusWarn
		}
	}
	return "Unknown", StatusWarn
}
