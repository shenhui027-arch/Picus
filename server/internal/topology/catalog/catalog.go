// Package catalog loads the definitions used to recognize topology components.
package catalog

import (
	"embed"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"gopkg.in/yaml.v3"

	filecatalog "picus/internal/catalog"
)

const (
	Middleware  = "middleware"
	Collector   = "collector"
	Tool        = "tool"
	InfraDaemon = "infra_daemon"
	commLimit   = 15
)

const (
	// TraitProxy marks middleware that forwards calls: a call to one of its ports passes through it.
	TraitProxy = "proxy"
	// TraitServiceEntry marks middleware that can represent the application process itself inside its container.
	TraitServiceEntry = "service_entry"
	// TraitPublishedPort marks the runtime process that forwards a published container port.
	TraitPublishedPort = "published_port"
)

type Family struct {
	Family         string     `yaml:"family"`
	Display        string     `yaml:"display"`
	Kind           string     `yaml:"kind"`
	Icon           string     `yaml:"icon"`
	ProtocolFamily string     `yaml:"protocol_family"`
	Traits         []string   `yaml:"traits"`
	Aliases        []string   `yaml:"aliases"`
	Match          Match      `yaml:"match"`
	Ports          []Port     `yaml:"ports"`
	Roles          []Role     `yaml:"roles"`
	Samples        []Sample   `yaml:"samples"`
	Metrics        []Metric   `yaml:"metrics"`
	Skills         []string   `yaml:"skills"`
	Alerts         []string   `yaml:"-"` // alert names declared in the built-in rules.yml
	Relations      []Relation `yaml:"relations"`
	// Tier is the responsibility tier of the family in the component map: access, app, middleware,
	// data or observability (docs/设计/拓扑三视图重设计.md §1.4 B9). Empty falls back to middleware.
	Tier string `yaml:"tier"`
	// Abbr is the two-letter badge drawn on the family's components (Kf, My, Pg).
	Abbr string `yaml:"abbr"`
	// Cluster declares unit evidence (replication, membership, peer_port, monitors:<family>),
	// or the split shape for a joined unit with distinct roles. VIP evidence is reserved for B12.
	Cluster []string `yaml:"cluster"`
}

type Match struct {
	Process           []string `yaml:"process"`
	WeakProcess       []string `yaml:"weak_process"`
	MainClass         []string `yaml:"main_class"`
	Image             []string `yaml:"image"`
	ProcessWithSuffix []string `yaml:"process_with_suffix"` // strong exact match, weak match with a recognized suffix
}

type Port struct {
	Port int    `yaml:"port" json:"port"`
	Use  string `yaml:"use" json:"use"`
}

type Role struct {
	Role         string `yaml:"role"`
	Display      string `yaml:"display"`
	Match        Match  `yaml:"match"`
	Ports        []Port `yaml:"ports"`
	RequiredPort int    `yaml:"required_port"`
}

func (r Role) Subtype(family string) string {
	return family + "_" + strings.ToLower(r.Role)
}

type Sample struct {
	Process        string `yaml:"process"`
	MainClass      string `yaml:"main_class"`
	Image          string `yaml:"image"`
	Ports          []int  `yaml:"ports"`
	Expect         string `yaml:"expect"`
	ExpectRole     string `yaml:"expect_role"`
	ExpectMonitors string `yaml:"expect_monitors"`
}

type naming struct {
	CollectorWords         []string `yaml:"collector_words"`
	ToolWords              []string `yaml:"tool_words"`
	RoleWords              []string `yaml:"role_words"`
	CollectorProducts      []string `yaml:"collector_products"`
	ObservabilityProducts  []string `yaml:"observability_products"`
	CollectorProductSuffix string   `yaml:"collector_product_suffix"`
	CollectorWordSuffix    string   `yaml:"collector_word_suffix"`
}

//go:embed components/*/component.yaml components/*/metrics.yaml components/*/skills.yaml components/*/relations.yaml components/*/rules.yml naming.yaml
var builtins embed.FS

// SiteDir is the sub-directory of the site catalog root (catalog.d) holding the site's component additions.
const SiteDir = "components"

