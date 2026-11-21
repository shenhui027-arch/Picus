package rcaeval

import (
	"fmt"
	"sync"

	"gopkg.in/yaml.v3"

	sitecatalog "picus/internal/catalog"
)

type scopeDimension struct {
	Labels     []string `yaml:"labels"`
	Attributes []string `yaml:"attributes"`
}

type scopeNames struct {
	Namespace   scopeDimension `yaml:"namespace"`
	Environment scopeDimension `yaml:"environment"`
}

var scopeOnce sync.Once
var scope scopeNames

func serviceScope() *scopeNames {
	scopeOnce.Do(func() {
		domain, ok := sitecatalog.Lookup("service-scope")
		if !ok {
			// Standalone simulator tests do not link the telemetry package that registers it.
			scope = scopeNames{
				Namespace:   scopeDimension{Labels: []string{"service_namespace"}, Attributes: []string{"service.namespace"}},
				Environment: scopeDimension{Labels: []string{"deployment_environment", "deployment_environment_name"}, Attributes: []string{"deployment.environment.name", "deployment.environment"}},
			}
			return
		}
		docs, err := domain.Effective("")
		if err != nil {
			panic(fmt.Errorf("rcaeval: load service-scope: %w", err))
		}
		if len(docs) != 1 {
			panic("rcaeval: expected one service-scope document")
		}
		if err := yaml.Unmarshal(docs[0].YAML, &scope); err != nil {
			panic(fmt.Errorf("rcaeval: decode service-scope: %w", err))
		}
	})
	return &scope
}
