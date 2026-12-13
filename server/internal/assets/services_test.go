package assets

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/telemetry"
	"picus/internal/testdb"
	"picus/internal/topology"
)

type identityOnlySources struct{ assetSources }

func (identityOnlySources) Services(context.Context) ([]telemetry.ServiceState, error) {
	panic("resolving service links must not poll service health")
}

func TestServicesFiltersByIdentity(t *testing.T) {
	db := testdb.New("assets")
	t.Cleanup(db.Close)
	pool := db.Pool(t)
	_, err := pool.Exec(t.Context(), `INSERT INTO topology_nodes (id,kind,key,name,attrs,manual) OVERRIDING SYSTEM VALUE VALUES
        (1,'service','shop/prod/checkout','checkout','{"namespace":"shop","environment":"prod"}',true),
        (2,'service','commerce/prod/checkout','checkout','{"namespace":"commerce","environment":"prod"}',true),
        (3,'service','shop/prod/checkout-worker','checkout-worker','{"namespace":"shop","environment":"prod"}',true),
        (4,'service','shop/staging/checkout','checkout','{"namespace":"shop","environment":"staging"}',true),
        (5,'service','//orders','orders','{}',true)`)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	topo := topology.New(pool, nil, nil, assetSources{}, assetSources{}, nil, config.Config{}, log)
	t.Cleanup(func() { topo.Stop(context.Background()) })
	m := New(topo, nil, nil, log)

	request := func(m *Module, identities []string, fields string) *httptest.ResponseRecorder {
		q := url.Values{"identity": identities}
		if fields != "" {
			q.Set("fields", fields)
		}
		path := "/api/v1/assets/services?" + q.Encode()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		m.services(w, req, auth.User{})
		return w
	}
	links := topology.New(pool, nil, nil, identityOnlySources{}, identityOnlySources{}, nil, config.Config{}, log)
	t.Cleanup(func() { links.Stop(context.Background()) })
	lookup := New(links, nil, nil, log)
	for _, tc := range []struct {
		identities []string
		ids        []int64
	}{
		{nil, []int64{2, 1, 4, 3, 5}},
		{[]string{`["","","orders"]`, `["prod","shop","checkout"]`, `["prod","shop","checkout"]`}, []int64{1, 5}},
		{[]string{`["prod","shop","Checkout"]`, `["prod","shop","check"]`}, nil},
	} {
		w := request(m, tc.identities, "")
		if w.Code != http.StatusOK {
			t.Fatalf("identities %q: %d %s", tc.identities, w.Code, w.Body)
		}
		var result servicesResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatalf("identities %q: %v", tc.identities, err)
		}
		var ids []int64
		for _, item := range result.Items {
			ids = append(ids, item.ID)
		}
		if !slices.Equal(ids, tc.ids) || result.Total != len(tc.ids) || result.Items == nil {
			t.Errorf("identities %q: got ids %v, total %d, body %s, want ids %v", tc.identities, ids, result.Total, w.Body, tc.ids)
		}
		w = request(lookup, tc.identities, "identity")
		var got struct {
			Items []topology.ServiceIdentity `json:"items"`
			Total int                        `json:"total"`
		}
		decoder := json.NewDecoder(w.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&got); err != nil || w.Code != http.StatusOK || got.Items == nil ||
			got.Total != result.Total || len(got.Items) != len(result.Items) {
			t.Fatalf("identity projection: %v, HTTP %d, %+v", err, w.Code, got)
		}
		for i, entry := range result.Items {
			want := topology.ServiceIdentity{ID: entry.ID, Name: entry.Name, Namespace: entry.Namespace, Environment: entry.Environment}
			if got.Items[i] != want {
				t.Fatalf("item %d: got %+v, want %+v", i, got.Items[i], want)
			}
		}
	}

	for _, invalid := range []string{"", `[null,"shop","checkout"]`, `["prod","shop"]`, `["prod","shop",7]`, `["prod","shop",""]`} {
		w := request(m, []string{`["prod","shop","checkout"]`, invalid}, "")
		var result map[string]string
		err := json.Unmarshal(w.Body.Bytes(), &result)
		if w.Code != http.StatusBadRequest || err != nil || result["code"] != "telemetry.invalid_service_identity" {
			t.Errorf("invalid identity %q: %d %s", invalid, w.Code, w.Body)
		}
	}
}