var builtin = sync.OnceValues(loadBuiltin)

var active atomic.Pointer[Catalog]

// The built-in catalog is active until startup activates the one with the site additions.
func init() {
	c, err := Builtin()
	if err != nil {
		panic(err)
	}
	active.Store(c)
	filecatalog.Register(filecatalog.Domain{
		Name: "拓扑组件", Dir: SiteDir, Build: build, Key: filecatalog.KeyField("family"),
		Builtin: builtinDocs, Effective: effectiveDocs, Apply: filecatalog.Hot, Try: trySite,
		Fields: []filecatalog.FieldRule{
			{Path: "traits", Merge: "append", Note: "特征列表只追加，不能删除下层特征。"},
			{Path: "aliases", Merge: "append", Note: "别名只追加，按大小写不敏感的名称去重。"},
			{Path: "match", Merge: "append", Note: "各匹配列表只追加，不能删除下层匹配项。"},
			{Path: "ports", Merge: "append", Note: "按端口号追加，已有端口保留下层定义。"},
			{Path: "samples", Merge: "append", Note: "识别样例只追加。"},
			{Path: "roles", Merge: "append", Note: "可以新增角色，已有角色按名称合并，不能删除。"},
			{Path: "roles[*].role", Merge: "fixed", Note: "已有角色的名称不能修改。"},
			{Path: "roles[*].display", Merge: "replace", Note: "可以覆盖已有角色的显示名。"},
			{Path: "roles[*].match", Merge: "append", Note: "已有角色的各匹配列表只追加。"},
			{Path: "roles[*].ports", Merge: "append", Note: "按端口号追加，已有端口保留下层定义。"},
			{Path: "roles[*].required_port", Merge: "fixed", Note: "已有角色的识别端口不能修改。"},
			{Path: "skills", Merge: "append", Note: "按技能名追加，不能删除下层技能。"},
			{Path: "metrics", Merge: "patch", Note: "按指标 ID 合并，同一 ID 会整条替换。"},
			{Path: "metrics[*]", Merge: "replace", Note: "同一指标 ID 的定义整条替换。"},
			{Path: "display", Merge: "replace", Note: "填写非空值可覆盖显示名。"},
			{Path: "icon", Merge: "replace", Note: "填写非空值可覆盖图标。"},
			{Path: "family", Merge: "fixed", Note: "已有组件族的键不能修改。"},
			{Path: "kind", Merge: "fixed", Note: "已有组件族的类型不能修改。"},
			{Path: "protocol_family", Merge: "fixed", Note: "已有组件族的协议归并不能修改。"},
			{Path: "relations", Merge: "fixed", Note: "关系定义只在内置目录里。"},
		},
	})
}

// build reads the site additions under root/components onto the built-in catalog; activating it
// makes the result the one discovery and the API use.
func build(root string) (func(), error) {
	c, err := BuildSite(root)
	if err != nil {
		return nil, err
	}
	return func() { Use(c) }, nil
}

