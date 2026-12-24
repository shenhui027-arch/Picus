package home

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/kube"
	"picus/internal/telemetry"
	"picus/internal/testdb"
	"picus/internal/topology"
)

type overviewIncidents struct{ Incidents }

func (overviewIncidents) Overview(context.Context, int, int) (incidents.Overview, error) {
	first := incidents.Incident{ID: 1, FiringCount: 1, Activity: &incidents.AlertCycle{Status: "firing"}}
	second := incidents.Incident{ID: 2, FiringCount: 1, Activity: &incidents.AlertCycle{Status: "firing"}}
	return incidents.Overview{
		ActiveList: incidents.ActiveList{Total: 2, Items: []incidents.Incident{first, second}},
		Alerts:     []incidents.Incident{first, second}, Unmerged: []incidents.Incident{}, AlertTotal: 2,
	}, nil
}

type overviewInvestigations struct{ Investigations }

func (overviewInvestigations) Latest(context.Context, []int64) (map[int64]investigate.Brief, error) {
	return nil, nil
}

func TestHomeIncidentsReturnsTheSameFiringTotal(t *testing.T) {
	m := New(Deps{Incidents: overviewIncidents{}, Investigations: overviewInvestigations{}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r := httptest.NewRequest(http.MethodGet, "/api/v1/home/incidents", nil)
	w := httptest.NewRecorder()
	httpapi.ReadOnly(m).ServeHTTP(w, r.WithContext(httpapi.WithUser(r.Context(), auth.User{Role: "viewer"})))
	var body incidentsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || body.State != StateOK || body.FiringAlerts != 2 || body.ActiveAlertTotal != 2 ||
		len(body.Items) != 2 || len(body.ActiveAlerts) != 2 {
		t.Fatalf("GET home/incidents = %d %s", w.Code, w.Body)
	}
	for _, item := range body.Items {
		if item.FiringCount != 1 {
			t.Fatalf("incident = %+v", item)
		}
	}
}

type overviewAssets struct{ Topology }

func (overviewAssets) Summaries(context.Context) ([]kube.ClusterSummary, error) {
	return nil, nil
}

func (overviewAssets) NetworkDevices(context.Context) (topology.NetworkSummary, error) {
	return topology.NetworkSummary{
		Total: 4, Offline: 1, Unknown: 3, Down: []string{"router-1"}, UnknownNames: []string{"router-2", "router-3", "router-4"},
	}, nil
}

func (overviewAssets) Source(string) config.Component { return config.Component{URL: "configured"} }

func (overviewAssets) Services(context.Context) ([]telemetry.ServiceState, error) {
	return []telemetry.ServiceState{
		{Name: "api", Status: "ok"}, {Name: "web", Status: "unknown"}, {Name: "queue", Status: "unknown"}, {Name: "idle-api", Status: "idle"},
		{Name: "batch", Status: "untraced", Source: "logs", Role: "application"},
		{Name: "exporter", Status: "untraced", Source: "scrape", Role: "observability"},
		{Name: "syslog", Status: "untraced", Source: "logs", Role: "system"},
		{Name: "mysql", Status: "untraced", Source: "scrape", Role: "middleware"},
	}, nil
}

func TestHomeAssetsMarksUnknownMajority(t *testing.T) {
	assets := overviewAssets{}
	m := New(Deps{Devices: deviceEvents{}, Kube: assets, Topology: assets, Sources: assets, Telemetry: assets},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	w := httptest.NewRecorder()
	m.assets(w, httptest.NewRequest(http.MethodGet, "/api/v1/home/assets", nil), auth.User{Role: "viewer"})
	var body assetsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	byKind := map[string]Asset{}
	for _, item := range body.Items {
		byKind[item.Kind] = item
	}
	service := byKind[AssetServices]
	wantIssues := []Issue{{"web", "unknown"}, {"queue", "unknown"}, {"batch", "unknown"}}
	if service.State != StateOK || service.Health != "unknown_majority" || service.Total != 5 || service.Idle != 1 || service.OK != 1 || service.Unknown != 3 ||
		len(service.Issues) != len(wantIssues) {
		t.Fatalf("service health = %+v", service)
	}
	for i, issue := range service.Issues {
		if issue != wantIssues[i] {
			t.Errorf("service issues = %v, want %v", service.Issues, wantIssues)
			break
		}
	}
	network := byKind[AssetNetwork]
	if network.Health != "unknown_majority" || network.Bad != 1 || network.Unknown != 3 || len(network.Issues) != 3 ||
		network.Issues[0].Status != "bad" || network.Issues[1].Status != "unknown" {
		t.Fatalf("network health = %+v", network)
	}
}

type trafficAssets struct{ overviewAssets }

func (trafficAssets) Services(context.Context) ([]telemetry.ServiceState, error) {
	return []telemetry.ServiceState{
		{Name: "zero", Status: "idle", ReasonCode: "no_requests"},
		{Name: "missing", Status: "idle", ReasonCode: "no_recent_samples"},
		{Name: "outbound-only", Status: "idle", ReasonCode: "no_inbound_requests"},
	}, nil
}

func TestHomeAssetsCountsTrafficUnknownWithinIdle(t *testing.T) {
	assets := trafficAssets{}
	m := New(Deps{Devices: deviceEvents{}, Kube: assets, Topology: assets, Sources: assets, Telemetry: assets},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	w := httptest.NewRecorder()
	m.assets(w, httptest.NewRequest(http.MethodGet, "/api/v1/home/assets", nil), auth.User{Role: "viewer"})
	var body assetsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, item := range body.Items {
		if item.Kind != AssetServices {
			continue
		}
		if w.Code != http.StatusOK || item.Total != 3 || item.Idle != 3 || item.TrafficUnknown != 2 ||
			item.Unknown != 0 || item.Health != "idle" {
			t.Fatalf("service asset = %+v, HTTP %d", item, w.Code)
		}
		return
	}
	t.Fatal("missing service asset")
}

func TestNavServiceCountsOnlyApplicationsAwaitingTracing(t *testing.T) {
	assets := overviewAssets{}
	m := New(Deps{Sources: assets, Telemetry: assets}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got, err := m.countNavPage(t.Context(), "services", auth.User{Role: "viewer"})
	want := map[string]int{"total": 4, "affected": 0, "down": 0, "components": 1}
	if err != nil || got.State != StateOK || !maps.Equal(got.Counts, want) {
		t.Errorf("service navigation = %+v, err = %v, want counts %v", got, err, want)
	}
}

func TestNavDevicesCountsVisibleMiddleware(t *testing.T) {
	db := testdb.New("home")
	t.Cleanup(db.Close)
	pool := db.Pool(t)
	// Five trace peers all reach the same listener. Only the listener and
	// the other 28 independent instances belong in the middleware list.
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO devices (name) SELECT 'host-' || i FROM generate_series(1, 3) i;
		INSERT INTO topology_nodes (id, kind, key, name, attrs) OVERRIDING SYSTEM VALUE
			VALUES (100, 'host', 'db', 'db', '{"listeners":[{"protocol":"tcp","address":"0.0.0.0","port":6379,"role":"middleware","subtype":"redis"}]}');
		INSERT INTO topology_aliases (type, value, node_id) VALUES ('ip', '10.0.0.1', 100);
		INSERT INTO topology_nodes (id, kind, key, name, attrs, owner_id) OVERRIDING SYSTEM VALUE
			VALUES (101, 'middleware', 'redis', 'redis', '{"subtype":"redis","scope":"host","protocol":"tcp","listen_ports":[6379]}', 100);
		INSERT INTO topology_node_sources (node_id, source, weak) VALUES (100, 'edge', false), (101, 'edge', false);
		INSERT INTO topology_nodes (kind, key, name, attrs)
			SELECT 'middleware', 'peer-' || i, 'redis', '{"subtype":"redis","peer_unaddressed":false,"peer_endpoints":[{"address":"10.0.0.1","port":6379}]}'::jsonb
			FROM generate_series(1, 5) i;
		INSERT INTO topology_nodes (kind, key, name)
			SELECT 'middleware', 'db-' || i, 'db-' || i FROM generate_series(1, 28) i;`); err != nil {
		t.Fatal(err)
	}
	// Navigation must work on a cold start without contacting remote sources.
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	topo := topology.New(pool, nil, nil, nil, nil, nil, config.Config{}, log)
	defer topo.Stop(t.Context())
	m := New(Deps{Pool: pool, Topology: topo}, log)
	want := map[string]int{"total": 32, "hosts": 3, "middleware": 29}
	for range 2 {
		got, err := m.countNavPage(t.Context(), "devices", auth.User{Role: "viewer"})
		if err != nil || got.State != StateOK || !maps.Equal(got.Counts, want) || got.Now == nil || got.Now.IsZero() || got.HostsNow == nil || got.HostsNow.IsZero() {
			t.Fatalf("device navigation = %+v, err = %v, want counts %v", got, err, want)
		}
	}
}

type searchFixtures struct {
	Incidents
	Investigations
	deviceEvents
}

func (searchFixtures) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{{ID: 1, Name: "mcp-1"}, {ID: 2, Name: "MCP-2"}}, nil
}

func (searchFixtures) Search(context.Context, incidents.Query, int) ([]incidents.Incident, int, error) {
	return nil, 0, nil
}

func (searchFixtures) SearchReports(context.Context, string, int) ([]investigate.ReportMatch, int, error) {
	return nil, 0, nil
}

func (searchFixtures) SearchConversations(_ context.Context, user auth.User, _ string, _ int) ([]assistant.Conversation, int, error) {
	return []assistant.Conversation{{ID: user.ID, Title: "MCP 会话"}}, 1, nil
}

func TestNavSearchFiltersRoutesAndLimitsResults(t *testing.T) {
	fixtures := searchFixtures{}
	m := New(Deps{Devices: fixtures, Incidents: fixtures, Investigations: fixtures, Assistant: fixtures},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	handler := httpapi.ReadOnly(m)
	for _, tc := range []struct {
		role      string
		firstPath string
		count     int
	}{{"viewer", "/devices/hosts/1", 2}, {"operator", "/devices/hosts/1", 2}, {"admin", "/mcp", 3}} {
		t.Run(tc.role, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/nav/search?q=MCP&limit=1", nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r.WithContext(httpapi.WithUser(r.Context(), auth.User{ID: 7, Role: tc.role})))
			var body navSearchResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusOK || len(body.Failed) != 0 || len(body.Items) != tc.count ||
				body.Items[0].Path != tc.firstPath || body.Items[tc.count-1].Path != "/assistant/7" {
				t.Fatalf("GET nav/search = %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestNavSearchFindsChangeSkillsAndUsageByRole(t *testing.T) {
	fixtures := searchFixtures{}
	m := New(Deps{Devices: fixtures, Incidents: fixtures, Investigations: fixtures, Assistant: fixtures},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	handler := httpapi.ReadOnly(m)

	search := func(role, q string) []navSearchItem {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/nav/search?q="+q+"&limit=5", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r.WithContext(httpapi.WithUser(r.Context(), auth.User{ID: 7, Role: role})))
		var body navSearchResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK {
			t.Fatalf("GET nav/search = %d %s", w.Code, w.Body)
		}
		return body.Items
	}

	hasRoute := func(items []navSearchItem, key, path string) bool {
		for _, item := range items {
			if item.Kind == "route" && item.Key == key && item.Path == path {
				return true
			}
		}
		return false
	}

	if !hasRoute(search("viewer", "usage"), "usage", "/usage") {
		t.Errorf("viewer search for usage should include /usage route")
	}
	if hasRoute(search("viewer", "change-skills"), "changeSkills", "/change-skills") {
		t.Errorf("viewer search must not expose operator-only /change-skills route")
	}
	if !hasRoute(search("operator", "change-skills"), "changeSkills", "/change-skills") {
		t.Errorf("operator search for change-skills should include /change-skills route")
	}
}

func TestNavCountsChangeSkillsAndUsage(t *testing.T) {
	db := testdb.New("home")
	t.Cleanup(db.Close)
	pool := db.Pool(t)

	if _, err := pool.Exec(t.Context(), `
		INSERT INTO users (id, username, password_hash, role) OVERRIDING SYSTEM VALUE VALUES
			(10, 'op', 'x', 'operator'),
			(11, 'adm', 'x', 'admin');
		INSERT INTO change_skill_revisions
			(skill_name, revision, component, source_outcome, source_closed_at, status, evidence, plan, author_id)
		VALUES
			('restart-redis', 1, 'redis', 'success', now(), 'draft', '{}', '{}', 10),
			('restart-nginx', 1, 'nginx', 'success', now(), 'archived', '{}', '{}', 10);
		INSERT INTO change_skill_revisions
			(skill_name, revision, component, source_outcome, source_closed_at, status, evidence, plan, author_id, reviewer_id, published_at, content_digest)
		VALUES
			('restart-nginx', 2, 'nginx', 'success', now(), 'published', '{}', '{}', 10, 11, now(), 'sha256:abc');
		INSERT INTO agent_runs (id, kind, user_id, username, model_name, status, started_at) OVERRIDING SYSTEM VALUE VALUES
			(1, 'chat', 10, 'op', 'm1', 'completed', now()),
			(2, 'chat', 11, 'adm', 'm1', 'completed', now()),
			(3, 'investigation', NULL, '', 'm1', 'completed', now()),
			(4, 'chat', 10, 'op', 'm1', 'completed', now() - interval '30 days');
	`); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(Deps{Pool: pool}, log)

	cs, err := m.countNavPage(t.Context(), "changeSkills", auth.User{ID: 10, Role: "operator"})
	wantCS := map[string]int{"total": 2, "draft": 1, "published": 1}
	if err != nil || cs.State != StateOK || !maps.Equal(cs.Counts, wantCS) {
		t.Fatalf("changeSkills nav count = %+v, err = %v, want %v", cs, err, wantCS)
	}

	opUsage, err := m.countNavPage(t.Context(), "usage", auth.User{ID: 10, Role: "operator"})
	if err != nil || opUsage.State != StateOK || opUsage.Counts["total"] != 1 {
		t.Fatalf("operator usage nav count = %+v, err = %v, want total=1", opUsage, err)
	}

	admUsage, err := m.countNavPage(t.Context(), "usage", auth.User{ID: 11, Role: "admin"})
	if err != nil || admUsage.State != StateOK || admUsage.Counts["total"] != 3 {
		t.Fatalf("admin usage nav count = %+v, err = %v, want total=3", admUsage, err)
	}
}
