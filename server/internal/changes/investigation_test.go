package changes

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"picus/internal/kube"
)

type fakeKubeChanges struct {
	items []kube.WorkloadChange
	err   error
}

func (f fakeKubeChanges) WorkloadChanges(context.Context, time.Time, time.Time) ([]kube.WorkloadChange, error) {
	return f.items, f.err
}

func TestInvestigationChangesSurfacesKubeWorkloads(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	m := New(nil, Options{})
	m.UseKube(fakeKubeChanges{items: []kube.WorkloadChange{
		{
			Cluster:      "prod",
			Namespace:    "shop",
			Kind:         kube.KindDeployment,
			Name:         "order-api",
			FromRevision: "2",
			Revision:     "3",
			FromImages:   []string{"order-api:v1.2"},
			ToImages:     []string{"order-api:v1.3"},
			ChangedAt:    now.Add(-10 * time.Minute),
			Status:       "degraded",
			Nodes:        []string{"worker-01"},
			Reason:       "rollout",
		},
		{
			Cluster:   "prod",
			Namespace: "shop",
			Kind:      kube.KindStatefulSet,
			Name:      "cache-redis",
			Revision:  "cache-redis-9a8b7c",
			ToImages:  []string{"redis:7.4"},
			ChangedAt: now.Add(-20 * time.Minute),
			Status:    "healthy",
			Nodes:     []string{"worker-02"},
			Reason:    "rollout",
		},
		{
			Cluster:   "prod",
			Namespace: "ops",
			Kind:      kube.KindDaemonSet,
			Name:      "unrelated",
			Revision:  "2",
			ToImages:  []string{"fluentd:v2"},
			ChangedAt: now.Add(-5 * time.Minute),
			Status:    "healthy",
			Nodes:     []string{"worker-99"},
		},
	}})

	// Resolved topology scope matching component "order-api" and host "worker-02".
	got, err := m.InvestigationChanges(context.Background(), nil, []string{"worker-02"}, []string{"order-api"}, true, now.Add(-time.Hour), now, 15)
	if err != nil {
		t.Fatalf("InvestigationChanges: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d changes, want 2: %+v", len(got), got)
	}
	var first, second map[string]any
	if err := json.Unmarshal(got[0].Item, &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got[1].Item, &second); err != nil {
		t.Fatal(err)
	}
	if !got[0].Matched || first["source"] != "kubernetes" || first["workload"] != "order-api" ||
		first["from_version"] != "order-api:v1.2" || first["to_version"] != "order-api:v1.3" || first["revision"] != "3" {
		t.Fatalf("first item = matched=%v %+v", got[0].Matched, first)
	}
	if !got[1].Matched || second["workload"] != "cache-redis" || second["kind"] != "StatefulSet" {
		t.Fatalf("second item = matched=%v %+v", got[1].Matched, second)
	}

	// Unresolved topology scope marks candidates as uncertain (Matched == false).
	uncertain, err := m.InvestigationChanges(context.Background(), nil, nil, []string{"order-api"}, false, now.Add(-time.Hour), now, 15)
	if err != nil {
		t.Fatalf("InvestigationChanges unresolved: %v", err)
	}
	if len(uncertain) != 1 || uncertain[0].Matched {
		t.Fatalf("unresolved result = %+v, want 1 unmatched item", uncertain)
	}
}
