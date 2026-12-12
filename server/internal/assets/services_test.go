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
	"picus/internal/testdb"
	"picus/internal/topology"
)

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

	request := func(identities []string) *httptest.ResponseRecorder {
		path := "/api/v1/assets/services"
		if len(identities) > 0 {
			path += "?" + url.Values{"identity": identities}.Encode()
		}
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		m.services(w, req, auth.User{})
		return w
	}
	for _, tc := range []struct {
		identities []string
		ids        []int64
	}{
		{nil, []int64{2, 1, 4, 3, 5}},
		{[]string{`["","","orders"]`, `["prod","shop","checkout"]`, `["prod","shop","checkout"]`}, []int64{1, 5}},
		{[]string{`["prod","shop","Checkout"]`, `["prod","shop","check"]`}, nil},
	} {
		w := request(tc.identities)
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
	}

	for _, invalid := range []string{"", `[null,"shop","checkout"]`, `["prod","shop"]`, `["prod","shop",7]`, `["prod","shop",""]`} {
		w := request([]string{`["prod","shop","checkout"]`, invalid})
		var result map[string]string
		err := json.Unmarshal(w.Body.Bytes(), &result)
		if w.Code != http.StatusBadRequest || err != nil || result["code"] != "telemetry.invalid_service_identity" {
			t.Errorf("invalid identity %q: %d %s", invalid, w.Code, w.Body)
		}
	}
}
