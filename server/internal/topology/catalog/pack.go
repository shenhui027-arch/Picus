package catalog

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"

	filecatalog "picus/internal/catalog"
)

type Metric struct {
	ID     string   `yaml:"id" json:"id"`
	Title  string   `yaml:"title" json:"title"`
	Unit   string   `yaml:"unit" json:"unit"`
	Legend string   `yaml:"legend" json:"legend"`
	Roles  []string `yaml:"roles" json:"roles"`
	Query  string   `yaml:"query" json:"query"`
}

type Relation struct {
	Name      string `yaml:"name"`
	Kind      string `yaml:"kind"`
	Peer      string `yaml:"peer"`
	Query     string `yaml:"query"`
	Host      string `yaml:"host"`
	Port      string `yaml:"port"`
	Group     string `yaml:"group"`
	PortQuery string `yaml:"port_query"`
	Via       string `yaml:"via"`
}

type RelationRule struct {
	Relation
	Family string
}

var (
	packID           = regexp.MustCompile(`^[a-z0-9_]+$`)
	skillNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	relationVia      = regexp.MustCompile(`^[a-z_]+$`)
)

func loadPacks(fsys fs.FS) ([]filecatalog.File[Family], error) {
	const components = "components/*/component.yaml"
	fields, err := filecatalog.Load[map[string]yaml.Node](fsys, components)
	if err != nil {
		return nil, err
	}
	var issues filecatalog.Errors
	for _, file := range fields {
		at := location{file: file.Name, path: "$"}
		for _, field := range []string{"metrics", "skills", "relations"} {
			if _, present := file.Value[field]; present {
				issues.Add(at.child(field).errorf("请写到同目录的 %s.yaml", field))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	files, err := filecatalog.Load[Family](fsys, components)
	if err != nil {
		return nil, err
	}
	byDir := make(map[string]*Family, len(files))
	for i := range files {
		file := &files[i]
		dir := path.Dir(file.Name)
		if name := path.Base(dir); name != file.Value.Family {
			at := location{file: file.Name, path: "$.family"}
			issues.Add(at.errorf("应与所在目录名 %q 一致", name))
		}
		byDir[dir] = &file.Value
	}
	issues.Add(loadPackPart(fsys, byDir, "metrics.yaml", func(f *Family, doc struct {
		Metrics []Metric `yaml:"metrics"`
	}) {
		f.Metrics = doc.Metrics
	}))
	issues.Add(loadPackPart(fsys, byDir, "skills.yaml", func(f *Family, doc struct {
		Skills []string `yaml:"skills"`
	}) {
		f.Skills = doc.Skills
	}))
	issues.Add(loadPackPart(fsys, byDir, "relations.yaml", func(f *Family, doc struct {
		Relations []Relation `yaml:"relations"`
	}) {
		f.Relations = doc.Relations
	}))
	issues.Add(loadPackPart(fsys, byDir, "rules.yml", func(f *Family, doc rulefmt.RuleGroups) {
		for _, group := range doc.Groups {
			for _, rule := range group.Rules {
				if rule.Alert != "" {
					f.Alerts = append(f.Alerts, rule.Alert)
				}
			}
		}
	}))
	if err := issues.Err(); err != nil {
		return nil, err
	}
	families := make([]Family, 0, len(files))
	for _, file := range files {
		families = append(families, file.Value)
	}
	err = validatePacks(families, func(i int, field string) location {
		return location{file: path.Join(path.Dir(files[i].Name), field+".yaml"), path: "$"}
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func loadPackPart[T any](fsys fs.FS, byDir map[string]*Family, fileName string, attach func(*Family, T)) error {
	files, err := filecatalog.Load[T](fsys, "components/*/"+fileName)
	if err != nil {
		return err
	}
	var issues filecatalog.Errors
	for _, file := range files {
		if f := byDir[path.Dir(file.Name)]; f != nil {
			attach(f, file.Value)
		} else {
			at := location{file: file.Name, path: "$"}
			issues.Add(at.errorf("所在目录缺少 component.yaml"))
		}
	}
	return issues.Err()
}

func validatePacks(families []Family, source func(int, string) location) error {
	known := make(map[string]bool, len(families))
	for _, f := range families {
		known[f.Family] = true
	}
	var issues filecatalog.Errors
	seenRules := map[string]bool{}
	for i, f := range families {
		metricsAt := source(i, "metrics")
		issues.Add(validateMetricIDs(f.Metrics, metricsAt))
		for j, m := range f.Metrics {
			issues.Add(validateMetric(m, f.Roles, metricsAt.child(fmt.Sprintf("metrics[%d]", j))))
		}
		issues.Add(validateSkills(f.Skills, source(i, "skills"), true))
		for j, r := range f.Relations {
			at := source(i, "relations").child(fmt.Sprintf("relations[%d]", j))
			issues.Add(validateRelation(r, known, seenRules, at))
		}
	}
	return issues.Err()
}

func validateMetricIDs(metrics []Metric, at location) error {
	seen := make(map[string]bool, len(metrics))
	for i, m := range metrics {
		id := at.child(fmt.Sprintf("metrics[%d].id", i))
		if !packID.MatchString(m.ID) {
			return id.errorf("应由小写字母、数字或下划线组成：%q", m.ID)
		}
		if seen[m.ID] {
			return id.errorf("重复：%q", m.ID)
		}
		seen[m.ID] = true
	}
	return nil
}

func validateMetric(m Metric, roles []Role, at location) error {
	if strings.TrimSpace(m.Title) == "" {
		return at.child("title").errorf("不能为空")
	}
	switch m.Unit {
	case "percent", "bytes", "bytes_per_second", "seconds", "number", "count":
	default:
		return at.child("unit").errorf("不是有效的指标单位：%q", m.Unit)
	}
	if !strings.Contains(m.Query, "$sel") {
		return at.child("query").errorf("必须包含 $sel")
	}
	for i, name := range m.Roles {
		if !slices.ContainsFunc(roles, func(r Role) bool { return strings.EqualFold(r.Role, name) }) {
			return at.child(fmt.Sprintf("roles[%d]", i)).errorf("指向本族不存在的角色：%q", name)
		}
	}
	return nil
}

func validateSiteMetrics(site, effective []Family, source func(int) location) error {
	// Keep the last definition's location for each metric after the site merge.
	type metricKey struct{ family, id string }
	locations := map[metricKey]location{}
	for i, f := range site {
		for j, m := range f.Metrics {
			locations[metricKey{f.Family, m.ID}] = source(i).child(fmt.Sprintf("metrics[%d]", j))
		}
	}
	var issues filecatalog.Errors
	for _, f := range effective {
		for _, m := range f.Metrics {
			if at, ok := locations[metricKey{f.Family, m.ID}]; ok {
				issues.Add(validateMetric(m, f.Roles, at))
			}
		}
	}
	return issues.Err()
}

func skillName(name string) string { return name }

func validateSkills(skills []string, at location, unique bool) error {
	seen := make(map[string]bool, len(skills))
	for i, name := range skills {
		entry := at.child(fmt.Sprintf("skills[%d]", i))
		if !skillNamePattern.MatchString(name) {
			return entry.errorf("应以小写字母或数字开头，且只含小写字母、数字或连字符：%q", name)
		}
		if unique && seen[name] {
			return entry.errorf("重复：%q", name)
		}
		seen[name] = true
	}
	return nil
}

func validateRelation(r Relation, known, seen map[string]bool, at location) error {
	if !packID.MatchString(r.Name) {
		return at.child("name").errorf("应由小写字母、数字或下划线组成：%q", r.Name)
	}
	if seen[r.Name] {
		return at.child("name").errorf("重复：%q", r.Name)
	}
	seen[r.Name] = true
	switch r.Kind {
	case "replication", "monitors", "membership":
	default:
		return at.child("kind").errorf("不是有效的关系类型：%q", r.Kind)
	}
	if strings.TrimSpace(r.Query) == "" {
		return at.child("query").errorf("不能为空")
	}
	if strings.TrimSpace(r.Host) == "" {
		return at.child("host").errorf("不能为空")
	}
	if r.Peer != "" && !known[r.Peer] {
		return at.child("peer").errorf("指向不存在的组件族：%q", r.Peer)
	}
	if r.Via != "" && !relationVia.MatchString(r.Via) {
		return at.child("via").errorf("应由小写字母或下划线组成：%q", r.Via)
	}
	return nil
}
