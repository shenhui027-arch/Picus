package topology

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

func TestSNMPProfileCatalogViewer(t *testing.T) {
	handler := httpapi.ReadOnly(&Module{})
	const path = "/api/v1/topology/vendor-profiles"
	for _, tc := range []struct{ role, url string }{
		{"viewer", path},
		{"admin", path},
	} {
		t.Run(tc.role, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			req = req.WithContext(httpapi.WithUser(req.Context(), auth.User{Role: tc.role}))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			var body struct {
				Items []snmpCatalogProfile `json:"items"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
				t.Fatalf("response = %d %s, decode = %v", w.Code, w.Body.String(), err)
			}
			profiles := map[string]snmpCatalogProfile{}
			for _, item := range body.Items {
				profiles[item.Name] = item
				if item.Subtypes == nil || item.Match.SysDescr == nil || item.Match.SysObjectID == nil ||
					item.Tables == nil || item.DisabledTables == nil || !slices.IsSorted(item.Tables) {
					t.Errorf("bad catalog entry: %+v", item)
				}
			}
			if p := profiles["generic"]; p.Name != "generic" || p.Extends != "" || p.Kind != "network" || p.Host || len(p.Tables) == 0 {
				t.Errorf("generic = %+v", p)
			}
			if p := profiles["huawei"]; p.Extends != "generic" || !slices.Contains(p.Match.SysObjectID, "1.3.6.1.4.1.2011") {
				t.Errorf("huawei = %+v", p)
			}
			if p := profiles["cisco-asa"]; p.Extends != "cisco" {
				t.Errorf("cisco-asa = %+v", p)
			}
			if p := profiles["linux"]; !p.Host || p.Kind != "host" {
				t.Errorf("linux = %+v", p)
			}
		})
	}
}
