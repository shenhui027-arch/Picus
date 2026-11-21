package telemetry

import (
	"embed"
	"fmt"
	"regexp"
	"slices"
	"sync/atomic"

	"gopkg.in/yaml.v3"

	"picus/internal/catalog"
)

// ScopeDimension lists the metric labels and trace attributes in priority order.
type ScopeDimension struct {
	Labels     []string `yaml:"labels"`
	Attributes []string `yaml:"attributes"`
}

// ServiceScope identifies the two dimensions that distinguish services with the same name.
type ServiceScope struct {
	Namespace   ScopeDimension `yaml:"namespace"`
	Environment ScopeDimension `yaml:"environment"`
}

//go:embed servicescope.yaml
var builtinServiceScope embed.FS

const serviceScopeDir = "service-scope"

// serviceScopeKey names the single entry of the service scope catalog; every file adds to it.
const serviceScopeKey = "_scope"

var (
	serviceScopeCatalog atomic.Pointer[ServiceScope]
	scopeAttributeName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)
)

func init() {
	activate, err := buildServiceScope("")
	if err != nil {
		panic(err)
	}
	activate()
	single := func(map[string]yaml.Node) (string, error) { return serviceScopeKey, nil }
	appendOnly := "列表只追加，服务器文件或内置里已有的名字删不掉"
	catalog.Register(catalog.Domain{
		Name: "服务作用域", Dir: serviceScopeDir, Build: buildServiceScope, Key: single, Apply: catalog.Hot, Try: tryServiceScope,
		Builtin: func() ([]catalog.Doc, error) {
			return catalog.BuiltinDocs(builtinServiceScope, "servicescope.yaml", single)
		},
		Effective: func(root string) ([]catalog.Doc, error) {
			scope, err := resolveServiceScope(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs([]*ServiceScope{scope}, func(*ServiceScope) string { return serviceScopeKey })
		},
		Fields: []catalog.FieldRule{
			{Path: "namespace.labels", Merge: "append", Note: appendOnly},
			{Path: "namespace.attributes", Merge: "append", Note: appendOnly},
			{Path: "environment.labels", Merge: "append", Note: appendOnly},
			{Path: "environment.attributes", Merge: "append", Note: appendOnly},
		},
	})
}

func activeServiceScope() *ServiceScope { return serviceScopeCatalog.Load() }

// ServiceScopeLabels returns the configured stream and metric labels in priority order.
func ServiceScopeLabels() (namespace, environment []string) {
	scope := activeServiceScope()
	return slices.Clone(scope.Namespace.Labels), slices.Clone(scope.Environment.Labels)
}

// RCAScopeQueryFields returns the preferred label and attribute names for scoped follow-up queries.
func RCAScopeQueryFields() (namespaceLabel, environmentLabel, environmentAttribute string) {
	scope := activeServiceScope()
	return scope.Namespace.Labels[0], scope.Environment.Labels[0], scope.Environment.Attributes[0]
}

func buildServiceScope(root string) (func(), error) {
	scope, err := resolveServiceScope(root)
	if err != nil {
		return nil, err
	}
	return func() { serviceScopeCatalog.Store(scope) }, nil
}

// resolveServiceScope merges the built-in scope with the site files.
func resolveServiceScope(root string) (*ServiceScope, error) {
	const builtin = "servicescope.yaml"
	files, err := catalog.Load[ServiceScope](builtinServiceScope, builtin)
	if err != nil {
		return nil, err
	}
	scope := new(ServiceScope)
	key := func(name string) string { return name }
	merge := func(item catalog.Item[ServiceScope]) error {
		for _, dim := range []struct {
			name           string
			current, added *ScopeDimension
		}{
			{"namespace", &scope.Namespace, &item.Value.Namespace},
			{"environment", &scope.Environment, &item.Value.Environment},
		} {
			for i, label := range dim.added.Labels {
				if !labelName.MatchString(label) {
					return item.Error(fmt.Sprintf("%s.labels[%d]", dim.name, i), "无效的标签名 %q", label)
				}
			}
			for i, attr := range dim.added.Attributes {
				if !scopeAttributeName.MatchString(attr) {
					return item.Error(fmt.Sprintf("%s.attributes[%d]", dim.name, i), "无效的属性名 %q", attr)
				}
			}
			dim.current.Labels = catalog.AppendUnique(dim.current.Labels, dim.added.Labels, key)
			dim.current.Attributes = catalog.AppendUnique(dim.current.Attributes, dim.added.Attributes, key)
		}
		return nil
	}
	for _, file := range files {
		if err := merge(catalog.Item[ServiceScope]{File: file.Name, Index: -1, Value: file.Value}); err != nil {
			return nil, err
		}
	}
	if root != "" {
		items, err := catalog.LoadSite[ServiceScope](root, serviceScopeDir)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if err := merge(item); err != nil {
				return nil, err
			}
		}
	}
	for _, dim := range []struct {
		name   string
		labels []string
	}{
		{"namespace", scope.Namespace.Labels},
		{"environment", scope.Environment.Labels},
	} {
		if len(dim.labels) == 0 {
			return nil, (catalog.Item[ServiceScope]{File: builtin, Index: -1}).Error(dim.name+".labels", "至少需要一个标签名")
		}
	}
	return scope, nil
}