// BuildSite loads the built-in and site definitions without activating them.
func BuildSite(root string) (*Catalog, error) {
	c, err := Builtin()
	if err != nil {
		return nil, err
	}
	if root != "" {
		// Inspect key presence as well as values, so an explicit null cannot define site relations.
		fields, err := filecatalog.LoadSite[map[string]yaml.Node](root, SiteDir)
		if err != nil {
			return nil, err
		}
		for _, entry := range fields {
			if _, present := entry.Value["relations"]; present {
				return nil, entry.Error("relations", "关系规则只在内置目录里")
			}
		}
		items, err := filecatalog.LoadSite[Family](root, SiteDir)
		if err != nil {
			return nil, err
		}
		if c, err = Merge(c, items); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func builtinDocs() ([]filecatalog.Doc, error) {
	files, err := BuiltinFiles()
	if err != nil {
		return nil, err
	}
	return filecatalog.FileDocs(files, familyKey)
}

func effectiveDocs(root string) ([]filecatalog.Doc, error) {
	c, err := BuildSite(root)
	if err != nil {
		return nil, err
	}
	return filecatalog.ValueDocs(c.families, familyKey)
}

func familyKey(f Family) string { return f.Family }

// Active returns the catalog in use: the built-in one, with the site additions once activated.
func Active() *Catalog {
	return active.Load()
}

// Use makes c the active catalog; startup does it through the catalog registry, tests directly.
func Use(c *Catalog) {
	active.Store(c)
}

// Builtin returns the shared, immutable catalog shipped with the server.
func Builtin() (*Catalog, error) {
	return builtin()
}

// BuiltinFiles reads the component definitions with their embedded file names.
func BuiltinFiles() ([]filecatalog.File[Family], error) {
	return loadPacks(builtins)
}

func loadBuiltin() (*Catalog, error) {
	words, err := filecatalog.Load[naming](builtins, "naming.yaml")
	if err != nil {
		return nil, err
	}
	files, err := BuiltinFiles()
	if err != nil {
		return nil, err
	}
	families := make([]Family, 0, len(files))
	at := func(i int) location { return location{file: files[i].Name} }
	var issues filecatalog.Errors
	for i, file := range files {
		f := file.Value
		if len(f.Samples) == 0 {
			issues.Add(at(i).child("samples").errorf("至少需要一个样例"))
		}
		families = append(families, f)
	}
	issues.Add(validateFamilies(families, at))
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return index(families, words[0].Value), nil
}

// Merge applies additive site definitions, in order, without modifying the input catalog.
func Merge(base *Catalog, items []filecatalog.Item[Family]) (*Catalog, error) {
	if len(items) == 0 {
		return base, nil
	}
	site := filecatalog.Values(items)
	siteLocation := func(i int) location {
		e := items[i].Error("", "")
		return location{file: e.File, path: e.Path}
	}
	var owners []claim
	for _, f := range base.families {
		owners = append(owners, familyClaims(f, nil, location{})...)
	}
	families, err := filecatalog.Merge(base.families, site, familyKey,
		func(current, add Family, exists bool, i int) (Family, error) {
			at := siteLocation(i)
			if add.Relations != nil {
				return Family{}, at.child("relations").errorf("关系规则只在内置目录里")
			}
			if err := validateFamily(add, at, exists); err != nil {
				return Family{}, err
			}
			if err := validateMetricIDs(add.Metrics, at); err != nil {
				return Family{}, err
			}
			if err := validateSkills(add.Skills, at, false); err != nil {
				return Family{}, err
			}
			add = cloneFamily(add)
			merged := add
			if exists {
				var err error
				merged, err = mergeFamily(current, add, at)
				if err != nil {
					return Family{}, err
				}
			} else {
				merged.Skills = filecatalog.AppendUnique(nil, add.Skills, skillName)
			}
			if err := addClaims(&owners, familyClaims(add, current.Roles, at)); err != nil {
				return Family{}, err
			}
			return merged, nil
		})
	if err != nil {
		return nil, err
	}
	if err := validateReferences(site, families, siteLocation); err != nil {
		return nil, err
	}
	if err := validateSiteMetrics(site, families, siteLocation); err != nil {
		return nil, err
	}
	return index(families, base.words), nil
}

func mergeFamily(f, add Family, at location) (Family, error) {
	if add.Kind != "" && add.Kind != f.Kind {
		return Family{}, at.child("kind").errorf("不能改动已有类型 %q", f.Kind)
	}
	if add.ProtocolFamily != "" && add.ProtocolFamily != f.ProtocolFamily {
		return Family{}, at.child("protocol_family").errorf("不能改动已有族的协议归并")
	}
	roles, err := filecatalog.Merge(f.Roles, add.Roles, roleKey,
		func(current, incoming Role, exists bool, i int) (Role, error) {
			if !exists {
				return incoming, nil
			}
			if incoming.RequiredPort != 0 && incoming.RequiredPort != current.RequiredPort {
				portAt := at.child(fmt.Sprintf("roles[%d].required_port", i))
				return Role{}, portAt.errorf("不能改动已有角色的识别端口")
			}
			if incoming.Display != "" {
				current.Display = incoming.Display
			}
			current.Match = mergeMatch(current.Match, incoming.Match)
			current.Ports = filecatalog.AppendUnique(current.Ports, incoming.Ports, portNumber)
			return current, nil
		})
	if err != nil {
		return Family{}, err
	}
	if add.Display != "" {
		f.Display = add.Display
	}
	if add.Icon != "" {
		f.Icon = add.Icon
	}
	if add.Tier != "" {
		f.Tier = add.Tier
	}
	if add.Abbr != "" {
		f.Abbr = add.Abbr
	}
	if len(add.Cluster) > 0 {
		f.Cluster = add.Cluster
	}
	f.Traits = filecatalog.AppendUnique(f.Traits, add.Traits, func(t string) string { return t })
	f.Aliases = filecatalog.AppendUnique(f.Aliases, add.Aliases, strings.ToLower)
	f.Match = mergeMatch(f.Match, add.Match)
	f.Ports = filecatalog.AppendUnique(f.Ports, add.Ports, portNumber)
	f.Samples = filecatalog.AppendUnique(f.Samples, add.Samples, sampleKey)
	f.Roles = roles
	f.Skills = filecatalog.AppendUnique(f.Skills, add.Skills, skillName)
	f.Metrics, err = filecatalog.Merge(f.Metrics, add.Metrics, func(m Metric) string { return m.ID },
		func(_ Metric, incoming Metric, _ bool, _ int) (Metric, error) { return incoming, nil })
	return f, err
}

func roleKey(r Role) string {
	return strings.Map(func(ch rune) rune {
		// Use the same Unicode equivalence classes as strings.EqualFold.
		key := ch
		for folded := unicode.SimpleFold(ch); folded != ch; folded = unicode.SimpleFold(folded) {
			key = min(key, folded)
		}
		return key
	}, r.Role)
}

func portNumber(p Port) int { return p.Port }

func sampleKey(s Sample) string {
	return fmt.Sprintf("%q %q %q %v %q %q %q",
		s.Process, s.MainClass, s.Image, s.Ports, s.Expect, s.ExpectRole, s.ExpectMonitors)
}

func mergeMatch(m, add Match) Match {
	m.Process = filecatalog.AppendUnique(m.Process, add.Process, strings.ToLower)
	m.WeakProcess = filecatalog.AppendUnique(m.WeakProcess, add.WeakProcess, strings.ToLower)
	m.MainClass = filecatalog.AppendUnique(m.MainClass, add.MainClass, strings.ToLower)
	m.Image = filecatalog.AppendUnique(m.Image, add.Image, strings.ToLower)
	m.ProcessWithSuffix = filecatalog.AppendUnique(m.ProcessWithSuffix, add.ProcessWithSuffix, strings.ToLower)
	return m
}

func cloneMatch(m Match) Match {
	return Match{slices.Clone(m.Process), slices.Clone(m.WeakProcess), slices.Clone(m.MainClass),
		slices.Clone(m.Image), slices.Clone(m.ProcessWithSuffix)}
}

func cloneFamily(f Family) Family {
	f.Match = cloneMatch(f.Match)
	f.Cluster = slices.Clone(f.Cluster)
	f.Ports = slices.Clone(f.Ports)
	f.Traits = slices.Clone(f.Traits)
	f.Aliases = slices.Clone(f.Aliases)
	f.Roles = slices.Clone(f.Roles)
	for i := range f.Roles {
		r := &f.Roles[i]
		r.Match, r.Ports = cloneMatch(r.Match), slices.Clone(r.Ports)
	}
	f.Samples = slices.Clone(f.Samples)
	for i := range f.Samples {
		f.Samples[i].Ports = slices.Clone(f.Samples[i].Ports)
	}
	f.Metrics = slices.Clone(f.Metrics)
	for i := range f.Metrics {
		f.Metrics[i] = cloneMetric(f.Metrics[i])
	}
	f.Skills = slices.Clone(f.Skills)
	f.Alerts = slices.Clone(f.Alerts)
	f.Relations = slices.Clone(f.Relations)
	return f
}

func cloneMetric(m Metric) Metric {
	m.Roles = slices.Clone(m.Roles)
	return m
}
