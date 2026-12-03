package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
)

func TestSimilarDistinguishesCaseReadFailures(t *testing.T) {
	const detail = "/api/v1/knowledge/documents/"
	gone := reply{http.StatusNotFound, `{"error":"文档不存在","code":"knowledge.document_not_found"}`}
	unavailable := failure(http.StatusServiceUnavailable, "读取超时")
	gateway := reply{http.StatusBadGateway, "bad gateway"}
	timeout := failure(http.StatusRequestTimeout, "请求超时")
	forbidden := failure(http.StatusForbidden, "无权读取")
	badRequest := failure(http.StatusBadRequest, "编号错误")
	badJSON := ok("invalid JSON")
	saved := ok(`{"id":1,"incident_id":5,"source":"调查确认","title":"历史故障","body":"- 告警名：ServiceErrorRateHigh\n- 服务：checkout-api\n- 根因：下游连接耗尽"}`)
	for _, tc := range []struct {
		name           string
		first, second  reply
		cases, missing int
		wantInfo       string
		wantError      bool
		wantRetry      bool
	}{
		{"deleted", gone, gone, 0, 0, "没有找到", false, false},
		{"partial", saved, unavailable, 1, 1, "1 条暂未能读取", false, true},
		{"partial forbidden", saved, forbidden, 1, 1, "权限不足", false, false},
		{"all temporarily unreadable", unavailable, gateway, 0, 0, "2 条暂未能读取", true, true},
		{"deleted and timeout", gone, timeout, 0, 0, "1 条暂未能读取", true, true},
		{"forbidden and invalid request", forbidden, badRequest, 0, 0, "权限不足、查询有误", true, false},
		{"invalid response", gone, badJSON, 0, 0, "响应无法解码", true, false},
		{"mixed failures", unavailable, forbidden, 0, 0, "权限不足", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(map[string]reply{
				incidentByID:          ok(`{"incident":{"id":9,"service":"checkout-api","labels":{"alertname":"ServiceErrorRateHigh"}}}`),
				knowledgeFind:         ok(`{"items":[{"document":{"id":1,"incident_id":5,"source":"调查确认"}},{"document":{"id":2,"incident_id":6,"source":"调查确认"}}]}`),
				"GET " + detail + "1": tc.first,
				"GET " + detail + "2": tc.second,
			})
			res, err := run(t, f, nil, SimilarIncidentsName, `{"incident_id":9}`)
			if tc.wantError {
				wantUserError(t, err, tc.wantInfo)
				if strings.Contains(err.Error(), "稍后重试") != tc.wantRetry {
					t.Fatalf("retry message = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Cases   []similarCase `json:"cases"`
				Missing int           `json:"missing"`
			}
			if err := json.Unmarshal([]byte(res.Content), &got); err != nil || len(got.Cases) != tc.cases || got.Missing != tc.missing {
				t.Fatalf("case result = %s (%v)", res.Content, err)
			}
			if !strings.Contains(res.Conclusion+res.Summary, tc.wantInfo) ||
				strings.Contains(res.Summary, "稍后重试") != tc.wantRetry {
				t.Fatalf("case result = %+v", res)
			}
		})
	}
}

func TestSimilarPropagatesCancelledCaseRead(t *testing.T) {
	f := newFake(map[string]reply{
		incidentByID:                        ok(`{"incident":{"id":9,"service":"checkout-api"}}`),
		knowledgeFind:                       ok(`{"items":[{"document":{"id":1,"incident_id":5,"source":"调查确认"}}]}`),
		"GET /api/v1/knowledge/documents/1": failure(http.StatusServiceUnavailable, "读取失败"),
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	api := f.handler()
	set := &toolset{api: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.ServeHTTP(w, r)
		if r.URL.Path == "/api/v1/knowledge/documents/1" {
			cancel()
		}
	})}
	_, err := set.runSimilar(ctx, viewer, json.RawMessage(`{"incident_id":9}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("case read returned %v, want context cancellation", err)
	}
}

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
