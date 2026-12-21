package assistant

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type pageTestRoutes func(http.ResponseWriter, *http.Request, auth.User)

func (h pageTestRoutes) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/topology/map", "viewer", h)
	r.Handle("GET /api/v1/telemetry/traces/{id}", "viewer", h)
	r.HandleInternal("GET /api/v1/telemetry/services/trend", "viewer", h)
}

func archivedPageMessage(t *testing.T, selections ...pageSnapshot) Message {
	t.Helper()
	var req sendRequest
	for _, p := range selections {
		p.Label, p.Detail, p.CapturedMS = "browser-label", "browser-sample", 1790003600000
		req.Selections = append(req.Selections, uiSelection{Kind: "page", Page: &p})
	}
	stored, err := req.attachment(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	var retry storedContext
	if err := json.Unmarshal(encoded, &retry); err != nil {
		t.Fatal(err)
	}
	return Message{references: retry.References}
}

type checkedPage struct {
	Data struct {
		At     time.Time       `json:"checked_at"`
		Source string          `json:"source"`
		Result json.RawMessage `json:"result"`
	} `json:"data"`
}

func checkedPages(t *testing.T, prefix string) []checkedPage {
	t.Helper()
	_, raw, _ := strings.Cut(prefix, "<ui_selection>\n")
	raw, _, _ = strings.Cut(raw, "\n</ui_selection>")
	var out []checkedPage
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("invalid selection prefix %v: %s", err, prefix)
	}
	return out
}

func TestPageSelectionReadsOnlyAuthorizedStableCoordinatesAndRechecksRetry(t *testing.T) {
	const id = "00112233445566778899aabbccddeeff"
	at, from, to := int64(1790000123000), int64(1790000120000), int64(1790000360000)
	forged := 98765.4321
	trace := pageSample{Series: "browser-label", Key: id, At: &at, Value: &forged}
	msg := archivedPageMessage(t,
		pageSnapshot{Scope: "/topology", Source: "topology:call", Filters: map[string]string{"from": "api-a", "to": "db-a"}, PointKeys: []string{"e2", "e1"}},
		pageSnapshot{Scope: "/topology", Source: "topology:call", Filters: map[string]string{"from": "api-b", "to": "db-b"}, PointKeys: []string{"e3"}},
		pageSnapshot{Scope: "/services", Source: `service-errors:["prod","west","api"]`, FromMS: &from, ToMS: &to,
			Filters: map[string]string{"environment": "prod", "namespace": "west", "service": "api", "start_ms": "1790000000000",
				"end_ms": "1790003600000", "step_seconds": "120", "query": "forged query"}, Samples: []pageSample{{Series: "err", At: &from, Value: &forged}}},
		pageSnapshot{Scope: "/explore", Source: "traces:request", FromMS: &at, ToMS: &at, PointKeys: []string{id},
			Filters: map[string]string{"trace_id": id}, Samples: []pageSample{trace}},
		pageSnapshot{Scope: "/traces", Source: "trace-scatter:_r_42_", FromMS: &from, ToMS: &to, Samples: []pageSample{trace}},
	)
	counts := make(map[string]int)
	denied := false
	var m Module
	m.UsePageReads(httpapi.ReadOnly(pageTestRoutes(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		if user.ID != 42 || user.Role != "viewer" || r.Method != http.MethodGet {
			t.Fatalf("wrong caller: %v %s", user, r.Method)
		}
		counts[r.URL.Path]++
		if denied {
			http.Error(w, "PRIVATE-DENIAL", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v1/topology/map":
			fmt.Fprint(w, `{"summary":{"now":"2026-08-15T10:20:00Z"},"links":[{"from":"api-a","to":"db-a","edge_ids":["e1","e2"],"rps":3,"detail":{"password":"HIDDEN"}},
				{"from":"api-b","to":"db-b","edge_ids":["e3"],"p95_ms":2},{"from":"different","to":"db-a","edge_ids":["e4"],"protocol":"HIDDEN"}]}`)
		case "/api/v1/telemetry/services/trend":
			q := r.URL.Query()
			if len(q) != 5 || q.Get("start") != "1790000000" || q.Get("end") != "1790003600" ||
				q.Get("environment") != "prod" || q.Get("service") != "api" || q.Get("namespace") != "west" {
				t.Fatalf("bad service scope: %s", r.URL)
			}
			fmt.Fprint(w, `{"service":"api","environment":"prod","namespace":"west","start_ms":1790000000000,"end_ms":1790003600000,
				"step_seconds":120,"rate_window_seconds":120,"points":[[1790000000000,0.999],[1790000120000,0],[1790000240000,null],[1790000360000,0.23]]}`)
		case "/api/v1/telemetry/traces/" + id:
			fmt.Fprintf(w, `{"trace_id":%q,"start":1790000123000.9,"duration_ms":17.2,"span_count":2,"error_count":1,"service_count":2,
				"spans":[{"service":"api","parent_id":"","attributes":{"internal":"HIDDEN"}},{"service":"db","parent_id":"1234"}]}`, id)
		default:
			t.Fatal(r.URL)
		}
	})))
	user := capped(auth.User{ID: 42, Role: "admin"}, Conversation{RoleCap: "viewer"})
	prefix := m.pageSelectionPrefix(t.Context(), user, msg, nil)
	got := checkedPages(t, prefix)
	if len(got) != 5 || len(counts) != 3 {
		t.Fatalf("reads=%v, prefix=%s", counts, prefix)
	}
	for path, count := range counts {
		if count != 1 {
			t.Fatalf("duplicate read %s: %d", path, count)
		}
	}
	for i, item := range got {
		if item.Data.At.IsZero() || item.Data.Source == "" || len(item.Data.Result) == 0 {
			t.Fatalf("unverified item %d: %s", i, prefix)
		}
	}
	for _, s := range []string{`"rps":3`, `"p95_ms":2`, `"map_time":"2026-08-15T10:20:00Z"`, `"root_service":"api"`,
		`"points":[[1790000120000,0],[1790000360000,0.23]]`, `"duration_ms":17.2`} {
		if !strings.Contains(prefix, s) {
			t.Errorf("missing %s in %s", s, prefix)
		}
	}
	for _, s := range []string{"browser-", "98765.4321", "forged query", "HIDDEN", "0.999"} {
		if strings.Contains(prefix, s) {
			t.Errorf("unexpected %s in %s", s, prefix)
		}
	}
	original := msg.contextPrefix(nil)
	if !strings.Contains(original, "browser-sample") || strings.Contains(original, `"checked_at":`) {
		t.Fatal("the transient projection changed the archive")
	}
	denied = true
	retry := m.pageSelectionPrefix(t.Context(), user, msg, nil)
	if strings.Contains(retry, "PRIVATE-DENIAL") || strings.Contains(retry, "browser-sample") ||
		strings.Contains(retry, `"checked_at":`) || strings.Contains(retry, id) || counts["/api/v1/topology/map"] != 2 {
		t.Fatalf("retry leaked a previous read: %s", retry)
	}
}

