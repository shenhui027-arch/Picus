package catalogedit

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"gopkg.in/yaml.v3"

	"picus/internal/auth"
	"picus/internal/catalog"
	_ "picus/internal/hostrules"
	"picus/internal/httpapi"
	_ "picus/internal/incidents"
	_ "picus/internal/investigate/toolsets"
	_ "picus/internal/redact"
	_ "picus/internal/telemetry"
	_ "picus/internal/topology/catalog"
	_ "picus/internal/topology/snmpprofiles"
)

func TestCatalogRoutes(t *testing.T) {
	handler := httpapi.ReadOnly(New(nil, t.TempDir(), slog.Default()))
	for path, want := range map[string]int{
		"/api/v1/catalog":                     http.StatusOK,
		"/api/v1/catalog/versions/invalid":    http.StatusNotFound,
		"/api/v1/catalog/invalid/entries":     http.StatusNotFound,
		"/api/v1/catalog/invalid/not-a-route": http.StatusNotFound,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(httpapi.WithUser(req.Context(), auth.User{Role: "viewer"}))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s = %d, want %d: %s", path, rec.Code, want, rec.Body.String())
		}
	}
}

func TestEditableCatalogDomains(t *testing.T) {
	for dir, mode := range map[string]catalog.ApplyMode{
		"components": catalog.Hot, "metric-dialects": catalog.Hot, "snmp-profiles": catalog.NextWalk,
		"host-checks": catalog.NextDispatch, "os-eol": catalog.Hot, "toolsets": catalog.Hot,
		"fusion": catalog.Hot, "redaction": catalog.Hot,
	} {
		t.Run(dir, func(t *testing.T) {
			d, ok := catalog.Lookup(dir)
			if !ok || d.Key == nil || d.Builtin == nil || d.Effective == nil || d.Apply != mode {
				t.Fatalf("domain %q: registered=%v, key=%v, builtin=%v, effective=%v, apply=%s",
					dir, ok, d.Key != nil, d.Builtin != nil, d.Effective != nil, d.Apply)
			}
			builtin, err := d.Builtin()
			if err != nil || len(builtin) == 0 {
				t.Fatalf("builtin = %d, err = %v", len(builtin), err)
			}
			effective, err := d.Effective(t.TempDir())
			if err != nil || len(effective) != len(builtin) {
				t.Fatalf("effective = %d, builtin = %d, err = %v", len(effective), len(builtin), err)
			}
			keys := map[string]bool{}
			for _, docs := range [][]catalog.Doc{builtin, effective} {
				for _, doc := range docs {
					var fields map[string]yaml.Node
					if err := yaml.Unmarshal(doc.YAML, &fields); err != nil {
						t.Fatal(err)
					}
					key, err := d.Key(fields)
					if err != nil || key == "" || key != doc.Key {
						t.Errorf("doc %q got key %q, err = %v", doc.Key, key, err)
					}
				}
			}
			for _, doc := range builtin {
				keys[doc.Key] = true
			}
			for _, doc := range effective {
				if !keys[doc.Key] {
					t.Errorf("effective key %q is missing from built-ins", doc.Key)
				}
			}
		})
	}
}
