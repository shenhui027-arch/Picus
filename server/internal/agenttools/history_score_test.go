package agenttools

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"picus/internal/incidents"
)

func TestRankHistoryIncludesCasesSavedAfterIncidentStarted(t *testing.T) {
	start := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	incident := incidents.Incident{ID: 9, Service: "checkout-api", StartedAt: start,
		Labels: map[string]string{"alertname": "ServiceErrorRateHigh", "service": "checkout-api"}}
	graph := incidents.HistoryTopology{
		Nodes: []incidents.HistoryNode{{ID: 1, Kind: "service", Name: "checkout-api", Start: true}},
	}
	docs := []HistoryDocument{
		{ID: 1, IncidentID: 5, Source: sourceConfirmed, ImportedAt: start.Add(100 * time.Millisecond),
			Body: "- 告警名：ServiceErrorRateHigh\n- 服务：checkout-api\n- 根因：下游连接耗尽"},
	}

	got, err := RankHistory([]incidents.Incident{incident}, graph, docs, false)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Cases []similarCase `json:"cases"`
	}
	if err := json.Unmarshal([]byte(got.Content), &result); err != nil {
		t.Fatal(err)
	}
	wantMatched := []string{"服务 checkout-api", "告警名 ServiceErrorRateHigh"}
	if len(result.Cases) != 1 || result.Cases[0].IncidentID != 5 || !slices.Equal(result.Cases[0].Matched, wantMatched) {
		t.Fatalf("similar: %s", got.Content)
	}
}

func TestRankHistoryUsesFaultGroupAndNearbyObjects(t *testing.T) {
	incident := incidents.Incident{ID: 1, Service: "proxy", Labels: map[string]string{"alertname": "ServiceHighErrorRate"}}
	group := incidents.Incident{ID: 2, Service: "node", Object: "host-1", ObjectKind: "host",
		Labels: map[string]string{"alertname": "DiskPressure", "job": "node"}}
	members := []incidents.Incident{incident, group}
	graph := incidents.HistoryTopology{
		Nodes: []incidents.HistoryNode{
			{ID: 1, Kind: "service", Name: "proxy", Start: true},
			{ID: 2, Kind: "service", Name: "caller"},
			{ID: 3, Kind: "middleware", Name: "db"},
			{ID: 4, Kind: "host", Name: "host-1", Start: true},
			{ID: 5, Kind: "service", Name: "node"},
		},
		Edges: []incidents.HistoryEdge{{From: 2, To: 1, Relation: "calls"}, {From: 1, To: 3, Relation: "calls"}, {From: 1, To: 4, Relation: "runs_on"}},
	}
	doc := func(id int64, alert, service, labels, root string) HistoryDocument {
		return HistoryDocument{ID: id, IncidentID: id, Source: sourceConfirmed, Rank: int(id - 3),
			Body: "- 告警名：" + alert + "\n- 服务：" + service + "\n- 标签：" + labels + "\n- 根因对象：" + root}
	}
	for _, root := range []string{"caller", "db", "host-1"} {
		t.Run(root, func(t *testing.T) {
			docs := []HistoryDocument{
				doc(3, "ServiceHighErrorRate", "proxy", "service=proxy", "elsewhere"),
				doc(4, "ServiceHighErrorRate", "different", "service=different", "elsewhere"),
				doc(5, "EarlierSymptom", "other", "service=other", root),
				doc(6, "ScrapeFailed", "node", "job=node", "elsewhere"),
				doc(7, "DiskPressure", "unconnected", "service=unconnected", "elsewhere"),
				doc(2, "DiskPressure", "proxy", "service=proxy", root),
			}
			ids := func(legacy bool) []int64 {
				t.Helper()
				got, err := RankHistory(members, graph, docs, legacy)
				var result struct {
					Cases []similarCase `json:"cases"`
				}
				if err != nil || json.Unmarshal([]byte(got.Content), &result) != nil {
					t.Fatalf("rank: %v %v", err, got)
				}
				var ids []int64
				for _, c := range result.Cases {
					ids = append(ids, c.IncidentID)
				}
				return ids
			}
			before, after := ids(true), ids(false)
			if len(before) == 0 || before[0] != 3 || len(after) == 0 || after[0] != 5 ||
				!slices.Contains(after, int64(7)) || slices.Contains(after, int64(6)) || slices.Contains(after, int64(2)) {
				t.Fatalf("legacy %v, corrected %v", before, after)
			}
		})
	}
}
