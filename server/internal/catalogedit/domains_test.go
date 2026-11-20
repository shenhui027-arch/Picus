package catalogedit

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"picus/internal/auth"
	"picus/internal/catalog"
	_ "picus/internal/alertpolicy"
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
		"/api/v1/catalog/versions/invalid":    http.StatusForbidden,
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

func TestCatalogHasNoCredentialFields(t *testing.T) {
	credential := regexp.MustCompile(`(?i)password|passwd|token|secret|credential|api_?key`)
	var check func(*testing.T, *yaml.Node, string)
	check = func(t *testing.T, node *yaml.Node, path string) {
		if node.Kind == yaml.MappingNode {
			for i := 0; i < len(node.Content); i += 2 {
				key, value := node.Content[i], node.Content[i+1]
				field := path + "." + key.Value
				// This fixture records whether sshd permits password authentication, as a yes/no setting.
				setting := strings.HasSuffix(field, "/host-checks/ssh_root_login.samples.attrs.password_auth") &&
					value.Kind == yaml.ScalarNode && (value.Value == "yes" || value.Value == "no")
				if credential.MatchString(key.Value) && !setting {
					t.Errorf("%s contains a credential field", field)
				}
				check(t, key, field)
				check(t, value, field)
			}
			return
		}
		for _, child := range node.Content {
			check(t, child, path)
		}
	}
	for _, d := range catalog.Domains() {
		t.Run(d.Dir, func(t *testing.T) {
			sets := map[string]func() ([]catalog.Doc, error){}
			if d.Builtin != nil {
				sets["builtin"] = d.Builtin
			}
			if d.Effective != nil {
				root := t.TempDir()
				sets["effective"] = func() ([]catalog.Doc, error) { return d.Effective(root) }
			}
			for source, list := range sets {
				docs, err := list()
				if err != nil {
					t.Fatal(err)
				}
				for _, doc := range docs {
					var node yaml.Node
					if err := yaml.Unmarshal(doc.YAML, &node); err != nil {
						t.Fatal(err)
					}
					check(t, &node, source+"/"+d.Dir+"/"+doc.Key)
				}
			}
		})
	}
}

func TestCatalogDomainWriteRole(t *testing.T) {
	s := New(nil, t.TempDir(), slog.Default())
	operator := auth.User{Role: "operator"}
	for _, handler := range []func(http.ResponseWriter, *http.Request, auth.User){
		s.change("put"), s.change("restore"), s.change("rollback"), s.batch, s.validate, s.try, s.reload,
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
		req.SetPathValue("dir", "host-checks")
		response := httptest.NewRecorder()
		handler(response, req, operator)
		var body struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil ||
			response.Code != http.StatusForbidden || body.Code != "catalog.forbidden" {
			t.Fatalf("operator write: %d %s", response.Code, response.Body.String())
		}
	}

	handler := httpapi.ReadOnly(s)
	for _, role := range []string{"viewer", "operator", "admin"} {
		req := httptest.NewRequest(http.MethodGet, api, nil)
		req = req.WithContext(httpapi.WithUser(req.Context(), auth.User{Role: role}))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var data struct {
			Items []struct {
				Dir     string              `json:"dir"`
				CanEdit *bool               `json:"can_edit"`
				Fields  []catalog.FieldRule `json:"fields"`
			} `json:"items"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil || response.Code != http.StatusOK {
			t.Fatalf("catalog list: %d %s", response.Code, response.Body.String())
		}
		for _, item := range data.Items {
			switch item.Dir {
			case "host-checks", "redaction", "fusion":
				want := role == "admin" || role == "operator" && item.Dir == "fusion"
				if item.CanEdit == nil || *item.CanEdit != want || len(item.Fields) == 0 {
					t.Errorf("%s: %s can_edit = %v, fields = %d", role, item.Dir, item.CanEdit, len(item.Fields))
				}
			}
		}
	}
}
