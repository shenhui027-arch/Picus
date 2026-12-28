package telemetry

import (
	"os"
	"path/filepath"
	"picus/internal/config"
	"slices"
	"strings"
	"testing"

	"picus/internal/catalog"
)

func TestServiceScopeBuiltin(t *testing.T) {
	scope := activeServiceScope()
	if !slices.Equal(scope.Namespace.Labels, []string{"service_namespace"}) ||
		!slices.Equal(scope.Namespace.Attributes, []string{"service.namespace"}) ||
		!slices.Equal(scope.Environment.Labels, []string{"deployment_environment", "deployment_environment_name"}) ||
		!slices.Equal(scope.Environment.Attributes, []string{"deployment.environment.name", "deployment.environment"}) {
		t.Fatalf("built-in scope = %+v", scope)
	}
}

func TestServiceScopeSite(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, serviceScopeDir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	addition := "environment:\n  labels: [deployment_environment, env, env]\n  attributes: [site.env]\n"
	if err := os.WriteFile(filepath.Join(dir, "site.yaml"), []byte(addition), 0o644); err != nil {
		t.Fatal(err)
	}
	activate, err := buildServiceScope(root)
	if err != nil {
		t.Fatal(err)
	}
	previous := activeServiceScope()
	t.Cleanup(func() { serviceScopeCatalog.Store(previous) })
	activate()
	env := activeServiceScope().Environment
	if !slices.Equal(env.Labels, []string{"deployment_environment", "deployment_environment_name", "env"}) ||
		!slices.Equal(env.Attributes, []string{"deployment.environment.name", "deployment.environment", "site.env"}) {
		t.Fatalf("site scope = %+v", env)
	}
	for _, q := range activeDialects.Load().rcaQueries(nil, nil, newModule("", "", "").traceMetricProbe(t.Context(), nil, config.Component{}), nil, RCAScope{}) {
		if q.id != "scopes" {
			continue
		}
		if !strings.Contains(q.query, "deployment_environment_name, env)") {
			t.Fatalf("scope query did not include the site label: %s", q.query)
		}
		return
	}
	t.Fatal("scope query missing")
}

func TestServiceScopeInvalidSite(t *testing.T) {
	for _, tc := range []struct {
		field string
		value string
	}{
		{"labels", "bad-label"},
		{"attributes", "bad-attr"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, serviceScopeDir)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			data := "namespace:\n  " + tc.field + ": [" + tc.value + "]\n"
			if err := os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
			activate, err := buildServiceScope(root)
			if activate != nil || err == nil || !strings.Contains(err.Error(), "bad.yaml") ||
				!strings.Contains(err.Error(), "$.namespace."+tc.field+"[0]") {
				t.Fatalf("want a file and field error, got %v", err)
			}
		})
	}
}

func TestServiceScopeCatalogRegistration(t *testing.T) {
	for _, domain := range catalog.Domains() {
		if domain.Dir == serviceScopeDir {
			activate, err := domain.Build(t.TempDir())
			if domain.Name != "服务作用域" || err != nil || activate == nil {
				t.Fatalf("invalid service scope domain %q: %v", domain.Name, err)
			}
			return
		}
	}
	t.Fatal("service scope catalog is not registered")
}
