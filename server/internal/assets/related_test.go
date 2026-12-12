package assets

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/testdb"
	"picus/internal/topology"
)

// This fixture supplies the two status reads used while loading the real topology.
type assetSources struct{ topology.Telemetry }

func (assetSources) Devices(context.Context) ([]devices.Device, error)          { return nil, nil }
func (assetSources) Services(context.Context) ([]telemetry.ServiceState, error) { return nil, nil }
func (assetSources) Call(context.Context, int64, string, any) (json.RawMessage, error) {
	panic("unexpected remote call")
}

func TestRelatedIncidentPages(t *testing.T) {
	db := testdb.New("assets")
	t.Cleanup(db.Close)
	pool := db.Pool(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO topology_nodes (id,kind,key,name,owner_id,attrs,manual) OVERRIDING SYSTEM VALUE VALUES
        (1,'host','a','host-a',NULL,'{"device_id":731}',true),
        (2,'host','b','host-b',NULL,'{"device_id":732}',true),
        (3,'middleware','redis-a','cache',1,'{"port":6379}',true),
        (4,'middleware','redis-b','cache',2,'{"port":6380}',true),
        (5,'service','checkout','checkout',NULL,'{}',true);
        INSERT INTO topology_edges(from_id,to_id,relation,source) VALUES
        (3,1,'runs_on','manual'),(4,2,'runs_on','manual'),(5,1,'runs_on','manual')`)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	users := auth.NewService(pool)
	service := incidents.New(pool, users, config.Config{}, log)
	newHandler := func() http.Handler {
		topo := topology.New(pool, users, nil, assetSources{}, assetSources{}, service, config.Config{}, log)
		t.Cleanup(func() { topo.Stop(context.Background()) })
		return httpapi.New(users, config.Config{}, "test", fstest.MapFS{}, log, pool.Ping, New(topo, service, nil, log))
	}
	var handler http.Handler
	sessions := map[string]string{}
	for _, role := range []string{"viewer", "operator", "admin"} {
		hash, err := bcrypt.GenerateFromPassword([]byte(role), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO users(username,display_name,password_hash,role) VALUES ($1,$1,$2,$1)`, role, string(hash))
		token, _, err := users.Login(ctx, role, role, "test")
		if err != nil {
			t.Fatal(err)
		}
		sessions[role] = token
	}
	page := func(role, path, cursor string) incidentsResponse {
		t.Helper()
		url := "/api/v1/assets/" + path + "/incidents"
		if cursor != "" {
			url += "?cursor=" + cursor
		}
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.AddCookie(&http.Cookie{Name: "picus_session", Value: sessions[role]})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		var result incidentsResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.State != stateOK || result.Truncated != (result.NextCursor != "") {
			t.Fatalf("%s %s: %d %s", role, path, w.Code, w.Body)
		}
		return result
	}
	exec(`INSERT INTO incidents(group_key,title,severity,status,labels,started_at,last_seen_at,resolved_at) VALUES
        ('a','active','P2','firing','{"device":"731"}',now()-interval '10 days',now(),NULL),
        ('r','recent','P2','resolved','{"device":"731"}',now()-interval '9 days',now()-interval '8 days',now()),
        ('old','old','P1','resolved','{"device":"731"}',now()-interval '10 days',now()-interval '8 days',now()-interval '8 days')`)
	firstOther := 1
	for _, n := range []int{199, 200, 201} {
		exec(`INSERT INTO incidents(group_key,title,severity,status,labels,started_at,last_seen_at,resolved_at)
            SELECT state||i,'other','P2',state,'{"device":"732"}',now(),now(),CASE WHEN state='resolved' THEN now() END
            FROM generate_series($1::int,$2::int) i CROSS JOIN (VALUES ('firing'),('resolved')) s(state)`, firstOther, n)
		firstOther = n + 1
		for role := range sessions {
			for path, match := range map[string]string{"hosts/731": matchDirect, "middleware/3": matchHost, "services/5": matchServiceHost} {
				handler = newHandler()
				for range 2 {
					p := page(role, path, "")
					if p.Truncated || len(p.Items) != 2 || p.Items[0].Title != "active" || p.Items[1].Title != "recent" || p.Items[0].Match != match || p.Items[1].Match != match {
						t.Fatalf("%s %s with %d other incidents: %+v", role, path, n, p)
					}
				}
			}
		}
	}
	// These candidates share the listener name but belong to B. An empty, bounded window
	// must still let the caller resume at the older A incidents.
	exec(`UPDATE incidents SET service='cache' WHERE title='other'`)
	var titles []string
	cursor := ""
	for step := 0; step < 3; step++ {
		p := page("viewer", "hosts/731", cursor)
		if step == 0 && (len(p.Items) != 0 || !p.Truncated || p.TruncatedReason != "candidate_limit" || p.Scanned != 200) {
			t.Fatalf("expected an empty partial page: %+v", p)
		}
		for _, item := range p.Items {
			titles = append(titles, item.Title)
		}
		cursor = p.NextCursor
		if cursor == "" {
			break
		}
	}
	if cursor != "" || fmt.Sprint(titles) != "[active recent]" {
		t.Fatalf("resumed titles %v, more %t", titles, cursor != "")
	}
	exec(`DELETE FROM incidents WHERE title='other';
        UPDATE incidents SET service='cache' WHERE title='active'`)
	if p := page("viewer", "hosts/732", ""); len(p.Items) != 0 {
		t.Fatalf("wrong host: %+v", p)
	}
	exec(`UPDATE incidents SET labels='{"service_name":"cache"}' WHERE title='active'`)
	if p := page("viewer", "hosts/732", ""); len(p.Items) != 1 || !p.Items[0].Ambiguous || p.Items[0].Via == nil || p.Items[0].Via.ID != 4 {
		t.Fatalf("missing ambiguous hit: %+v", p)
	}
	exec(`UPDATE incidents SET labels='{"device":"+00731"}' WHERE title='active'`)
	exec(`INSERT INTO incidents(group_key,title,severity,status,labels,started_at,last_seen_at)
        SELECT 'a'||i,'extra','P1','acknowledged','{"instance":"HOST-A:9100"}',now(),now() FROM generate_series(1,51) i`)
	first := page("viewer", "hosts/731", "")
	second := page("viewer", "hosts/731", first.NextCursor)
	if len(first.Items) != 50 || !first.Truncated || first.TruncatedReason != "page_limit" || first.Scanned != 50 || len(second.Items) != 3 || second.Truncated ||
		first.Items[49].ID <= second.Items[0].ID || second.Items[1].Title != "active" || second.Items[2].Title != "recent" {
		t.Fatalf("bad page boundary: %d + %d", len(first.Items), len(second.Items))
	}

	// Host label variants must pass both the SQL candidate filter and the topology resolver.
	exec(`INSERT INTO incidents(group_key,title,severity,status,labels,started_at,last_seen_at) VALUES
        ('node','node','P2','firing','{"node":"HOST-B"}',now(),now()),
        ('nodename','nodename','P2','firing','{"nodename":"host-b"}',now(),now())`)
	if p := page("viewer", "hosts/732", ""); len(p.Items) != 2 || p.Items[0].Match != matchDirect || p.Items[1].Match != matchDirect || p.Items[0].Ambiguous || p.Items[1].Ambiguous {
		t.Fatalf("host label variants: %+v", p)
	}

	// Only the caller depending on the matching listener should inherit this incident.
	exec(`INSERT INTO topology_nodes(id,kind,key,name,owner_id,attrs,manual) OVERRIDING SYSTEM VALUE VALUES
        (6,'middleware','redis-c','cache',1,'{"port":6380}',true),
        (7,'service','orders','orders',NULL,'{}',true),
        (8,'service','billing','billing',NULL,'{}',true);
        INSERT INTO topology_edges(from_id,to_id,relation,source) VALUES
        (6,1,'runs_on','manual'),(7,3,'depends_on','manual'),(8,6,'depends_on','manual');
        UPDATE incidents SET labels='{"instance":"host-a:6379"}' WHERE title='active'`)
	handler = newHandler()
	if p := page("viewer", "services/7", ""); len(p.Items) != 1 || p.Items[0].Ambiguous || p.Items[0].Match != matchDependency || p.Items[0].Via == nil || p.Items[0].Via.ID != 3 {
		t.Fatalf("listener dependency: %+v", p)
	}
	if p := page("viewer", "services/8", ""); len(p.Items) != 0 {
		t.Fatalf("unrelated listener dependency: %+v", p)
	}
}