func TestPageSelectionUnrecoverableCoordinatesStayHints(t *testing.T) {
	at := int64(1790000123000)
	const id = "00112233445566778899aabbccddeeff"
	var large []pageSample
	for i := 1; i <= maxPageReads+1; i++ {
		large = append(large, pageSample{Series: "ms", At: &at, Key: fmt.Sprintf("%032x", i)})
	}
	msg := archivedPageMessage(t,
		pageSnapshot{Scope: "/topology", Source: "topology:call", Filters: map[string]string{"from": "api", "to": "db"}, PointKeys: []string{"e1"}},
		pageSnapshot{Scope: "/explore", Source: "trace-scatter", FromMS: &at, ToMS: &at, Samples: large},
		pageSnapshot{Scope: "/explore", Source: "trace-scatter", FromMS: &at, ToMS: &at, Samples: []pageSample{{Series: "ms", Key: "../metrics/query", At: &at}}},
		pageSnapshot{Scope: "/explore", Source: "trace-scatter", FromMS: &at, ToMS: &at, Samples: []pageSample{{Series: "ms", Key: id, At: &at}}},
		pageSnapshot{Scope: "/services", Source: `service-errors:["demo","west","api"]`, FromMS: &at, ToMS: &at,
			Filters: map[string]string{"environment": "prod", "namespace": "west", "service": "api", "start_ms": "1790000000000", "end_ms": "1790003600000", "step_seconds": "120"}},
		pageSnapshot{Scope: "/services", Source: "service-errors:legacy:react-id", FromMS: &at, ToMS: &at},
	)
	reads := 0
	var m Module
	m.UsePageReads(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		switch r.URL.Path {
		case "/api/v1/topology/map":
			fmt.Fprint(w, `{"links":[{"from":"api","to":"db","edge_ids":["e1","e2"],"rps":99}]}`)
		case "/api/v1/telemetry/traces/" + id:
			http.Error(w, "HIDDEN expired trace", http.StatusNotFound)
		default:
			t.Fatalf("unexpected lookup: %s", r.URL)
		}
	}))
	prefix := m.pageSelectionPrefix(t.Context(), auth.User{ID: 1, Role: "viewer"}, msg, nil)
	if reads != 2 || strings.Contains(prefix, `"checked_at":`) || strings.Contains(prefix, "HIDDEN") ||
		strings.Count(prefix, "browser-sample") != len(msg.references) {
		t.Fatalf("unexpected reads=%d or unverified data: %s", reads, prefix)
	}
}

func TestPageSelectionBoundsReadsAcrossTheWholeTurn(t *testing.T) {
	at := int64(1790000123000)
	var picks []pageSnapshot
	for i := 1; i <= maxPageReads+2; i++ {
		picks = append(picks, pageSnapshot{Scope: "/explore", Source: "trace-scatter", FromMS: &at, ToMS: &at,
			Samples: []pageSample{{Series: "ms", Key: fmt.Sprintf("%032x", i), At: &at}}})
	}
	msg := archivedPageMessage(t, picks...)
	reads := 0
	var m Module
	m.UsePageReads(httpapi.ReadOnly(pageTestRoutes(func(w http.ResponseWriter, r *http.Request, _ auth.User) {
		reads++
		if _, ok := r.Context().Deadline(); !ok {
			t.Fatal("unbounded page read")
		}
		// The first two traces are partial and out of the selected window respectively.
		start := at
		if reads == 2 {
			start++
		}
		fmt.Fprintf(w, `{"trace_id":%q,"start":%d,"duration_ms":1,"span_count":1,"partial":%t,"spans":[{"service":"api"}]}`,
			r.PathValue("id"), start, reads == 1)
	})))
	user := auth.User{ID: 1, Role: "viewer"}
	prefix := m.pageSelectionPrefix(t.Context(), user, msg, nil)
	if reads != maxPageReads || strings.Count(prefix, `"checked_at":`) != maxPageReads-2 || strings.Count(prefix, "browser-sample") != 4 {
		t.Fatalf("unexpected reads=%d or partial/over-budget result: %s", reads, prefix)
	}
	user.MustChangePassword = true
	if prefix := m.pageSelectionPrefix(t.Context(), user, msg, nil); reads != maxPageReads || strings.Contains(prefix, "browser-sample") {
		t.Fatal("restricted account reused a previous read")
	}
}
